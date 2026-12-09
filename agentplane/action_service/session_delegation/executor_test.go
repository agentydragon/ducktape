package sessiondelegation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_delegation/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/protoadapt"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	testCallerNamespace = "test-namespace"
	testCallerName      = "sandbox-one"
	testCallerUID       = "caller-uid-1"
	testSessionID       = "11111111-1111-4111-8111-111111111111"
	testCommandID       = "22222222-2222-4222-8222-222222222222"
)

type delegatedBackend struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	dispatcherpb.UnimplementedSessionDispatcherServer
	historypb.UnimplementedHistoryServiceServer
	testing *testing.T
	direct  bool
	// identity, when set, is the Identity every call must be delegated for instead of the
	// test ServiceAccount.
	identity       *identitypb.Identity
	gotOpen        *dispatcherpb.CreateSessionRequest
	openErr        error
	openCalls      int
	gotSubmit      *dispatcherpb.SubmitInputRequest
	submitCalls    int
	interruptCalls int
	gotList        *environmentpb.ListEnvironmentsRequest
	gotGet         *environmentpb.GetEnvironmentRequest
	gotResume      *environmentpb.ResumeEnvironmentRequest
	resumeResponse *environmentpb.ResumeEnvironmentResponse
	resumeErr      error
	resumeCalls    int
	lookup         *dispatcherpb.Dispatch
	lookupErr      error
	cancels        int
	opening        *dispatcherpb.Session
	summary        *historypb.SessionSummary
	summaryErr     error
	readEvents     func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error)
	gotSummary     *historypb.GetSessionSummaryRequest
	gotReadEvents  *historypb.ReadSessionEventsRequest
}

func (b *delegatedBackend) ListEnvironments(ctx context.Context, request *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	b.assertCaller(ctx)
	b.gotList = proto.Clone(request).(*environmentpb.ListEnvironmentsRequest)
	return &environmentpb.ListEnvironmentsResponse{
		Items:         []*environmentpb.EnvironmentDescriptor{{Target: &identitypb.EnvironmentTarget{Namespace: testCallerNamespace, Name: "sandbox-one", Uid: "sandbox-uid-1"}}},
		NextPageToken: "next-page",
	}, nil
}

func (b *delegatedBackend) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error) {
	b.assertCaller(ctx)
	b.gotGet = proto.Clone(request).(*environmentpb.GetEnvironmentRequest)
	// The Sandbox acts as the delegating Identity.
	name := "test-identity"
	if b.identity != nil {
		name = b.identity.GetName()
	}
	return &environmentpb.EnvironmentDescriptor{Target: proto.Clone(request.GetTarget()).(*identitypb.EnvironmentTarget), IdentityName: &name}, nil
}

func (b *delegatedBackend) ResumeEnvironment(ctx context.Context, request *environmentpb.ResumeEnvironmentRequest) (*environmentpb.ResumeEnvironmentResponse, error) {
	b.assertCaller(ctx)
	b.resumeCalls++
	b.gotResume = proto.Clone(request).(*environmentpb.ResumeEnvironmentRequest)
	if b.resumeErr != nil {
		return nil, b.resumeErr
	}
	if b.resumeResponse != nil {
		return proto.Clone(b.resumeResponse).(*environmentpb.ResumeEnvironmentResponse), nil
	}
	return &environmentpb.ResumeEnvironmentResponse{
		Target:  proto.Clone(request.GetTarget()).(*identitypb.EnvironmentTarget),
		Outcome: environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED,
	}, nil
}

func (b *delegatedBackend) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	b.assertCaller(ctx)
	if b.opening == nil {
		return nil, status.Error(codes.NotFound, "opening not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: proto.Clone(b.opening).(*dispatcherpb.Session)}, nil
}

func (b *delegatedBackend) GetSessionSummary(ctx context.Context, request *historypb.GetSessionSummaryRequest) (*historypb.SessionSummary, error) {
	b.assertCaller(ctx)
	b.gotSummary = proto.Clone(request).(*historypb.GetSessionSummaryRequest)
	if b.summaryErr != nil {
		return nil, b.summaryErr
	}
	if b.summary == nil {
		return nil, status.Error(codes.NotFound, "summary not found")
	}
	return proto.Clone(b.summary).(*historypb.SessionSummary), nil
}

func (b *delegatedBackend) ReadSessionEvents(ctx context.Context, request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
	b.assertCaller(ctx)
	b.gotReadEvents = proto.Clone(request).(*historypb.ReadSessionEventsRequest)
	if b.readEvents == nil {
		return nil, status.Error(codes.NotFound, "history not found")
	}
	return b.readEvents(request)
}

func (b *delegatedBackend) assertCaller(ctx context.Context) {
	b.testing.Helper()
	metadata, ok := metadata.FromIncomingContext(ctx)
	if b.direct {
		if len(metadata.Get("authorization")) != 0 || len(metadata.Get(auth.DelegationMetadataKey)) != 0 {
			b.testing.Error("direct service profile attached delegation metadata")
		}
		return
	}
	if !ok || len(metadata.Get("authorization")) != 1 || metadata.Get("authorization")[0] != "Agentplane-Delegated delegated-test-token" {
		b.testing.Fatalf("authorization metadata = %v", metadata.Get("authorization"))
	}
	values := metadata.Get(auth.DelegationMetadataKey)
	if len(values) != 1 {
		b.testing.Fatalf("delegation metadata values = %d", len(values))
	}
	var envelope delegationpb.Delegation
	if err := proto.Unmarshal([]byte(values[0]), &envelope); err != nil {
		b.testing.Fatalf("unmarshal delegation envelope: %v", err)
	}
	if envelope.GetAction().GetRequestId() != testRequestID.String() || envelope.GetAction().GetExecutionId() != testExecutionID.String() {
		b.testing.Fatalf("delegation envelope = %v", &envelope)
	}
	wantIdentity := b.identity
	if wantIdentity == nil {
		wantIdentity = &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"}
	}
	if !proto.Equal(envelope.GetIdentity(), wantIdentity) {
		b.testing.Fatalf("delegation envelope = %v, want it for Identity %v", &envelope, wantIdentity)
	}
}

func (b *delegatedBackend) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	b.assertCaller(ctx)
	b.openCalls++
	if b.openErr != nil {
		return nil, b.openErr
	}
	b.gotOpen = proto.Clone(request).(*dispatcherpb.CreateSessionRequest)
	return &dispatcherpb.CreateSessionResponse{Session: &dispatcherpb.Session{
		SessionId: request.GetSessionId(), Placement: request.GetSpec().GetPlacement(),
		Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_WAITING},
	}}, nil
}

func (b *delegatedBackend) SubmitInput(ctx context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	b.assertCaller(ctx)
	b.submitCalls++
	b.gotSubmit = proto.Clone(request).(*dispatcherpb.SubmitInputRequest)
	return &dispatcherpb.SubmitInputResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: request.GetSessionId(), Sandbox: "sandbox-one",
		SandboxUid: request.GetExpectedSandboxUid(), Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
		State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}, nil
}

func (b *delegatedBackend) GetDispatch(ctx context.Context, request *dispatcherpb.GetDispatchRequest) (*dispatcherpb.GetDispatchResponse, error) {
	b.assertCaller(ctx)
	if b.lookupErr != nil {
		return nil, b.lookupErr
	}
	if b.lookup == nil || b.lookup.GetCommandId() != request.GetCommandId() {
		return nil, status.Error(codes.NotFound, "dispatch not found")
	}
	return &dispatcherpb.GetDispatchResponse{Dispatch: proto.Clone(b.lookup).(*dispatcherpb.Dispatch)}, nil
}

func (b *delegatedBackend) CancelDispatch(ctx context.Context, request *dispatcherpb.CancelDispatchRequest) (*dispatcherpb.CancelDispatchResponse, error) {
	b.assertCaller(ctx)
	b.cancels++
	if request.GetCommandId() != testCommandID {
		return nil, status.Error(codes.InvalidArgument, "wrong command")
	}
	return &dispatcherpb.CancelDispatchResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: testSessionID,
		Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
		State:     dispatcherpb.DeliveryState_DELIVERY_STATE_CANCELLED_IN_DISPATCHER,
	}}, nil
}

func (b *delegatedBackend) InterruptTurn(ctx context.Context, request *dispatcherpb.InterruptTurnRequest) (*dispatcherpb.InterruptTurnResponse, error) {
	b.assertCaller(ctx)
	b.interruptCalls++
	return &dispatcherpb.InterruptTurnResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.GetCommandId(), SessionId: request.GetSessionId(), Operation: commandpb.Operation_OPERATION_INTERRUPT_TURN, State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER}}, nil
}

type unavailableHistoryClient struct{ historypb.HistoryServiceClient }

func (unavailableHistoryClient) FollowSession(
	context.Context,
	*historypb.FollowSessionRequest,
	...grpc.CallOption,
) (historypb.HistoryService_FollowSessionClient, error) {
	return nil, status.Error(codes.Unavailable, "private history detail")
}

var (
	testRequestID   = uuid.MustParse("33333333-3333-4333-8333-333333333333")
	testExecutionID = uuid.MustParse("44444444-4444-4444-8444-444444444444")
)

func newDelegatedExecutor(t *testing.T, backend *delegatedBackend) *Executor {
	return newDelegatedExecutorForGroup(t, backend, "sessions")
}

func newDelegatedExecutorForGroup(t *testing.T, backend *delegatedBackend, group string) *Executor {
	t.Helper()
	server := grpc.NewServer()
	environmentpb.RegisterEnvironmentServiceServer(server, backend)
	dispatcherpb.RegisterSessionDispatcherServer(server, backend)
	historypb.RegisterHistoryServiceServer(server, backend)
	serverAddr := grpcserver.Serve(t, server)
	tokenFile := filepath.Join(t.TempDir(), "dispatcher-token")
	if err := os.WriteFile(tokenFile, []byte("delegated-test-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	connection, err := workloadgrpc.DialDelegated(serverAddr, tokenFile, 2_000_000_000, nil, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	executor, err := NewExecutor(group, environmentpb.NewEnvironmentServiceClient(connection),
		dispatcherpb.NewSessionDispatcherClient(connection), historypb.NewHistoryServiceClient(connection), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}

func TestEnvironmentReadsForwardRecordedCallerAndExactTarget(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutorForGroup(t, backend, "environments")
	list := requestFor("list", map[string]any{"limit": 7, "page_token": "cursor-1"})
	list.Action.Group = contract.GroupEnvironments
	list.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	listOutcome, err := executor.attempt(t.Context(), list)
	if err != nil || listOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("list outcome=%+v error=%v", listOutcome, err)
	}
	if backend.gotList == nil || backend.gotList.GetLimit() != 7 || backend.gotList.GetPageToken() != "cursor-1" {
		t.Fatalf("ListEnvironments request = %v", backend.gotList)
	}
	var listResult struct {
		Items         []json.RawMessage `json:"items"`
		NextPageToken string            `json:"next_page_token"`
	}
	if err := json.Unmarshal(listOutcome.Result, &listResult); err != nil {
		t.Fatalf("decode ListEnvironments result %s: %v", listOutcome.Result, err)
	}
	if len(listResult.Items) != 1 || listResult.NextPageToken != "next-page" {
		t.Fatalf("ListEnvironments result = %s, want one item and next_page_token", listOutcome.Result)
	}

	pageTokenList := requestFor("list", map[string]any{"limit": 7, "page_token": "cursor-2"})
	pageTokenList.Action.Group = contract.GroupEnvironments
	pageTokenList.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	pageTokenOutcome, err := executor.attempt(t.Context(), pageTokenList)
	if err != nil || pageTokenOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("page_token list outcome=%+v error=%v", pageTokenOutcome, err)
	}
	if backend.gotList == nil || backend.gotList.GetLimit() != 7 || backend.gotList.GetPageToken() != "cursor-2" {
		t.Fatalf("canonical ListEnvironments request = %v", backend.gotList)
	}

	legacyList := requestFor("list", map[string]any{"limit": 7, "after": "legacy-cursor"})
	legacyList.Action.Group = contract.GroupEnvironments
	legacyList.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.CallerIdentity}
	legacyOutcome, err := executor.attempt(t.Context(), legacyList)
	if err != nil || legacyOutcome.State != store.ExecutionFailed || legacyOutcome.Error == nil ||
		legacyOutcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS {
		t.Fatalf("legacy after outcome=%+v error=%v, want invalid arguments", legacyOutcome, err)
	}
	if backend.gotList == nil || backend.gotList.GetPageToken() != "cursor-2" {
		t.Fatalf("legacy after request reached Environment Service with cursor %v", backend.gotList.GetPageToken())
	}
	getOutcome, err := executor.attempt(t.Context(), requestFor("get", map[string]any{
		"target": map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
	}))
	if err != nil || getOutcome.State != store.ExecutionSucceeded {
		t.Fatalf("get outcome=%+v error=%v", getOutcome, err)
	}
	if backend.gotGet == nil || backend.gotGet.GetTarget().GetNamespace() != testCallerNamespace || backend.gotGet.GetTarget().GetName() != "sandbox-one" ||
		backend.gotGet.GetTarget().GetUid() != "sandbox-uid-1" {
		t.Fatalf("GetEnvironment request = %v", backend.gotGet)
	}
}

func TestResumeForwardsRecordedCallerExactTargetAndOpaquePrecondition(t *testing.T) {
	backend := &delegatedBackend{testing: t, resumeResponse: &environmentpb.ResumeEnvironmentResponse{
		Target:  &identitypb.EnvironmentTarget{Namespace: testCallerNamespace, Name: "sandbox-one", Uid: "sandbox-uid-1"},
		Outcome: environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED,
	}}
	executor := newDelegatedExecutorForGroup(t, backend, contract.GroupEnvironments)
	outcome, err := executor.attempt(t.Context(), requestFor("resume", map[string]any{
		"target":       map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"resume_token": "opaque-generation-bound-token",
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.resumeCalls != 1 || backend.gotResume == nil || backend.gotResume.GetResumeToken() != "opaque-generation-bound-token" ||
		backend.gotResume.GetTarget().GetNamespace() != testCallerNamespace || backend.gotResume.GetTarget().GetName() != "sandbox-one" ||
		backend.gotResume.GetTarget().GetUid() != "sandbox-uid-1" {
		t.Fatalf("resume request=%v calls=%d", backend.gotResume, backend.resumeCalls)
	}
	var response struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(outcome.Result, &response); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if response.Outcome != environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED.String() {
		t.Fatalf("resume outcome=%q", response.Outcome)
	}
}

func TestResumeFailureKeepsTheBackendsLifecycleDetailsAndMapsToAnErrorKind(t *testing.T) {
	unknown := &environmentlifecyclepb.WakeAssessment{
		State:  environmentlifecyclepb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN,
		Reason: environmentlifecyclepb.WakeReason_WAKE_REASON_OUTCOME_UNKNOWN,
		Error:  &statuspb.Status{Code: int32(codes.Unavailable), Message: "patch result unknown"},
	}
	denial := &environmentlifecyclepb.ResumeEligibility{
		State:  environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED,
		Reason: environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_POLICY_DISABLED,
	}
	rateLimit := &environmentlifecyclepb.WakeAssessment{
		State:   environmentlifecyclepb.WakeState_WAKE_STATE_RATE_LIMITED,
		Reason:  environmentlifecyclepb.WakeReason_WAKE_REASON_WAKE_BUDGET_EXHAUSTED,
		RetryAt: timestamppb.New(time.Date(2026, time.November, 1, 12, 0, 0, 0, time.UTC)),
	}
	for _, test := range []struct {
		name   string
		code   codes.Code
		detail protoadapt.MessageV1
		state  store.ExecutionState
		kind   action_servicepb.ExecutionErrorKind
		want   *action_servicepb.ResumeFailure
	}{
		{
			name: "an unknown reply is not replayed", code: codes.Unavailable, detail: unknown, state: store.ExecutionUnknown,
			kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTION_OUTCOME_UNKNOWN,
			want: &action_servicepb.ResumeFailure{GrpcCode: code.Code_UNAVAILABLE, WakeAssessment: unknown},
		},
		{
			name: "a policy denial is a backend refusal", code: codes.PermissionDenied, detail: denial, state: store.ExecutionFailed,
			kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED,
			want: &action_servicepb.ResumeFailure{GrpcCode: code.Code_PERMISSION_DENIED, ResumeEligibility: denial},
		},
		{
			name: "a rate limit keeps the wake assessment's retry time", code: codes.ResourceExhausted, detail: rateLimit, state: store.ExecutionFailed,
			kind: action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CAPACITY_EXHAUSTED,
			want: &action_servicepb.ResumeFailure{GrpcCode: code.Code_RESOURCE_EXHAUSTED, WakeAssessment: rateLimit},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			resumeStatus, err := status.New(test.code, "private backend detail").WithDetails(test.detail)
			if err != nil {
				t.Fatal(err)
			}
			backend := &delegatedBackend{testing: t, resumeErr: resumeStatus.Err()}
			executor := newDelegatedExecutorForGroup(t, backend, contract.GroupEnvironments)
			outcome, err := executor.attempt(t.Context(), requestFor("resume", map[string]any{
				"target":       map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
				"resume_token": "opaque-generation-bound-token",
			}))
			if err != nil || outcome.State != test.state || backend.resumeCalls != 1 {
				t.Fatalf("resume outcome=%+v error=%v calls=%d; want state %s after one attempt", outcome, err, backend.resumeCalls, test.state)
			}
			if failure := outcome.Error; failure.GetKind() != test.kind || !proto.Equal(failure.GetResume(), test.want) ||
				strings.Contains(failure.String(), "private backend detail") {
				t.Fatalf("resume error = %v, want kind %v with %v and none of the backend's message", failure, test.kind, test.want)
			}
		})
	}
}

func TestEachExecutorOffersOnlyItsOwnActionGroup(t *testing.T) {
	for _, test := range []struct {
		group string
		want  []string
	}{
		{group: "environments", want: []string{"get", "list", "resume"}},
		{group: "sessions", want: []string{"cancel_input", "change_model", "change_reasoning_effort", "create", "get", "get_dispatch", "get_session", "interrupt_turn", "list_sessions", "observe_input", "read_turns", "submit_input"}},
		{group: contract.GroupHistory, want: []string{contract.ActionGetSessionSummary, contract.ActionReadSessionEvents}},
	} {
		t.Run(test.group, func(t *testing.T) {
			executor, err := NewExecutorWithProfiles(test.group, Peers{}, Peers{
				Environment: environmentpb.NewEnvironmentServiceClient(nil), Dispatcher: dispatcherpb.NewSessionDispatcherClient(nil),
				History: historypb.NewHistoryServiceClient(nil), Identities: policypb.NewPolicyServiceClient(nil),
			}, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			got := slices.Sorted(maps.Keys(executor.Actions()))
			if !slices.Equal(got, test.want) {
				t.Fatalf("offered actions = %v, want %v", got, test.want)
			}
			for _, action := range got {
				for _, mode := range []executionprofile.Mode{executionprofile.CallerIdentity, executionprofile.ActionService} {
					if !executor.SupportsExecutionProfile(action, mode) {
						t.Errorf("action %s does not support %s", action, mode)
					}
				}
			}
		})
	}
}

func TestHistoryReadsForwardTheCallerAndExactHistoryResultsWithoutDispatcher(t *testing.T) {
	eventResponse := &historypb.ReadSessionEventsResponse{
		LastCursor:  ^uint64(0),
		Entries:     []*eventlogpb.EventEntry{{Cursor: ^uint64(0), Event: &eventpb.Event{Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("event")}}}}},
		Settlements: []*historypb.SettledDeltas{{ItemId: "item", CompletionCursor: ^uint64(0), Ranges: []*historypb.CursorRange{{First: 4, Last: 5}}}},
		Removed:     []*historypb.CursorRange{{First: 6, Last: 7}},
	}
	backend := &delegatedBackend{
		testing: t,
		summary: &historypb.SessionSummary{SessionId: testSessionID, CommittedCursor: ^uint64(0), FoldedThrough: 12},
		readEvents: func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
			return eventResponse, nil
		},
	}
	executor := newDelegatedExecutorForGroup(t, backend, contract.GroupHistory)
	// History reads have no dependency on the Session Dispatcher.
	executor.delegated.Dispatcher = nil
	const maxCursor = "18446744073709551615"

	summaryRequest := requestFor(contract.ActionGetSessionSummary, map[string]any{"session_id": testSessionID})
	summaryRequest.Action.Group = contract.GroupHistory
	summary, err := executor.attempt(t.Context(), summaryRequest)
	if err != nil || summary.State != store.ExecutionSucceeded || !proto.Equal(backend.gotSummary,
		&historypb.GetSessionSummaryRequest{SessionId: testSessionID}) {
		t.Fatalf("summary outcome=%+v error=%v request=%v", summary, err, backend.gotSummary)
	}
	var gotSummary historypb.SessionSummary
	if err := protojson.Unmarshal(summary.Result, &gotSummary); err != nil || !proto.Equal(&gotSummary, backend.summary) {
		t.Fatalf("summary result = %s, parsed = %v, err = %v", summary.Result, &gotSummary, err)
	}

	eventsRequest := requestFor(contract.ActionReadSessionEvents, map[string]any{
		"session_id": testSessionID, "after_cursor": maxCursor, "limit": 1000,
	})
	eventsRequest.Action.Group = contract.GroupHistory
	events, err := executor.attempt(t.Context(), eventsRequest)
	wantRequest := &historypb.ReadSessionEventsRequest{SessionId: testSessionID, AfterCursor: ^uint64(0), Limit: 1000}
	if err != nil || events.State != store.ExecutionSucceeded || !proto.Equal(backend.gotReadEvents, wantRequest) {
		t.Fatalf("events outcome=%+v error=%v request=%v, want %v", events, err, backend.gotReadEvents, wantRequest)
	}
	var gotEvents historypb.ReadSessionEventsResponse
	if err := protojson.Unmarshal(events.Result, &gotEvents); err != nil || !proto.Equal(&gotEvents, eventResponse) {
		t.Fatalf("events result = %s, parsed = %v, err = %v", events.Result, &gotEvents, err)
	}
}

func TestHistoryReadErrorsStaySafeAndNeverBecomeUnknownOutcomes(t *testing.T) {
	for _, test := range []struct {
		code codes.Code
		kind action_servicepb.ExecutionErrorKind
	}{
		{codes.NotFound, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND},
		{codes.PermissionDenied, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED},
		{codes.Unauthenticated, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED},
		{codes.InvalidArgument, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS},
		{codes.OutOfRange, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS},
		{codes.Unavailable, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE},
	} {
		t.Run(test.code.String(), func(t *testing.T) {
			backend := &delegatedBackend{testing: t, readEvents: func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
				return nil, status.Error(test.code, "private History backend detail")
			}}
			executor := newDelegatedExecutorForGroup(t, backend, contract.GroupHistory)
			request := requestFor(contract.ActionReadSessionEvents, map[string]any{
				"session_id": testSessionID, "after_cursor": "0", "limit": 1,
			})
			request.Action.Group = contract.GroupHistory
			outcome, err := executor.attempt(t.Context(), request)
			if err != nil || outcome.State != store.ExecutionFailed || outcome.Error == nil || outcome.Error.GetKind() != test.kind ||
				strings.Contains(outcome.Error.GetMessage(), "private History backend detail") {
				t.Fatalf("outcome=%+v error=%v; want safe read failure kind %s", outcome, err, test.kind)
			}
		})
	}
}

func TestHistoryServiceProfileUsesItsIndependentServiceIdentityWithoutDispatcher(t *testing.T) {
	backend := &delegatedBackend{testing: t, direct: true, summary: &historypb.SessionSummary{SessionId: testSessionID, FoldedThrough: 3}}
	executor := newServiceProfileExecutor(t, contract.GroupHistory, backend, nil)
	executor.service.Dispatcher = nil
	request := requestFor(contract.ActionGetSessionSummary, map[string]any{"session_id": testSessionID})
	request.Action.Group = contract.GroupHistory
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded ||
		!proto.Equal(backend.gotSummary, &historypb.GetSessionSummaryRequest{SessionId: testSessionID}) {
		t.Fatalf("service-profile outcome=%+v error=%v History request=%v", outcome, err, backend.gotSummary)
	}
	var got historypb.SessionSummary
	if err := protojson.Unmarshal(outcome.Result, &got); err != nil || !proto.Equal(&got, backend.summary) {
		t.Fatalf("service-profile result=%s parsed=%v error=%v", outcome.Result, &got, err)
	}
}

func TestHistoryReadRejectsCursorOutsideUint64Range(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutorForGroup(t, backend, contract.GroupHistory)
	request := requestFor(contract.ActionReadSessionEvents, map[string]any{
		"session_id": testSessionID, "after_cursor": "18446744073709551616", "limit": 1,
	})
	request.Action.Group = contract.GroupHistory
	outcome, err := executor.attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed ||
		outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS || backend.gotReadEvents != nil {
		t.Fatalf("overflow cursor outcome=%+v error=%v request=%v", outcome, err, backend.gotReadEvents)
	}
}

func TestGetSessionRetainsObservedSessionAndSanitizedHistoryError(t *testing.T) {
	backend := &delegatedBackend{
		testing: t,
		opening: &dispatcherpb.Session{
			SessionId: testSessionID, Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_ACCEPTED},
		},
		summaryErr: status.Error(codes.Unavailable, "private history detail"),
	}
	executor := newDelegatedExecutor(t, backend)
	outcome, err := executor.attempt(t.Context(), requestFor("get", map[string]any{"session_id": testSessionID}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		SessionID string `json:"session_id"`
		Session   struct {
			Kind  string          `json:"kind"`
			Value json.RawMessage `json:"value"`
		} `json:"session"`
		History struct {
			Kind  string `json:"kind"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"history"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	var session struct {
		SessionID string `json:"sessionId"`
		Status    struct {
			Materialization string `json:"materialization"`
		} `json:"status"`
	}
	if err := json.Unmarshal(result.Session.Value, &session); err != nil {
		t.Fatal(err)
	}
	if result.SessionID != testSessionID || result.Session.Kind != "observed" || session.SessionID != testSessionID ||
		session.Status.Materialization != dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_ACCEPTED.String() {
		t.Fatalf("Dispatcher Session was not preserved: %+v session=%+v", result, session)
	}
	if result.History.Kind != "unavailable" || result.History.Error.Code != codes.Unavailable.String() ||
		result.History.Error.Message != "service unavailable" {
		t.Fatalf("History source error = %+v", result.History)
	}
}

func TestReadTurnsReturnsPartialTurnsAndSanitizedHistoryError(t *testing.T) {
	const historyTail = uint64(1003)
	backend := &delegatedBackend{testing: t}
	backend.readEvents = func(request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
		if request.GetAfterCursor() == 1000 {
			return nil, status.Error(codes.Unavailable, "private history detail")
		}
		response := &historypb.ReadSessionEventsResponse{LastCursor: historyTail}
		for cursor := request.GetAfterCursor() + 1; cursor <= historyTail && uint32(len(response.Entries)) < request.GetLimit(); cursor++ {
			var observation *eventpb.Event
			switch cursor {
			case 1:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "first-turn"}}}
			case 2:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
					TurnId: "first-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
				}}}
			case 3:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "partial-turn"}}}
			case historyTail:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
					TurnId: "partial-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
				}}}
			default:
				observation = &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{
					ItemId: fmt.Sprintf("tool-%d", cursor), Kind: eventpb.ItemKind_ITEM_KIND_TOOL_CALL, ToolName: "exec",
				}}}
			}
			response.Entries = append(response.Entries, &eventlogpb.EventEntry{Cursor: cursor, Event: observation})
		}
		return response, nil
	}
	executor := newDelegatedExecutor(t, backend)
	outcome, err := executor.attempt(t.Context(), requestFor("read_turns", map[string]any{
		"session_id": testSessionID, "count": 2,
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		Turns []struct {
			TurnID    string `json:"turn_id"`
			ToolCalls []struct {
				Name string `json:"name"`
			} `json:"tool_calls"`
			Status *string `json:"status"`
		} `json:"turns"`
		ThroughCursor string `json:"through_cursor"`
		NextCursor    string `json:"next_cursor"`
		Error         struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Turns) != 2 || result.Turns[0].TurnID != "first-turn" || result.Turns[0].Status == nil ||
		*result.Turns[0].Status != eventpb.TurnStatus_TURN_STATUS_COMPLETED.String() {
		t.Fatalf("completed turn facts = %+v", result.Turns)
	}
	if result.Turns[1].TurnID != "partial-turn" || result.Turns[1].Status != nil || len(result.Turns[1].ToolCalls) != 997 {
		t.Fatalf("partial turn facts were lost or finalized: id=%q status=%v tool_calls=%d", result.Turns[1].TurnID, result.Turns[1].Status, len(result.Turns[1].ToolCalls))
	}
	if result.ThroughCursor != "1000" || result.NextCursor == "" || result.Error.Code != codes.Unavailable.String() ||
		result.Error.Message != "service unavailable" {
		t.Fatalf("partial History page = %+v", result)
	}
}

func requestFor(action string, args any) store.ExecutionRequest {
	encoded, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return store.ExecutionRequest{
		RequestID: testRequestID, ExecutionID: testExecutionID,
		Action: store.ActionIdentity{Group: "sessions", Name: action}, Arguments: encoded,
		Caller: store.IdentityCaller{Identity: store.Identity{Name: "test-identity", UID: "test-identity-uid"}},
	}
}

func TestOpenForwardsRecordedCallerAndReturnsTypedSession(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutor(t, backend)
	request := requestFor("create", map[string]any{
		"target":                  map[string]string{"namespace": testCallerNamespace, "name": testCallerName, "uid": "sandbox-uid-1"},
		"session_id":              testSessionID,
		"spec":                    map[string]any{"harness": "HARNESS_CLAUDE", "model": "claude-sonnet", "cwd": "/workspace/{session_id}"},
		"additional_instructions": "Investigate the child task.",
	})
	outcome, err := executor.attempt(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome state = %s, want succeeded (%s)", outcome.State, outcome.Error)
	}
	if backend.gotOpen == nil || backend.gotOpen.GetSessionId() != testSessionID || backend.gotOpen.GetIdentity().GetName() != "test-identity" || backend.gotOpen.GetIdentity().GetUid() != "test-identity-uid" || backend.gotOpen.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment().GetUid() != "sandbox-uid-1" ||
		backend.gotOpen.GetSpec().GetInstructions() != "Investigate the child task." || backend.gotOpen.GetSpec().GetCwd() != "/workspace/"+testSessionID {
		t.Fatalf("CreateSession request = %v", backend.gotOpen)
	}
	var result struct {
		Session struct {
			SessionID string `json:"session_id"`
			Placement struct {
				EnvironmentHosted struct {
					Environment struct {
						UID string `json:"uid"`
					} `json:"environment"`
				} `json:"environment_hosted"`
			} `json:"placement"`
			Status struct {
				Materialization string `json:"materialization"`
			} `json:"status"`
		} `json:"session"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Session.SessionID != testSessionID || result.Session.Placement.EnvironmentHosted.Environment.UID != "sandbox-uid-1" || result.Session.Status.Materialization != "SESSION_MATERIALIZATION_WAITING" {
		t.Fatalf("opening result = %+v", result.Session)
	}
}

func TestOpenUnknownOutcomeIsNotRetried(t *testing.T) {
	backend := &delegatedBackend{testing: t, openErr: status.Error(codes.Unavailable, "private backend detail")}
	executor := newDelegatedExecutor(t, backend)
	_, err := executor.attempt(t.Context(), requestFor("create", map[string]any{
		"target":     map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"session_id": testSessionID,
		"spec":       map[string]any{"harness": "HARNESS_CLAUDE", "model": "model", "cwd": "/workspace"},
	}))
	if !errors.Is(err, worker.ErrOutcomeUnknown) || backend.openCalls != 1 {
		t.Fatalf("open error=%v, calls=%d; want one unknown-outcome attempt", err, backend.openCalls)
	}
}

func TestSubmitInputForwardsTheCallerAndDurableCommandIdentity(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutor(t, backend)
	outcome, err := executor.attempt(t.Context(), requestFor("submit_input", map[string]any{
		"target":     map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"session_id": testSessionID, "command_id": testCommandID, "text": "Do the requested work.",
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.gotSubmit == nil || backend.gotSubmit.GetSessionId() != testSessionID || backend.gotSubmit.GetCommandId() != testCommandID ||
		backend.gotSubmit.GetExpectedSandboxUid() != "sandbox-uid-1" || backend.gotSubmit.GetText() != "Do the requested work." {
		t.Fatalf("SubmitInput request = %v", backend.gotSubmit)
	}
	var result struct {
		Dispatch struct {
			CommandID string `json:"command_id"`
			State     string `json:"state"`
		} `json:"dispatch"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Dispatch.CommandID != testCommandID || result.Dispatch.State != "DELIVERY_STATE_QUEUED_IN_DISPATCHER" {
		t.Fatalf("dispatch result = %+v", result.Dispatch)
	}
}

func TestCancelRequiresTheDurableReceiptToMatchTheSuppliedSession(t *testing.T) {
	for _, test := range []struct {
		name          string
		sessionID     string
		wantCancels   int
		wantSucceeded bool
	}{
		{name: "matching receipt", sessionID: testSessionID, wantCancels: 1, wantSucceeded: true},
		{name: "different session", sessionID: "55555555-5555-4555-8555-555555555555", wantCancels: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &delegatedBackend{testing: t, lookup: &dispatcherpb.Dispatch{
				CommandId: testCommandID, SessionId: testSessionID, Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
				State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
			}}
			executor := newDelegatedExecutor(t, backend)
			outcome, err := executor.attempt(t.Context(), requestFor("cancel_input", map[string]string{
				"session_id": test.sessionID, "command_id": testCommandID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if backend.cancels != test.wantCancels || (outcome.State == store.ExecutionSucceeded) != test.wantSucceeded {
				t.Fatalf("outcome=%+v cancel calls=%d, want success %v and %d cancel calls", outcome, backend.cancels, test.wantSucceeded, test.wantCancels)
			}
		})
	}
}

func TestObservePreservesTypedPartialSourceError(t *testing.T) {
	backend := &delegatedBackend{testing: t, lookupErr: status.Error(codes.Unavailable, "private backend detail")}
	executor := newDelegatedExecutor(t, backend)
	outcome, err := executor.attempt(t.Context(), requestFor("observe_input", map[string]any{
		"session_id": testSessionID, "command_id": testCommandID, "wait_seconds": 0,
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		Dispatch struct {
			Kind  string `json:"kind"`
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"dispatch"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Dispatch.Kind != "partial" || result.Dispatch.Error.Code != codes.Unavailable.String() || result.Dispatch.Error.Message != "service unavailable" {
		t.Fatalf("dispatch partial = %+v", result.Dispatch)
	}
}

func TestObserveKeepsHistoryFailureInObservationSource(t *testing.T) {
	backend := &delegatedBackend{testing: t, lookup: &dispatcherpb.Dispatch{
		CommandId: testCommandID, SessionId: testSessionID, Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
		State:     dispatcherpb.DeliveryState_DELIVERY_STATE_RUNNER_ADMITTED,
		Admission: &eventlogpb.EventEntry{Cursor: 2},
	}}
	executor := newDelegatedExecutor(t, backend)
	executor.delegated.History = unavailableHistoryClient{}
	outcome, err := executor.attempt(t.Context(), requestFor("observe_input", map[string]any{
		"session_id": testSessionID, "command_id": testCommandID, "wait_seconds": 0,
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		Dispatch struct {
			Kind  string `json:"kind"`
			Error any    `json:"error"`
		} `json:"dispatch"`
		Observation struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		} `json:"observation"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Dispatch.Kind != "observed" || result.Dispatch.Error != nil {
		t.Fatalf("Dispatcher fact = %+v, want observed with no error", result.Dispatch)
	}
	if result.Observation.Error.Code != codes.Unavailable.String() || result.Observation.Error.Message != "service unavailable" {
		t.Fatalf("History error = %+v", result.Observation.Error)
	}
}

func TestRetainedServiceAccountActionDoesNotReattributeOrReachBackend(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutor(t, backend)
	uid := testCallerUID
	request := requestFor("submit_input", map[string]any{
		"target": map[string]string{"namespace": testCallerNamespace, "name": testCallerName, "uid": "sandbox-uid-1"},
	})
	request.Caller = store.ServiceAccountCaller{
		Account: store.ServiceAccount{Namespace: testCallerNamespace, Name: testCallerName}, UID: &uid,
	}
	outcome, err := executor.attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed ||
		outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE ||
		backend.submitCalls != 0 || backend.gotSubmit != nil {
		t.Fatalf("retained ServiceAccount outcome=%+v error=%v backend calls=%d; want failure without re-attribution", outcome, err, backend.submitCalls)
	}
}

// An Identity's request is forwarded as that Identity incarnation: the backend, not a caller
// namespace, scopes it to what is recorded with the Identity.
func TestAnIdentityCallersRequestIsDelegatedAsItsIdentity(t *testing.T) {
	identity := &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"}
	backend := &delegatedBackend{testing: t, identity: identity}
	executor := newDelegatedExecutor(t, backend)
	request := requestFor("submit_input", map[string]any{
		"target":     map[string]string{"namespace": "test-any-namespace", "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"session_id": testSessionID, "command_id": testCommandID, "text": "Do the requested work.",
	})
	request.Caller = store.IdentityCaller{Identity: store.Identity{Name: identity.GetName(), UID: identity.GetUid()}}
	outcome, err := executor.attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.gotSubmit.GetSessionId() != testSessionID || backend.gotSubmit.GetCommandId() != testCommandID {
		t.Fatalf("SubmitInput request = %v", backend.gotSubmit)
	}

	request.Caller = store.UnknownCaller{}
	outcome, err = executor.attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed || backend.submitCalls != 1 {
		t.Fatalf("a caller of unknown kind: outcome=%+v error=%v submits=%d; want failure before any call", outcome, err, backend.submitCalls)
	}
}

type serviceProfileBackend struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	dispatcherpb.UnimplementedSessionDispatcherServer
	target    *identitypb.EnvironmentTarget
	confirmed *identitypb.EnvironmentTarget
	command   *dispatcherpb.ChangeModelRequest
}

func (b *serviceProfileBackend) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error) {
	b.target = request.GetTarget()
	return &environmentpb.EnvironmentDescriptor{Target: b.confirmed}, nil
}

func (b *serviceProfileBackend) ChangeModel(_ context.Context, request *dispatcherpb.ChangeModelRequest) (*dispatcherpb.ChangeModelResponse, error) {
	b.command = request
	return &dispatcherpb.ChangeModelResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.CommandId}}, nil
}

func TestServiceProfileConfirmsTargetBeforeDispatch(t *testing.T) {
	target := &identitypb.EnvironmentTarget{Namespace: testCallerNamespace, Name: testCallerName, Uid: "original-uid"}
	for _, confirmedUID := range []string{"original-uid", "replacement-uid"} {
		t.Run(confirmedUID, func(t *testing.T) {
			backend := &serviceProfileBackend{confirmed: proto.CloneOf(target)}
			backend.confirmed.Uid = confirmedUID
			server := grpc.NewServer()
			environmentpb.RegisterEnvironmentServiceServer(server, backend)
			dispatcherpb.RegisterSessionDispatcherServer(server, backend)
			conn := grpcserver.ConnectInMemory(t, server)
			executor, err := NewExecutorWithProfiles(contract.GroupSessions, Peers{}, Peers{
				Environment: environmentpb.NewEnvironmentServiceClient(conn), Dispatcher: dispatcherpb.NewSessionDispatcherClient(conn),
			}, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			request := requestFor(contract.ActionChangeModel, map[string]any{
				"target":     contract.TargetRef{Namespace: target.Namespace, Name: target.Name, UID: target.Uid},
				"session_id": testSessionID, "command_id": testCommandID, "model": "test-model",
			})
			request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
			outcome, err := executor.attempt(t.Context(), request)
			if err != nil || !proto.Equal(backend.target, target) {
				t.Fatalf("environment read = %v, outcome = %v, err = %v", backend.target, outcome, err)
			}
			if confirmedUID != target.Uid {
				if backend.command != nil || outcome.State != store.ExecutionFailed {
					t.Fatalf("replaced target: command %v, outcome %v", backend.command, outcome)
				}
				return
			}
			want := &dispatcherpb.ChangeModelRequest{ExpectedSandboxUid: target.Uid, SessionId: testSessionID, CommandId: testCommandID, Model: "test-model"}
			if outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.command, want) {
				t.Fatalf("command = %v, outcome = %v", backend.command, outcome)
			}
		})
	}
}

type liveIdentityReader struct {
	response *policypb.Identity
	lookup   string
}

func (p *liveIdentityReader) GetIdentity(_ context.Context, request *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	p.lookup = request.GetName()
	return &policypb.GetIdentityResponse{Identity: p.response}, nil
}

func newServiceProfileExecutor(t *testing.T, group string, backend *delegatedBackend, identities identityReader) *Executor {
	t.Helper()
	backend.direct = true
	server := grpc.NewServer()
	environmentpb.RegisterEnvironmentServiceServer(server, backend)
	dispatcherpb.RegisterSessionDispatcherServer(server, backend)
	historypb.RegisterHistoryServiceServer(server, backend)
	conn := grpcserver.ConnectInMemory(t, server)
	executor, err := NewExecutorWithProfiles(group, Peers{}, Peers{
		Environment: environmentpb.NewEnvironmentServiceClient(conn), Dispatcher: dispatcherpb.NewSessionDispatcherClient(conn),
		History: historypb.NewHistoryServiceClient(conn), Identities: identities,
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}

func TestServiceProfileCreateUsesTheLiveTargetIdentity(t *testing.T) {
	const executionName, executionUID = "target-identity", "target-identity-uid"
	target := contract.TargetRef{Namespace: testCallerNamespace, Name: testCallerName, UID: "sandbox-uid-1"}
	for _, test := range []struct {
		name     string
		identity *policypb.Identity
		dispatch bool
	}{
		{"live target Identity", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: testCallerNamespace, Name: executionName, Uid: executionUID}}, true},
		{"deleting Identity", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: testCallerNamespace, Name: executionName, Uid: executionUID}, DeletionTimestamp: timestamppb.Now()}, false},
		{"different namespace", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: "other", Name: executionName, Uid: executionUID}}, false},
		{"absent Identity", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &delegatedBackend{testing: t, identity: &identitypb.Identity{Name: executionName}}
			identities := &liveIdentityReader{response: test.identity}
			executor := newServiceProfileExecutor(t, contract.GroupSessions, backend, identities)
			request := requestFor(contract.ActionCreateSession, map[string]any{
				"target": target, "session_id": testSessionID, "spec": map[string]any{"harness": "HARNESS_CLAUDE", "model": "claude-sonnet", "cwd": "/workspace"},
			})
			request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
			outcome, err := executor.attempt(t.Context(), request)
			if err != nil || (outcome.State == store.ExecutionSucceeded) != test.dispatch || identities.lookup != executionName {
				t.Fatalf("outcome=%+v error=%v Identity lookup=%q", outcome, err, identities.lookup)
			}
			if !test.dispatch {
				if backend.openCalls != 0 {
					t.Fatalf("created a Session without a live target Identity: %v", backend.gotOpen)
				}
				return
			}
			if backend.openCalls != 1 || !proto.Equal(backend.gotOpen.GetIdentity(), &identitypb.Identity{Name: executionName, Uid: executionUID}) ||
				backend.gotOpen.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment().GetUid() != target.UID {
				t.Fatalf("CreateSession request = %v", backend.gotOpen)
			}
		})
	}
}

func TestServiceProfileResumesTheExactEnvironmentWithTheAdmittedToken(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newServiceProfileExecutor(t, contract.GroupEnvironments, backend, nil)
	request := requestFor(contract.ActionResumeEnvironment, map[string]any{
		"target": contract.TargetRef{Namespace: testCallerNamespace, Name: testCallerName, UID: "sandbox-uid-1"}, "resume_token": "persisted-token",
	})
	request.Action.Group = contract.GroupEnvironments
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.attempt(t.Context(), request)
	want := &environmentpb.ResumeEnvironmentRequest{
		Target: &identitypb.EnvironmentTarget{Namespace: testCallerNamespace, Name: testCallerName, Uid: "sandbox-uid-1"}, ResumeToken: "persisted-token",
	}
	if err != nil || outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.gotResume, want) {
		t.Fatalf("outcome=%+v error=%v ResumeEnvironment request=%v", outcome, err, backend.gotResume)
	}
}

func TestServiceProfileReadsBothSessionSourcesWithoutDelegation(t *testing.T) {
	backend := &delegatedBackend{
		testing: t, opening: &dispatcherpb.Session{SessionId: testSessionID}, summary: &historypb.SessionSummary{SessionId: testSessionID},
	}
	executor := newServiceProfileExecutor(t, contract.GroupSessions, backend, nil)
	request := requestFor(contract.ActionGetSession, map[string]any{"session_id": testSessionID})
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		Session struct{ Kind string }
		History struct{ Kind string }
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil || result.Session.Kind != "observed" || result.History.Kind != "observed" {
		t.Fatalf("session sources = %s, %v", outcome.Result, err)
	}
}

func TestServiceProfileCannotCancelAnotherSessionsInput(t *testing.T) {
	backend := &delegatedBackend{testing: t, lookup: &dispatcherpb.Dispatch{
		CommandId: testCommandID, SessionId: "55555555-5555-4555-8555-555555555555",
		Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT, State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}
	executor := newServiceProfileExecutor(t, contract.GroupSessions, backend, nil)
	request := requestFor(contract.ActionCancelInput, map[string]any{"session_id": testSessionID, "command_id": testCommandID})
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed || outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INPUT_NOT_FOUND || backend.cancels != 0 {
		t.Fatalf("outcome=%+v error=%v cancel calls=%d", outcome, err, backend.cancels)
	}
}
