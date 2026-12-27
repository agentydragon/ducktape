package main

import (
	"context"
	"sync"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	mailboxtesting "github.com/agentydragon/ducktape/agentplane/github_observer/internal/mailbox/testing"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type mailboxDispatcher struct {
	openingDispatcher
	mailbox   mailboxtesting.Fake
	provider  string
	watches   []*dispatcherpb.ProviderSubscription
	decisions sync.Map
	reports   sync.Map
	refresh   chan struct{}
}

func (d *mailboxDispatcher) watch(t *testing.T, source *notificationspb.Source) string {
	t.Helper()
	data, err := proto.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	d.mailbox.Route(id, testSession)
	d.watches = append(d.watches, &dispatcherpb.ProviderSubscription{SubscriptionId: id.String(), SourceSpec: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))})
	return id.String()
}

func (d *mailboxDispatcher) WatchProviderSubscriptions(r *dispatcherpb.WatchProviderSubscriptionsRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchProviderSubscriptionsResponse]) error {
	ctx := stream.Context()
	if r.Provider != d.provider {
		return status.Error(codes.InvalidArgument, "unexpected provider")
	}
	session, err := d.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: testSession})
	if err != nil {
		return err
	}
	for {
		for _, watch := range d.watches {
			w := proto.CloneOf(watch)
			w.Identity = session.Session.Identity
			if accepted, ok := d.decisions.Load(w.SubscriptionId); ok {
				if !accepted.(bool) {
					continue
				}
				w.Accepted = true
			}
			if err := stream.Send(&dispatcherpb.WatchProviderSubscriptionsResponse{Change: &dispatcherpb.WatchProviderSubscriptionsResponse_Upsert{Upsert: w}}); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-d.refresh:
		}
	}
}

func (d *mailboxDispatcher) ReportProviderStatus(_ context.Context, request *dispatcherpb.ReportProviderStatusRequest) (*dispatcherpb.ReportProviderStatusResponse, error) {
	sub := request.GetSubscription()
	d.reports.Store(sub.GetId(), sub)
	return &dispatcherpb.ReportProviderStatusResponse{}, nil
}

func (d *mailboxDispatcher) DecideProviderSubscription(_ context.Context, r *dispatcherpb.DecideProviderSubscriptionRequest) (*dispatcherpb.DecideProviderSubscriptionResponse, error) {
	d.decisions.Store(r.SubscriptionId, r.GetAccepted())
	return &dispatcherpb.DecideProviderSubscriptionResponse{Accepted: r.GetAccepted()}, nil
}

func (d *mailboxDispatcher) DeliverProviderObservation(ctx context.Context, r *dispatcherpb.DeliverProviderObservationRequest) (*dispatcherpb.DeliverProviderObservationResponse, error) {
	id := r.SubscriptionIds[0]
	if accepted, _ := d.decisions.Load(id); accepted != true {
		return nil, status.Error(codes.FailedPrecondition, "unaccepted watch")
	}
	_, err := d.mailbox.AppendMailboxEvent(ctx, &dispatcherpb.AppendMailboxEventRequest{Event: &dispatcherpb.MailboxEvent{Provider: r.Provider, SourceEventKey: r.SourceEventKey, SubscriptionIds: r.SubscriptionIds, Payload: r.Payload}})
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.DeliverProviderObservationResponse{Deliveries: []*dispatcherpb.ProviderDelivery{{SubscriptionId: id, Outcome: dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED, Cursor: 1}}}, nil
}

func (openingDispatcher) ListSubscriptions(context.Context, *dispatcherpb.ListSubscriptionsRequest) (*dispatcherpb.ListSubscriptionsResponse, error) {
	return &dispatcherpb.ListSubscriptionsResponse{}, nil
}

type openingDispatcher struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
}

func (openingDispatcher) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if request.GetSessionId() != testSession {
		return nil, status.Error(codes.NotFound, "opening not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: &dispatcherpb.Session{
		SessionId: testSession,
		Identity: &identitypb.Identity{
			Name: acceptanceWorkloads.environment.Identity.Name, Uid: string(acceptanceWorkloads.environment.Identity.UID),
		},
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: sandboxName, Uid: environmentUID}}}},
	}}, nil
}
