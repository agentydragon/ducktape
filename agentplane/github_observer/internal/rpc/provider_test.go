package rpc

import (
	"context"
	"errors"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/mailbox"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func reconcile(ctx context.Context, s *Provider, c *watchClient) error {
	return (notificationprovider.Client{Dispatcher: c}).Reconcile(ctx, "github", c.watch, s.prepareWatch)
}

type watchClient struct {
	pb.SessionDispatcherServiceClient
	watch     *pb.ProviderSubscription
	decisions []*pb.DecideProviderSubscriptionRequest
	loseReply bool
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
	s := newServer(t)
	req := githubRequest("github")
	data, err := proto.Marshal(req.Source)
	if err != nil {
		t.Fatal(err)
	}
	c := &watchClient{watch: &pb.ProviderSubscription{SubscriptionId: uuid.NewString(), Identity: s.identity, SourceSpec: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}, loseReply: true}
	if err := reconcile(t.Context(), s.provider, c); err == nil {
		t.Fatal("expected lost receipt")
	}
	for range 2 {
		if err := reconcile(t.Context(), s.provider, c); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.decisions) != 1 || !c.decisions[0].GetAccepted() {
		t.Fatalf("decisions %v", c.decisions)
	}
	claim, err := s.store.ClaimSource(t.Context())
	if err != nil || claim == nil || claim.SubscriptionID.String() != c.watch.SubscriptionId || claim.Owner.Identity.UID != s.identity.Uid {
		t.Fatalf("claim: %+v %v", claim, err)
	}
}

func TestGitHubAuthorizationBeforeDecision(t *testing.T) {
	s := newServer(t)
	data, err := proto.Marshal(githubRequest("test").Source)
	if err != nil {
		t.Fatal(err)
	}
	c := &watchClient{watch: &pb.ProviderSubscription{SubscriptionId: uuid.NewString(), Identity: s.identity, SourceSpec: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}}
	s.github.failWith(errors.New("temporary"))
	if err := reconcile(t.Context(), s.provider, c); err == nil || len(c.decisions) != 0 {
		t.Fatalf("temporary: %v %v", err, c.decisions)
	}
	s.github.failWith(&sources.ProviderError{Kind: model.FailureAccessDenied, Message: "private details"})
	if err := reconcile(t.Context(), s.provider, c); err != nil || len(c.decisions) != 1 || c.decisions[0].GetAccepted() || c.decisions[0].Detail != "github source unavailable or unauthorized" {
		t.Fatalf("denied: %v %v", err, c.decisions)
	}
	if claim, err := s.store.ClaimSource(t.Context()); err != nil || claim != nil {
		t.Fatalf("unauthorized claim %+v %v", claim, err)
	}
}

type receiptClient struct {
	pb.SessionDispatcherServiceClient
	outcome  pb.ProviderDelivery_Outcome
	observed *pb.DeliverProviderObservationRequest
}

func (c *receiptClient) DeliverProviderObservation(_ context.Context, r *pb.DeliverProviderObservationRequest, _ ...grpc.CallOption) (*pb.DeliverProviderObservationResponse, error) {
	c.observed = r
	delivery := &pb.ProviderDelivery{SubscriptionId: r.SubscriptionIds[0], Outcome: c.outcome}
	if c.outcome == pb.ProviderDelivery_OUTCOME_DELIVERED {
		delivery.Cursor = 1
	}
	return &pb.DeliverProviderObservationResponse{Deliveries: []*pb.ProviderDelivery{delivery}}, nil
}

func TestObservationReceiptBeforeCheckpoint(t *testing.T) {
	id := uuid.New()
	c := new(receiptClient)
	event := mailbox.Event{SubscriptionID: id, Provider: "github", SourceEventKey: "check:1", Payload: []byte("event"), Batchable: true}
	for _, outcome := range []pb.ProviderDelivery_Outcome{pb.ProviderDelivery_OUTCOME_PENDING, pb.ProviderDelivery_OUTCOME_DELIVERED, pb.ProviderDelivery_OUTCOME_CANCELLED} {
		c.outcome = outcome
		err := mailbox.Append(t.Context(), mailbox.Observations{Client: c}, event)
		if (err != nil) != (outcome == pb.ProviderDelivery_OUTCOME_PENDING) {
			t.Fatalf("receipt %s: %v", outcome, err)
		}
		if c.observed.BatchingClass != pb.BatchingClass_BATCHING_CLASS_BATCHABLE || c.observed.SourceEventKey != event.SourceEventKey || c.observed.SubscriptionIds[0] != id.String() || string(c.observed.Payload) != "event" {
			t.Fatal(c.observed)
		}
	}
}
