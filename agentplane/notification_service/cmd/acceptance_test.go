package main

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	mailboxtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/mailbox/testing"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ownedActions is an Action Service whose requests were each submitted by the Identity that owners names,
// and whose log holds a pending decision and then a denial.
type ownedActions struct {
	actionpb.UnimplementedActionServiceServer
	owners map[string]string
}

func (a ownedActions) GetActionRequest(_ context.Context, request *actionpb.GetActionRequestRequest) (*actionpb.GetActionRequestResponse, error) {
	owner, known := a.owners[request.GetRequestId()]
	if !known {
		return nil, status.Error(codes.NotFound, "test-action-not-found")
	}
	if acceptanceWorkloads == nil {
		return nil, status.Error(codes.NotFound, "test Identity workload is not configured")
	}
	var identity auth.Identity
	switch owner {
	case sandboxName:
		identity = acceptanceWorkloads.sandbox.Identity
	case otherName:
		identity = acceptanceWorkloads.other.Identity
	default:
		return nil, status.Error(codes.NotFound, "test Identity workload is not configured")
	}
	return &actionpb.GetActionRequestResponse{ActionRequest: &actionpb.ActionRequest{
		CallerIdentity: &identitypb.Identity{Name: identity.Name, Uid: string(identity.UID)},
	}}, nil
}

func (a ownedActions) ListActionRequestEvents(_ context.Context, request *actionpb.ListActionRequestEventsRequest) (*actionpb.ListActionRequestEventsResponse, error) {
	if _, known := a.owners[request.GetRequestId()]; !known {
		return nil, status.Error(codes.NotFound, "test-action-not-found")
	}
	response := &actionpb.ListActionRequestEventsResponse{}
	for sequence, state := range []actionpb.ActionState{
		actionpb.ActionState_ACTION_STATE_DECISION_PENDING,
		actionpb.ActionState_ACTION_STATE_DENIED,
	} {
		sequence++
		if int64(sequence) > request.GetAfterSequence() && int32(len(response.Events)) < request.GetLimit() {
			response.Events = append(response.Events, &actionpb.ActionEvent{
				Sequence: int64(sequence), State: state, At: timestamppb.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
			})
		}
	}
	return response, nil
}

type mailboxDispatcher struct {
	openingDispatcher
	mailbox   mailboxtesting.Fake
	provider  string
	watches   []*dispatcherpb.ProviderSubscription
	decisions sync.Map
}

func (d *mailboxDispatcher) watch(t *testing.T, source *notificationspb.Source) string {
	t.Helper()
	data, err := proto.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	d.watches = append(d.watches, &dispatcherpb.ProviderSubscription{SubscriptionId: id, SourceSpec: data, ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))})
	return id
}

func (d *mailboxDispatcher) ListProviderSubscriptions(ctx context.Context, r *dispatcherpb.ListProviderSubscriptionsRequest) (*dispatcherpb.ListProviderSubscriptionsResponse, error) {
	out := new(dispatcherpb.ListProviderSubscriptionsResponse)
	if r.Provider != d.provider {
		return out, nil
	}
	session, err := d.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: testSession})
	if err != nil {
		return nil, err
	}
	for _, watch := range d.watches {
		w := proto.CloneOf(watch)
		w.Identity = session.Session.Identity
		if accepted, ok := d.decisions.Load(w.SubscriptionId); ok {
			if !accepted.(bool) {
				continue
			}
			w.Accepted = true
		}
		out.Subscriptions = append(out.Subscriptions, w)
	}
	return out, nil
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
	_, err := d.mailbox.AppendMailboxEvent(ctx, &dispatcherpb.AppendMailboxEventRequest{SessionId: testSession, Event: &dispatcherpb.MailboxEvent{Provider: r.Provider, SourceEventKey: r.SourceEventKey, SubscriptionIds: r.SubscriptionIds, Payload: r.Payload}})
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.DeliverProviderObservationResponse{Deliveries: []*dispatcherpb.ProviderDelivery{{SubscriptionId: id, Outcome: dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED}}}, nil
}

func (openingDispatcher) ListSubscriptions(context.Context, *dispatcherpb.ListSubscriptionsRequest) (*dispatcherpb.ListSubscriptionsResponse, error) {
	return &dispatcherpb.ListSubscriptionsResponse{}, nil
}

type openingDispatcher struct {
	dispatcherpb.UnimplementedSessionDispatcherServer
}

func (openingDispatcher) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if request.GetSessionId() != testSession {
		return nil, status.Error(codes.NotFound, "opening not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: &dispatcherpb.Session{
		SessionId: testSession,
		Identity: &identitypb.Identity{
			Name: acceptanceWorkloads.sandbox.Identity.Name, Uid: string(acceptanceWorkloads.sandbox.Identity.UID),
		},
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: sandboxName, Uid: sandboxUID}}}},
	}}, nil
}

func wake(t *testing.T, service running) {
	t.Helper()
	for _, query := range []string{
		`UPDATE subscription SET next_attempt = now()`,
		`SELECT pg_notify('agentplane_notification_work', '')`,
	} {
		if _, err := service.db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
}

// An agent follows an Action through gRPC: the service appends the request's events to the Session's mailbox in the
// Dispatcher, and only the owner's request is followed.
func TestAnAgentFollowsAnActionIntoTheSessionsMailbox(t *testing.T) {
	mine, theirs := uuid.NewString(), uuid.NewString()
	peers := peertlstesting.NewCA(t)
	actionService := servePeer(t, peers, peertls.ActionsURI, func(server *grpc.Server) {
		actionpb.RegisterActionServiceServer(server, ownedActions{owners: map[string]string{mine: sandboxName, theirs: otherName}})
	})
	dispatcher := &mailboxDispatcher{provider: "actions"}
	follow := func(request string) string {
		return dispatcher.watch(t, &notificationspb.Source{Provider: &notificationspb.Source_Actions{Actions: &notificationspb.ActionsSource{RequestId: request}}})
	}
	denied, id := follow(theirs), follow(mine)
	dispatcherAddress := servePeer(t, peers, peertls.SessionDispatcherURI, func(s *grpc.Server) { dispatcherpb.RegisterSessionDispatcherServer(s, dispatcher) })
	service := start(t, func(c *config) {
		c.settings.Actions = actionsPeer(t, peers, actionService)
		c.settings.SessionDispatcher = dispatcherPeer(t, peers, dispatcherAddress)
	})

	eventually.Eventually(t, "both accepted events and the refusal", func() bool {
		wake(t, service)
		accepted, ok := dispatcher.decisions.Load(denied)
		return ok && accepted == false && len(dispatcher.mailbox.Requests()) >= 2
	})

	var states []any
	for i, appended := range dispatcher.mailbox.Requests() {
		event := appended.GetEvent()
		if appended.GetSessionId() != testSession || event.GetProvider() != "actions" ||
			event.GetSourceEventKey() != mine+":"+strconv.Itoa(i+1) ||
			!reflect.DeepEqual(event.GetSubscriptionIds(), []string{id}) {
			t.Errorf("appended %d = %v, want event %d of request %s for subscription %v", i, appended, i+1, mine, id)
		}
		var payload map[string]any
		if err := json.Unmarshal(event.GetPayload(), &payload); err != nil {
			t.Fatal(err)
		}
		states = append(states, payload["state"])
	}
	if !reflect.DeepEqual(states, []any{"decision_pending", "denied"}) {
		t.Errorf("event states = %v, want the Action's two states", states)
	}
}
