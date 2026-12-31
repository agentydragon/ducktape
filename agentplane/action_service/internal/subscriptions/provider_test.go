package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	npb "github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var database *postgres.Database

func TestMain(m *testing.M) { os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database)) }

type receiver struct {
	pb.SessionDispatcherServiceClient
	requests   []*pb.DeliverProviderObservationRequest
	loseSecond bool
}

func (r *receiver) DeliverProviderObservation(_ context.Context, req *pb.DeliverProviderObservationRequest, _ ...grpc.CallOption) (*pb.DeliverProviderObservationResponse, error) {
	r.requests = append(r.requests, req)
	if len(r.requests) == 2 && r.loseSecond {
		return nil, errors.New("lost reply")
	}
	return &pb.DeliverProviderObservationResponse{Deliveries: []*pb.ProviderDelivery{{SubscriptionId: req.SubscriptionIds[0], Outcome: pb.ProviderDelivery_OUTCOME_DELIVERED, Cursor: int64(len(r.requests))}}}, nil
}

func (r *receiver) ReportProviderStatus(context.Context, *pb.ReportProviderStatusRequest, ...grpc.CallOption) (*pb.ReportProviderStatusResponse, error) {
	return &pb.ReportProviderStatusResponse{}, nil
}

func seedHistory(t *testing.T) (string, string, *pb.ProviderSubscription) {
	dsn := database.Clone(t)
	db := postgres.Open(t, dsn)
	request := uuid.NewString()
	postgres.Exec(t, db, `INSERT INTO action_request (id,idempotency_key,arguments,state,version,created_at,updated_at,title,caller_identity_name,caller_identity_uid,action_group,action_name) VALUES ($1,'key','{}','denied',1,now(),now(),'watch','owner','uid','group','action')`, request)
	postgres.Exec(t, db, `INSERT INTO action_event(request_id,sequence,state,at) VALUES ($1,1,'decision_pending',now()),($1,2,'denied',now())`, request)
	source, err := proto.Marshal(&npb.Source{Provider: &npb.Source_Actions{Actions: &npb.ActionsSource{RequestId: request}}})
	if err != nil {
		t.Fatal(err)
	}
	watch := &pb.ProviderSubscription{SubscriptionId: uuid.NewString(), SourceSpec: source, Identity: &identitypb.Identity{Name: "owner", Uid: "other"}, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}
	return dsn, request, watch
}

func TestOwnerAndLostReceipt(t *testing.T) {
	ctx := t.Context()
	reader := metrics.Global(t)
	dsn, request, watch := seedHistory(t)
	db := postgres.Open(t, dsn)
	r := &receiver{loseSecond: true}
	p, err := newProvider(db, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.prepare(ctx, "actions", watch); !errors.Is(err, notificationprovider.ErrDenied) {
		t.Fatalf("different incarnation: %v", err)
	}
	watch.Identity.Uid = "uid"
	for i, want := range []int64{1, 2, 2} {
		// A fresh worker must recover from the durable checkpoint alone.
		p, err := newProvider(postgres.Open(t, dsn), r)
		if err != nil {
			t.Fatal(err)
		}
		follow, err := p.prepare(ctx, "actions", watch)
		if err != nil {
			t.Fatal(err)
		}
		if err := follow(ctx); (err != nil) != (i == 0) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		var got int64
		if err := p.db.QueryRowContext(ctx, "SELECT through_sequence FROM action_provider_progress WHERE subscription_id=$1", watch.SubscriptionId).Scan(&got); err != nil || got != want {
			t.Fatalf("attempt %d: through=%d want %d, err=%v", i, got, want, err)
		}
	}
	data := metrics.Collect(t, reader)
	writes := data["agentplane_actions_subscription_checkpoint_writes_total"].Data.(metricdata.Sum[int64])
	lag := data["agentplane_actions_subscription_delivery_lag_seconds"].Data.(metricdata.Histogram[float64])
	if writes.DataPoints[0].Value != 2 || lag.DataPoints[0].Count != 2 {
		t.Fatalf("expected only confirmed deliveries: %v", data)
	}
	if len(r.requests) != 3 || !proto.Equal(r.requests[1], r.requests[2]) || r.requests[1].SourceEventKey != request+":2:protojson-v1" || r.requests[0].SourceEventKey != request+":1:protojson-v1" {
		t.Fatalf("unexpected replay %v", r.requests)
	}
	for i, want := range []string{"ACTION_STATE_DECISION_PENDING", "ACTION_STATE_DENIED"} {
		got := r.requests[i]
		if got.Provider != "actions" || len(got.SubscriptionIds) != 1 || got.SubscriptionIds[0] != watch.SubscriptionId {
			t.Fatalf("misrouted event %d: %v", i+1, got)
		}
		var payload struct {
			Sequence int64           `json:"sequence,string"`
			State    string          `json:"state"`
			Actor    json.RawMessage `json:"actor"`
		}
		if err := json.Unmarshal(got.Payload, &payload); err != nil || payload.Sequence != int64(i+1) || payload.State != want || string(payload.Actor) != "null" {
			t.Fatalf("replayed event %d: %s, err=%v", i+1, got.Payload, err)
		}
	}
}

// Pause one replica after reading history. The other one advances to 2
// before the stale worker writes 1 and loses the receipt for 2.
func TestLateReplicaCannotRegressProgress(t *testing.T) {
	ctx := t.Context()
	dsn, _, watch := seedHistory(t)
	watch.Identity.Uid = "uid"
	watch.Accepted = true
	slow, fast := &receiver{loseSecond: true}, new(receiver)
	prepare := func(r *receiver) notificationprovider.Follow {
		t.Helper()
		p, err := newProvider(postgres.Open(t, dsn), r)
		if err != nil {
			t.Fatal(err)
		}
		follow, err := p.prepare(ctx, "actions", watch)
		if err != nil {
			t.Fatal(err)
		}
		return follow
	}
	late := prepare(slow)
	if err := prepare(fast)(ctx); err != nil {
		t.Fatal(err)
	}
	if err := late(ctx); err == nil {
		t.Fatal("expected lost receipt")
	}
	if len(slow.requests) != 2 || len(fast.requests) != 2 || !proto.Equal(slow.requests[0], fast.requests[0]) || !proto.Equal(slow.requests[1], fast.requests[1]) {
		t.Fatal("replicas must reuse identical observations")
	}
	restarted := new(receiver)
	if err := prepare(restarted)(ctx); err != nil {
		t.Fatal(err)
	}
	if len(restarted.requests) != 0 {
		t.Fatal("stale replica overwrote confirmed progress")
	}
}
