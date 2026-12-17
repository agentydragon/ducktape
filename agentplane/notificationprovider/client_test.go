package notificationprovider

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
)

type receiptDispatcher struct {
	pb.SessionDispatcherClient
	deliveries []*pb.ProviderDelivery
}

func (d receiptDispatcher) DeliverProviderObservation(context.Context, *pb.DeliverProviderObservationRequest, ...grpc.CallOption) (*pb.DeliverProviderObservationResponse, error) {
	return &pb.DeliverProviderObservationResponse{Deliveries: d.deliveries}, nil
}

func TestBatchReceipts(t *testing.T) {
	request := &pb.DeliverProviderObservationRequest{
		Provider: "github", SourceEventKey: "comment:17", SubscriptionIds: []string{"a", "b"},
	}
	a := &pb.ProviderDelivery{SubscriptionId: "a", Outcome: pb.ProviderDelivery_OUTCOME_DELIVERED, Cursor: 42}
	b := &pb.ProviderDelivery{SubscriptionId: "b", Outcome: pb.ProviderDelivery_OUTCOME_PENDING}
	client := Client{Dispatcher: receiptDispatcher{deliveries: []*pb.ProviderDelivery{a, b}}}
	got, err := client.Deliver(t.Context(), request)
	if err != nil || len(got) != 2 || !Settled(got[0]) || got[0].Cursor != 42 || Settled(got[1]) {
		t.Fatalf("mixed outcomes: %v, %v", got, err)
	}

	for _, malformed := range [][]*pb.ProviderDelivery{{a}, {b, a}, {a, a}, {a, nil}, {a, b, b}} {
		client.Dispatcher = receiptDispatcher{deliveries: malformed}
		if got, err := client.Deliver(t.Context(), request); err == nil || got != nil {
			t.Errorf("unsafe receipt %v returned %v, %v", malformed, got, err)
		}
	}
}

func TestPendingSnapshot(t *testing.T) {
	reader := metrics.Global(t)
	m, err := newWatchMetrics("actions")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	active := map[string]*pb.ProviderSubscription{
		"accepted": {Accepted: true, CreatedAt: timestamppb.New(now.Add(-time.Hour)), ExpiresAt: timestamppb.New(now.Add(time.Hour))},
		"expired":  {CreatedAt: timestamppb.New(now.Add(-time.Hour)), ExpiresAt: timestamppb.New(now)},
		"new":      {CreatedAt: timestamppb.New(now), ExpiresAt: timestamppb.New(now.Add(time.Hour))},
		"waiting":  {CreatedAt: timestamppb.New(now.Add(-time.Minute)), ExpiresAt: timestamppb.New(now.Add(time.Hour))},
	}
	check := func(count int64, age float64) {
		t.Helper()
		m.sample(t.Context(), active, now)
		data := metrics.Collect(t, reader)
		pending := data[watchPrefix+"pending"].Data.(metricdata.Gauge[int64]).DataPoints[0]
		oldest := data[watchPrefix+"oldest_pending_seconds"].Data.(metricdata.Gauge[float64]).DataPoints[0]
		if pending.Value != count || oldest.Value != age || pending.Attributes.Len() != 1 || pending.Attributes.ToSlice()[0].Value.AsString() != "actions" {
			t.Fatalf("unexpected snapshot: %v", data)
		}
	}
	check(2, 60)
	active["waiting"].Accepted = true
	delete(active, "new")
	check(0, 0)
}
