package actions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	testNamespace = "test-namespace"
	testSandbox   = "test-sandbox"
)

// testOwner is retained ServiceAccount attribution on historical Action events.
var testOwner = model.ServiceAccount{Namespace: testNamespace, Name: testSandbox}

// testIncarnation owns the subscriptions as an Identity incarnation.
var testIncarnation = subscriptionstore.Owner{Identity: model.Identity{Name: "test-identity", UID: "test-identity-uid"}}

// wireEvent is the payload the Notification Service retains for an Action event.
func wireEvent(sequence int64) string {
	return fmt.Sprintf(`{"sequence":%d,"state":"decision_pending","at":"2026-10-20T03:56:03.123456Z","actor":null}`, sequence)
}

type recordedCall struct {
	Method        string
	RequestID     string
	AfterSequence int32
	Limit         int32
	Authorization string
}

type fakeActionService struct {
	actionpb.UnimplementedActionServiceServer
	mu               sync.Mutex
	request          *actionpb.ActionRequest
	eventCount       int32
	events           []*actionpb.ActionEvent
	useEventOverride bool
	getError         error
	eventsError      error
	blockGet         bool
	calls            []recordedCall
}

func (s *fakeActionService) GetActionRequest(ctx context.Context, request *actionpb.GetActionRequestRequest) (*actionpb.GetActionRequestResponse, error) {
	s.mu.Lock()
	s.calls = append(s.calls, recordedCall{
		Method: "GetActionRequest", RequestID: request.GetRequestId(), Authorization: authorization(ctx),
	})
	response, err, block := s.request, s.getError, s.blockGet
	s.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return &actionpb.GetActionRequestResponse{ActionRequest: response}, nil
}

func (s *fakeActionService) ListActionRequestEvents(ctx context.Context, request *actionpb.ListActionRequestEventsRequest) (*actionpb.ListActionRequestEventsResponse, error) {
	s.mu.Lock()
	s.calls = append(s.calls, recordedCall{
		Method: "ListActionRequestEvents", RequestID: request.GetRequestId(),
		AfterSequence: request.GetAfterSequence(), Limit: request.GetLimit(), Authorization: authorization(ctx),
	})
	eventCount, events, override, err := s.eventCount, s.events, s.useEventOverride, s.eventsError
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if override {
		return &actionpb.ListActionRequestEventsResponse{Events: events}, nil
	}
	page := make([]*actionpb.ActionEvent, 0, request.GetLimit())
	for sequence := request.GetAfterSequence() + 1; sequence <= eventCount && int32(len(page)) < request.GetLimit(); sequence++ {
		page = append(page, wireActionEvent(sequence))
	}
	return &actionpb.ListActionRequestEventsResponse{Events: page}, nil
}

func authorization(ctx context.Context) string {
	values := metadata.ValueFromIncomingContext(ctx, "authorization")
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (s *fakeActionService) set(f func(*fakeActionService)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *fakeActionService) log() []recordedCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedCall(nil), s.calls...)
}

func wireActionEvent(sequence int32) *actionpb.ActionEvent {
	return &actionpb.ActionEvent{
		Sequence: sequence,
		State:    actionpb.ActionState_ACTION_STATE_DECISION_PENDING,
		At:       timestamppb.New(time.Date(2026, 10, 20, 3, 56, 3, 123456000, time.UTC)),
	}
}

// fakeMailbox records what the source appends to a Session's mailbox, and refuses when told to.
type fakeMailbox struct {
	mu       sync.Mutex
	appended []*dispatcherpb.AppendMailboxEventRequest
	err      error
}

func (m *fakeMailbox) AppendMailboxEvent(_ context.Context, in *dispatcherpb.AppendMailboxEventRequest, _ ...grpc.CallOption) (*dispatcherpb.AppendMailboxEventResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	m.appended = append(m.appended, in)
	return &dispatcherpb.AppendMailboxEventResponse{}, nil
}

func (m *fakeMailbox) requests() []*dispatcherpb.AppendMailboxEventRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*dispatcherpb.AppendMailboxEventRequest(nil), m.appended...)
}

func (m *fakeMailbox) fail(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

type fixture struct {
	db         *sql.DB
	store      *subscriptionstore.Store
	mailbox    *fakeMailbox
	service    *fakeActionService
	server     *grpc.Server
	connection *grpc.ClientConn
	tokenFile  string
	listener   net.Listener
	source     *Source
}

// newFixture starts from a database without the other tests' subscriptions: Claim takes whichever subscription is due.
func newFixture(t *testing.T) fixture {
	t.Helper()
	db := postgres.Open(t, database.URL)
	if _, err := db.ExecContext(t.Context(), `TRUNCATE subscription CASCADE`); err != nil {
		t.Fatal(err)
	}
	service := &fakeActionService{
		request: &actionpb.ActionRequest{CallerIdentity: &identitypb.Identity{Name: testIncarnation.Identity.Name, Uid: testIncarnation.Identity.UID}},
	}
	server := grpc.NewServer()
	actionpb.RegisterActionServiceServer(server, service)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte("test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := fixture{
		db: db, service: service, server: server, listener: listener, tokenFile: tokenFile,
		store: subscriptionstore.New(db, transaction.New(db), subscriptionstore.Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64}),
	}
	f.mailbox = &fakeMailbox{}
	f.source = &Source{Service: f.client(t, 5), Store: f.store, Mailbox: f.mailbox}
	return f
}

func (f fixture) client(t *testing.T, timeoutSeconds float64) actionpb.ActionServiceClient {
	t.Helper()
	connection, err := bearer.Dial(f.listener.Addr().String(), f.tokenFile, time.Duration(timeoutSeconds*float64(time.Second)), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close() })
	return actionpb.NewActionServiceClient(connection)
}

func (f fixture) subscribe(t *testing.T) subscriptionstore.Subscription {
	t.Helper()
	subscription, err := f.store.Subscribe(t.Context(), testIncarnation, sourceadapter.Subscribe{
		SessionID:      "test-session",
		IdempotencyKey: "test-key",
		Source:         sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}),
		LifetimeDays:   7,
	}, sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) claim(t *testing.T) subscriptionstore.Claim {
	t.Helper()
	claim, err := f.store.ClaimSource(t.Context())
	if err != nil || claim == nil {
		t.Fatalf("claim = %v, %v", claim, err)
	}
	return *claim
}

// reconcile reads the subscription's source as the worker does when it is due.
func (f fixture) reconcile(t *testing.T, claim subscriptionstore.Claim) error {
	t.Helper()
	return f.reconcileWith(t, f.source, claim)
}

func (f fixture) reconcileWith(t *testing.T, source *Source, claim subscriptionstore.Claim) error {
	t.Helper()
	if _, err := f.db.ExecContext(t.Context(), `UPDATE subscription SET next_attempt = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	due, err := f.store.Source(t.Context(), claim)
	if err != nil || due == nil {
		t.Fatalf("source = %v, %v", due, err)
	}
	return source.Process(t.Context(), claim, *due)
}

// appendedSequences are the sequences of the events appended to the mailbox, in order, each checked to be an
// event of the subscription's request in the Session.
func (f fixture) appendedSequences(t *testing.T, subscription subscriptionstore.Subscription) []int64 {
	t.Helper()
	request := subscription.Source.(sourceadapter.ActionsSource).RequestID
	var sequences []int64
	for _, appended := range f.mailbox.requests() {
		event := appended.GetEvent()
		if appended.GetSessionId() != "test-session" || event.GetProvider() != "actions" ||
			!reflect.DeepEqual(event.GetSubscriptionIds(), []string{subscription.ID.String()}) {
			t.Fatalf("appended %v, want an Actions event of %s in test-session", appended, subscription.ID)
		}
		var sequence int64
		if _, err := fmt.Sscanf(event.GetSourceEventKey(), request.String()+":%d", &sequence); err != nil {
			t.Fatalf("source event key %q is not request:sequence: %v", event.GetSourceEventKey(), err)
		}
		sequences = append(sequences, sequence)
	}
	return sequences
}

func (f fixture) actionsAfterSequence(t *testing.T, id uuid.UUID) int64 {
	t.Helper()
	var sequence int64
	if err := f.db.QueryRowContext(t.Context(), `SELECT actions_after_sequence FROM subscription WHERE id = $1`, id).Scan(&sequence); err != nil {
		t.Fatal(err)
	}
	return sequence
}

func requireEqual[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func requireFailure(t *testing.T, err error, kind model.SourceFailureKind, message string) {
	t.Helper()
	var failure *sources.ProviderError
	if !errors.As(err, &failure) {
		t.Fatalf("error = %v, want a *sources.ProviderError", err)
	}
	if failure.Kind != kind || failure.Message != message || failure.RetryAfter != 0 {
		t.Fatalf("failure = %+v, want kind %s, message %q and the default retry", *failure, kind, message)
	}
}

func TestReconcileRecordsTheEventsOfTheCallersRequest(t *testing.T) {
	f := newFixture(t)
	subscription := f.subscribe(t)
	requestID := subscription.Source.(sourceadapter.ActionsSource).RequestID
	f.service.set(func(s *fakeActionService) { s.eventCount = 3 })
	claim := f.claim(t)

	if err := f.reconcile(t, claim); err != nil {
		t.Fatal(err)
	}

	if got := f.appendedSequences(t, subscription); !reflect.DeepEqual(got, []int64{1, 2, 3}) {
		t.Fatalf("appended sequences = %v, want 1, 2, 3", got)
	}
	for i, appended := range f.mailbox.requests() {
		if got, want := string(appended.GetEvent().GetPayload()), wireEvent(int64(i+1)); !sameJSON(t, got, want) {
			t.Errorf("payload %s, want %s", got, want)
		}
	}
	requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(3))
	calls := f.service.log()
	if len(calls) != 2 || calls[0].Method != "GetActionRequest" || calls[1].Method != "ListActionRequestEvents" {
		t.Fatalf("calls = %+v, want request and event reads", calls)
	}
	for _, call := range calls {
		if call.RequestID != requestID.String() || call.Authorization != "Bearer test-token" {
			t.Errorf("call = %+v", call)
		}
	}
	if calls[1].AfterSequence != 0 || calls[1].Limit != eventsPageSize {
		t.Errorf("events request = %+v", calls[1])
	}

	// The token is read again for every RPC, and the next read resumes after the last sequence recorded.
	if err := os.WriteFile(f.tokenFile, []byte("rotated"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.service.set(func(s *fakeActionService) { s.eventCount = 5 })
	if err := f.reconcile(t, claim); err != nil {
		t.Fatal(err)
	}
	calls = f.service.log()[2:]
	if len(calls) != 2 || calls[1].AfterSequence != 3 {
		t.Errorf("second read = %+v", calls)
	}
	for _, call := range calls {
		if call.Authorization != "Bearer rotated" {
			t.Errorf("Authorization after rotation = %q", call.Authorization)
		}
	}
	if got := f.appendedSequences(t, subscription); !reflect.DeepEqual(got, []int64{1, 2, 3, 4, 5}) {
		t.Errorf("appended sequences = %v, want 1 through 5", got)
	}
}

func TestReconcileReadsALongLogAPageAtATime(t *testing.T) {
	f := newFixture(t)
	subscription := f.subscribe(t)
	f.service.set(func(s *fakeActionService) { s.eventCount = 130 })
	claim := f.claim(t)

	if err := f.reconcile(t, claim); err != nil {
		t.Fatal(err)
	}
	if got := len(f.appendedSequences(t, subscription)); got != 128 {
		t.Fatalf("events appended after the first read = %d, want 128", got)
	}
	if err := f.reconcile(t, claim); err != nil {
		t.Fatal(err)
	}
	if got := len(f.appendedSequences(t, subscription)); got != 130 {
		t.Errorf("events appended after the second read = %d, want 130", got)
	}
}

func TestReconcileDoesNotFollowRequestsWithoutItsExactIdentity(t *testing.T) {
	for name, caller := range map[string]*identitypb.Identity{
		"another Identity":                {Name: "another-identity", Uid: "another-identity-uid"},
		"same-name replacement":           {Name: testIncarnation.Identity.Name, Uid: "replacement-identity-uid"},
		"retained ServiceAccount request": nil,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.subscribe(t)
			f.service.set(func(s *fakeActionService) {
				s.request.CallerIdentity = caller
				s.request.Caller = &identitypb.ServiceAccount{Namespace: testNamespace, Name: testSandbox}
				s.request.CallerUid = proto.String("test-account-uid")
				s.eventCount = 3
			})

			err := f.reconcile(t, f.claim(t))

			requireFailure(t, err, model.FailureAccessDenied, "SourceNotOwnedError")
			for _, call := range f.service.log() {
				if call.Method == "ListActionRequestEvents" {
					t.Errorf("events were requested: %+v", call)
				}
			}
			if got := len(f.mailbox.requests()); got != 0 {
				t.Errorf("events appended = %d", got)
			}
		})
	}
}

func TestEventsReturnsTheOwnersEventsAndRefusesAnotherIdentity(t *testing.T) {
	f := newFixture(t)
	f.service.set(func(s *fakeActionService) {
		s.useEventOverride = true
		s.events = []*actionpb.ActionEvent{wireActionEvent(2)}
	})
	request := uuid.New()

	events, err := f.source.Events(t.Context(), testIncarnation, request, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Sequence != 2 || events[0].State != actionpb.ActionState_ACTION_STATE_DECISION_PENDING {
		t.Errorf("events = %+v, want the second", events)
	}
	call := f.service.log()[1]
	if call.AfterSequence != 1 || call.Limit != eventsPageSize || call.RequestID != request.String() {
		t.Errorf("events call = %+v", call)
	}

	_, err = f.source.Events(t.Context(), subscriptionstore.Owner{Identity: model.Identity{Name: "another-identity", UID: "another-identity-uid"}}, request, 0)
	requireFailure(t, err, model.FailureAccessDenied, "SourceNotOwnedError")
}

func TestEventsMapsTheActionEventActors(t *testing.T) {
	f := newFixture(t)
	f.service.set(func(s *fakeActionService) {
		s.useEventOverride = true
		s.events = []*actionpb.ActionEvent{
			{
				Sequence: 1, State: actionpb.ActionState_ACTION_STATE_ALLOWED,
				At: timestamppb.New(time.Date(2026, 10, 20, 3, 56, 3, 123456000, time.UTC)),
				Actor: &actionpb.Principal{Principal: &actionpb.Principal_Caller{Caller: &identitypb.ServiceAccount{
					Namespace: testNamespace, Name: testSandbox,
				}}},
			},
			{
				Sequence: 2, State: actionpb.ActionState_ACTION_STATE_DENIED,
				At: timestamppb.New(time.Date(2026, 10, 20, 3, 56, 4, 0, time.UTC)),
				Actor: &actionpb.Principal{Principal: &actionpb.Principal_Operator{Operator: &actionpb.Operator{
					Issuer: "test-issuer", Subject: "test-subject",
				}}},
			},
		}
	})

	events, err := f.source.Events(t.Context(), testIncarnation, uuid.New(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].State != actionpb.ActionState_ACTION_STATE_ALLOWED || events[1].State != actionpb.ActionState_ACTION_STATE_DENIED {
		t.Fatalf("events = %+v", events)
	}
	if actor := events[0].Actor.GetCaller(); actor.GetNamespace() != testOwner.Namespace || actor.GetName() != testOwner.Name {
		t.Errorf("caller actor = %#v", events[0].Actor)
	}
	if actor := events[1].Actor.GetOperator(); actor.GetIssuer() != "test-issuer" || actor.GetSubject() != "test-subject" {
		t.Errorf("operator actor = %#v", events[1].Actor)
	}
}

func TestReconcileClassifiesActionServiceResponses(t *testing.T) {
	for name, tc := range map[string]struct {
		read    string
		setup   func(*fakeActionService)
		kind    model.SourceFailureKind
		message string
	}{
		"request not found": {
			read: "request", setup: func(s *fakeActionService) { s.getError = status.Error(codes.NotFound, "test detail") },
			kind: model.FailureAccessDenied, message: "NotFound",
		},
		"request unauthenticated": {
			read: "request", setup: func(s *fakeActionService) { s.getError = status.Error(codes.Unauthenticated, "test detail") },
			kind: model.FailureAccessDenied, message: "Unauthenticated",
		},
		"request unavailable": {
			read: "request", setup: func(s *fakeActionService) {
				s.getError = status.Error(codes.Unavailable, "the bearer token file is empty")
			},
			kind: model.FailureUnavailable, message: "TransportError",
		},
		"request invalid": {
			read: "request", setup: func(s *fakeActionService) { s.getError = status.Error(codes.InvalidArgument, "test detail") },
			kind: model.FailureProcessingError, message: "InvalidArgument",
		},
		"events permission denied": {
			read: "events", setup: func(s *fakeActionService) { s.eventsError = status.Error(codes.PermissionDenied, "test detail") },
			kind: model.FailureAccessDenied, message: "PermissionDenied",
		},
		"events rate limited": {
			read: "events", setup: func(s *fakeActionService) { s.eventsError = status.Error(codes.ResourceExhausted, "test detail") },
			kind: model.FailureRateLimited, message: "ResourceExhausted",
		},
		"events server failure": {
			read: "events", setup: func(s *fakeActionService) { s.eventsError = status.Error(codes.Internal, "test detail") },
			kind: model.FailureUnavailable, message: "TransportError",
		},
		"request without receipt": {
			read: "request", setup: func(s *fakeActionService) { s.request = nil },
			kind: model.FailureProcessingError, message: "ValidationError",
		},
		"request without Identity": {
			read: "request", setup: func(s *fakeActionService) { s.request.CallerIdentity = nil },
			kind: model.FailureAccessDenied, message: "SourceNotOwnedError",
		},
		"Identity without a name": {
			read: "request", setup: func(s *fakeActionService) { s.request.CallerIdentity.Name = "" },
			kind: model.FailureAccessDenied, message: "SourceNotOwnedError",
		},
		"Identity without a UID": {
			read: "request", setup: func(s *fakeActionService) { s.request.CallerIdentity.Uid = "" },
			kind: model.FailureAccessDenied, message: "SourceNotOwnedError",
		},
		"event without a sequence": {
			read: "events", setup: func(s *fakeActionService) {
				s.useEventOverride, s.events = true, []*actionpb.ActionEvent{{At: wireActionEvent(1).GetAt(), State: actionpb.ActionState_ACTION_STATE_ALLOWED}}
			},
			kind: model.FailureProcessingError, message: "ValidationError",
		},
		"event with an unknown state": {
			read: "events", setup: func(s *fakeActionService) {
				event := wireActionEvent(1)
				event.State = actionpb.ActionState(99)
				s.useEventOverride, s.events = true, []*actionpb.ActionEvent{event}
			},
			kind: model.FailureProcessingError, message: "ValidationError",
		},
		"event without a time": {
			read: "events", setup: func(s *fakeActionService) {
				event := wireActionEvent(1)
				event.At = nil
				s.useEventOverride, s.events = true, []*actionpb.ActionEvent{event}
			},
			kind: model.FailureProcessingError, message: "ValidationError",
		},
		"event with an invalid actor": {
			read: "events", setup: func(s *fakeActionService) {
				event := wireActionEvent(1)
				event.Actor = &actionpb.Principal{Principal: &actionpb.Principal_Operator{Operator: &actionpb.Operator{Issuer: ""}}}
				s.useEventOverride, s.events = true, []*actionpb.ActionEvent{event}
			},
			kind: model.FailureProcessingError, message: "ValidationError",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.subscribe(t)
			f.service.set(tc.setup)
			err := f.reconcile(t, f.claim(t))

			requireFailure(t, err, tc.kind, tc.message)
			calls := f.service.log()
			for _, call := range calls {
				if tc.read == "request" && call.Method == "ListActionRequestEvents" {
					t.Error("events were read after the request failed validation")
				}
			}
			if got := len(f.mailbox.requests()); got != 0 {
				t.Errorf("events appended = %d", got)
			}
		})
	}
}

func TestReconcileShowsAnUnreachableActionServiceAsUnavailable(t *testing.T) {
	f := newFixture(t)
	f.subscribe(t)
	claim := f.claim(t)
	f.server.Stop()

	requireFailure(t, f.reconcile(t, claim), model.FailureUnavailable, "TransportError")
}

func TestReconcileShowsAnActionServiceCallThatExceedsItsTimeoutAsUnavailable(t *testing.T) {
	f := newFixture(t)
	f.subscribe(t)
	claim := f.claim(t)
	f.service.set(func(s *fakeActionService) { s.blockGet = true })
	impatient := &Source{Service: f.client(t, 0.05), Store: f.store, Mailbox: f.mailbox}

	requireFailure(t, f.reconcileWith(t, impatient, claim), model.FailureUnavailable, "TransportError")
}

// A cancelled read is the worker stopping, not a source to show as failing.
func TestReconcileReturnsTheCancellationOfItsContext(t *testing.T) {
	f := newFixture(t)
	f.subscribe(t)
	claim := f.claim(t)
	if _, err := f.db.ExecContext(t.Context(), `UPDATE subscription SET next_attempt = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	due, err := f.store.Source(t.Context(), claim)
	if err != nil || due == nil {
		t.Fatalf("source = %v, %v", due, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err = f.source.Process(ctx, claim, *due)

	var failure *sources.ProviderError
	if !errors.Is(err, context.Canceled) || errors.As(err, &failure) {
		t.Errorf("error = %v, want the context's cancellation", err)
	}
}

func TestReconcileRefusesAGapInTheLogAndRecordsNothing(t *testing.T) {
	f := newFixture(t)
	subscription := f.subscribe(t)
	f.service.set(func(s *fakeActionService) {
		s.useEventOverride = true
		s.events = []*actionpb.ActionEvent{wireActionEvent(2), wireActionEvent(3)}
	})

	err := f.reconcile(t, f.claim(t))

	requireFailure(t, err, model.FailureProcessingError, "ConflictError")
	if got := len(f.mailbox.requests()); got != 0 {
		t.Errorf("events appended = %d", got)
	}
	requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(0))
}

// Python stops the worker when its projected token cannot be read; the failure is not shown and retried.
func TestAnUnreadableTokenIsNotAFailureOfTheSubscription(t *testing.T) {
	f := newFixture(t)
	f.subscribe(t)
	claim := f.claim(t)
	if err := os.Remove(f.tokenFile); err != nil {
		t.Fatal(err)
	}

	err := f.reconcile(t, claim)

	var failure *sources.ProviderError
	if err == nil || errors.As(err, &failure) || status.Code(err) != codes.Unavailable {
		t.Errorf("error = %v, want an unclassified token-file Unavailable error", err)
	}
	if got := f.service.log(); len(got) != 0 {
		t.Errorf("calls were made without a token: %+v", got)
	}
}

func sameJSON(t *testing.T, got, want string) bool {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(got), &a); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("%s: %v", want, err)
	}
	return reflect.DeepEqual(a, b)
}

func TestActionsRequireTheExactRecordedIdentityUID(t *testing.T) {
	for _, uid := range []string{"", "replacement-identity-uid"} {
		t.Run(uid, func(t *testing.T) {
			f := newFixture(t)
			f.subscribe(t)
			f.service.set(func(s *fakeActionService) { s.request.CallerIdentity.Uid = uid; s.eventCount = 3 })
			err := f.reconcile(t, f.claim(t))
			requireFailure(t, err, model.FailureAccessDenied, "SourceNotOwnedError")
			for _, call := range f.service.log() {
				if call.Method == "ListActionRequestEvents" {
					t.Fatal("read events without a matching caller UID")
				}
			}
			if appended := f.mailbox.requests(); len(appended) != 0 {
				t.Fatalf("events appended = %v", appended)
			}
		})
	}
}

func TestIdentityCancellationActorSurvivesTheSourceAndTheMailboxPayload(t *testing.T) {
	f := newFixture(t)
	f.subscribe(t)
	actor := &actionpb.Principal{Principal: &actionpb.Principal_CallerIdentity{CallerIdentity: &identitypb.Identity{Name: "cancelling-identity", Uid: "original-canceller-uid"}}}
	f.service.set(func(s *fakeActionService) {
		event := wireActionEvent(1)
		event.State = actionpb.ActionState_ACTION_STATE_CANCELLED
		event.Actor = actor
		s.useEventOverride, s.events = true, []*actionpb.ActionEvent{event}
	})
	if err := f.reconcile(t, f.claim(t)); err != nil {
		t.Fatal(err)
	}
	appended := f.mailbox.requests()
	if len(appended) != 1 {
		t.Fatalf("appended = %v", appended)
	}
	var event storagecodec.ActionEvent
	if err := json.Unmarshal(appended[0].GetEvent().GetPayload(), &event); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(event.Actor, actor) || event.State != actionpb.ActionState_ACTION_STATE_CANCELLED {
		t.Fatalf("appended cancellation = %+v", event)
	}
}

func TestAnEventIsAppendedBeforeTheSubscriptionMovesPast(t *testing.T) {
	f := newFixture(t)
	subscription := f.subscribe(t)
	f.service.set(func(s *fakeActionService) { s.eventCount = 3 })
	claim := f.claim(t)
	f.mailbox.fail(status.Error(codes.Unavailable, "test outage"))

	requireFailure(t, f.reconcile(t, claim), model.FailureUnavailable, "TransportError")
	// Nothing was recorded: the subscription still starts at the same sequence, so the next read repeats the append.
	requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(0))

	f.mailbox.fail(nil)
	if err := f.reconcile(t, claim); err != nil {
		t.Fatal(err)
	}
	requireEqual(t, f.appendedSequences(t, subscription), []int64{1, 2, 3})
	requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(3))
}

func TestAMailboxRefusalIsAProcessingErrorOfTheSubscription(t *testing.T) {
	f := newFixture(t)
	subscription := f.subscribe(t)
	f.service.set(func(s *fakeActionService) { s.eventCount = 1 })
	f.mailbox.fail(status.Error(codes.FailedPrecondition, "session has no mailbox"))

	requireFailure(t, f.reconcile(t, f.claim(t)), model.FailureProcessingError, "MailboxError")
	requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(0))
}

func TestMailboxRefusalsUseTypedDetailsAndLeaveTheCursorInPlace(t *testing.T) {
	for _, tc := range []struct {
		reason dispatcherpb.MailboxAppendRefusal_Reason
		want   string
	}{
		{dispatcherpb.MailboxAppendRefusal_REASON_SESSION_CLOSED, model.MailboxSessionClosed},
		{dispatcherpb.MailboxAppendRefusal_REASON_NO_MAILBOX, model.MailboxMissing},
		{dispatcherpb.MailboxAppendRefusal_Reason(123), model.MailboxError},
	} {
		t.Run(tc.reason.String(), func(t *testing.T) {
			f := newFixture(t)
			subscription := f.subscribe(t)
			f.service.set(func(s *fakeActionService) { s.eventCount = 1 })
			refusal, err := status.New(codes.FailedPrecondition, "opaque upstream message").WithDetails(&dispatcherpb.MailboxAppendRefusal{Reason: tc.reason})
			if err != nil {
				t.Fatal(err)
			}
			f.mailbox.fail(refusal.Err())
			requireFailure(t, f.reconcile(t, f.claim(t)), model.FailureProcessingError, tc.want)
			requireEqual(t, f.actionsAfterSequence(t, subscription.ID), int64(0))
		})
	}
}
