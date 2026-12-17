package subscriptions

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/migrations"
	npb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notificationprovider"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var database *postgres.Database

func TestMain(m *testing.M) { os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database)) }

type receiver struct {
	pb.SessionDispatcherClient
	requests []*pb.DeliverProviderObservationRequest
}

func (r *receiver) DeliverProviderObservation(_ context.Context, req *pb.DeliverProviderObservationRequest, _ ...grpc.CallOption) (*pb.DeliverProviderObservationResponse, error) {
	r.requests = append(r.requests, req)
	if len(r.requests) == 1 {
		return nil, errors.New("lost reply")
	}
	return &pb.DeliverProviderObservationResponse{Deliveries: []*pb.ProviderDelivery{{SubscriptionId: req.SubscriptionIds[0], Outcome: pb.ProviderDelivery_OUTCOME_DELIVERED}}}, nil
}

func (r *receiver) ReportProviderStatus(context.Context, *npb.Subscription, ...grpc.CallOption) (*pb.CaughtUp, error) {
	return &pb.CaughtUp{}, nil
}

func TestOwnerAndLostReceipt(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, database.Clone(t))
	request := uuid.NewString()
	postgres.Exec(t, db, `INSERT INTO action_request (id,idempotency_key,arguments,state,version,created_at,updated_at,title,caller_identity_name,caller_identity_uid,action_group,action_name) VALUES ($1,'key','{}','denied',1,now(),now(),'watch','owner','uid','group','action')`, request)
	postgres.Exec(t, db, `INSERT INTO action_event(request_id,sequence,state,at) VALUES ($1,1,'denied',now())`, request)
	source, err := proto.Marshal(&npb.Source{Provider: &npb.Source_Actions{Actions: &npb.ActionsSource{RequestId: request}}})
	if err != nil {
		t.Fatal(err)
	}
	watch := &pb.ProviderSubscription{SubscriptionId: uuid.NewString(), SourceSpec: source, Identity: &identitypb.Identity{Name: "owner", Uid: "other"}, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}
	r := new(receiver)
	p := provider{db, store.New(db), notificationprovider.Client{Dispatcher: r}}
	if _, err := p.prepare(ctx, "actions", watch); !errors.Is(err, notificationprovider.ErrDenied) {
		t.Fatalf("different incarnation: %v", err)
	}
	watch.Identity.Uid = "uid"
	for i := range 3 {
		follow, err := p.prepare(ctx, "actions", watch)
		if err != nil {
			t.Fatal(err)
		}
		if err := follow(ctx); (err != nil) != (i == 0) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if len(r.requests) != 2 || !proto.Equal(r.requests[0], r.requests[1]) || r.requests[0].SourceEventKey != request+":1" {
		t.Fatalf("unexpected replay %v", r.requests)
	}
}
