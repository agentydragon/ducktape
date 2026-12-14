package rpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	pb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type watchClient struct {
	pb.SessionDispatcherClient
	watch     *pb.ProviderSubscription
	decisions []*pb.DecideProviderSubscriptionRequest
	loseReply bool
}

func (c *watchClient) ListProviderSubscriptions(_ context.Context, r *pb.ListProviderSubscriptionsRequest, _ ...grpc.CallOption) (*pb.ListProviderSubscriptionsResponse, error) {
	if r.AfterId == "" {
		return &pb.ListProviderSubscriptionsResponse{NextAfterId: uuid.NewString()}, nil
	}
	return &pb.ListProviderSubscriptionsResponse{Subscriptions: []*pb.ProviderSubscription{c.watch}}, nil
}

func (c *watchClient) DecideProviderSubscription(_ context.Context, r *pb.DecideProviderSubscriptionRequest, _ ...grpc.CallOption) (*pb.DecideProviderSubscriptionResponse, error) {
	c.decisions = append(c.decisions, r)
	c.watch.Accepted = r.GetAccepted()
	if c.loseReply {
		return nil, errors.New("lost receipt")
	}
	return &pb.DecideProviderSubscriptionResponse{Accepted: r.GetAccepted()}, nil
}

func TestRecoverProviderWatchAfterLostDecision(t *testing.T) {
	for _, provider := range []string{"actions", "github"} {
		t.Run(provider, func(t *testing.T) {
			s := newServer(t)
			old := s.subscribe(t, "legacy")
			req := createRequest("actions")
			if provider == "github" {
				req = githubRequest("github")
			}
			data, err := proto.Marshal(req.Source)
			if err != nil {
				t.Fatal(err)
			}
			c := &watchClient{watch: &pb.ProviderSubscription{SubscriptionId: uuid.NewString(), Identity: s.identity, SourceSpec: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}, loseReply: true}
			for range 3 {
				if err := s.notifications.scanProvider(t.Context(), c, provider); err != nil {
					t.Fatal(err)
				}
			}
			if len(c.decisions) != 1 || !c.decisions[0].GetAccepted() {
				t.Fatalf("decisions %v", c.decisions)
			}
			list, err := s.owner.ListSubscriptions(callContext(t), &notificationspb.ListSubscriptionsRequest{})
			if err != nil || len(list.GetSubscriptions()) != 1 || list.Subscriptions[0].Id != old.Id {
				t.Fatalf("legacy management exposed a provider checkpoint: %v %v", list, err)
			}
			for range 2 {
				if err := s.store.RetireLegacyWatches(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			claim, err := s.store.ClaimSource(t.Context())
			if err != nil || claim == nil || claim.SubscriptionID.String() != c.watch.SubscriptionId || claim.Owner.Identity.UID != s.identity.Uid {
				t.Fatalf("claim: %+v %v", claim, err)
			}
		})
	}
}

func TestActionAuthorizationBeforeDecision(t *testing.T) {
	s := newServer(t)
	data, err := proto.Marshal(createRequest("test").Source)
	if err != nil {
		t.Fatal(err)
	}
	c := &watchClient{watch: &pb.ProviderSubscription{SubscriptionId: uuid.NewString(), Identity: s.identity, SourceSpec: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}}
	s.actions.failWith(errors.New("temporary"))
	if err := s.notifications.scanProvider(t.Context(), c, "actions"); err != nil || len(c.decisions) != 0 {
		t.Fatalf("temporary: %v %v", err, c.decisions)
	}
	s.actions.failWith(&sources.ProviderError{Kind: model.FailureAccessDenied, Message: "private details"})
	if err := s.notifications.scanProvider(t.Context(), c, "actions"); err != nil || len(c.decisions) != 1 || c.decisions[0].GetAccepted() || c.decisions[0].Detail != "actions source unavailable or unauthorized" {
		t.Fatalf("denied: %v %v", err, c.decisions)
	}
	if claim, err := s.store.ClaimSource(t.Context()); err != nil || claim != nil {
		t.Fatalf("unauthorized claim %+v %v", claim, err)
	}
}

type receiptClient struct {
	pb.SessionDispatcherClient
	outcome  pb.ProviderDelivery_Outcome
	observed *pb.DeliverProviderObservationRequest
}

func (c *receiptClient) DeliverProviderObservation(_ context.Context, r *pb.DeliverProviderObservationRequest, _ ...grpc.CallOption) (*pb.DeliverProviderObservationResponse, error) {
	c.observed = r
	return &pb.DeliverProviderObservationResponse{Deliveries: []*pb.ProviderDelivery{{SubscriptionId: r.SubscriptionIds[0], Outcome: c.outcome}}}, nil
}

func TestObservationReceiptBeforeCheckpoint(t *testing.T) {
	id := uuid.New()
	c := new(receiptClient)
	event := mailbox.Event{SubscriptionID: id, Provider: "actions", SourceEventKey: "request:1", Payload: []byte("event")}
	for _, outcome := range []pb.ProviderDelivery_Outcome{pb.ProviderDelivery_OUTCOME_PENDING, pb.ProviderDelivery_OUTCOME_DELIVERED, pb.ProviderDelivery_OUTCOME_CANCELLED} {
		c.outcome = outcome
		err := mailbox.Append(t.Context(), mailbox.Observations{Client: c}, "dispatcher:"+id.String(), event)
		if (err != nil) != (outcome == pb.ProviderDelivery_OUTCOME_PENDING) {
			t.Fatalf("receipt %s: %v", outcome, err)
		}
		if c.observed.SourceEventKey != event.SourceEventKey || c.observed.SubscriptionIds[0] != id.String() || string(c.observed.Payload) != "event" {
			t.Fatal(c.observed)
		}
	}
}
