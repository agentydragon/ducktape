package notificationprovider

import (
	"context"
	"testing"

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
