package serviceexec_test

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/environments"
	envcontract "github.com/agentydragon/ducktape/agentplane/action_service/environments/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	historycontract "github.com/agentydragon/ducktape/agentplane/action_service/history/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	sessiondispatcher "github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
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
	follow         func(*historypb.FollowSessionRequest, historypb.HistoryService_FollowSessionServer) error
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

func (b *delegatedBackend) FollowSession(request *historypb.FollowSessionRequest, stream historypb.HistoryService_FollowSessionServer) error {
	if b.follow == nil {
		return status.Error(codes.Unavailable, "private history detail")
	}
	return b.follow(request, stream)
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

var (
	testRequestID   = uuid.MustParse("33333333-3333-4333-8333-333333333333")
	testExecutionID = uuid.MustParse("44444444-4444-4444-8444-444444444444")
)

func newDelegatedExecutor(t *testing.T, backend *delegatedBackend) *serviceexec.Executor {
	return newDelegatedExecutorForGroup(t, backend, "sessions")
}

func newDelegatedExecutorForGroup(t *testing.T, backend *delegatedBackend, group string) *serviceexec.Executor {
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
	executor, err := newExecutor(group, serviceexec.Peers{
		Environment: environmentpb.NewEnvironmentServiceClient(connection),
		Dispatcher:  dispatcherpb.NewSessionDispatcherClient(connection),
		History:     historypb.NewHistoryServiceClient(connection),
	}, serviceexec.Peers{}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return executor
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

func newServiceProfileExecutor(t *testing.T, group string, backend *delegatedBackend, identities serviceexec.IdentityReader) *serviceexec.Executor {
	t.Helper()
	backend.direct = true
	server := grpc.NewServer()
	environmentpb.RegisterEnvironmentServiceServer(server, backend)
	dispatcherpb.RegisterSessionDispatcherServer(server, backend)
	historypb.RegisterHistoryServiceServer(server, backend)
	conn := grpcserver.ConnectInMemory(t, server)
	executor, err := newExecutor(group, serviceexec.Peers{}, serviceexec.Peers{
		Environment: environmentpb.NewEnvironmentServiceClient(conn), Dispatcher: dispatcherpb.NewSessionDispatcherClient(conn),
		History: historypb.NewHistoryServiceClient(conn), Identities: identities,
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}

func newExecutor(group string, delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	switch group {
	case contract.GroupSessions:
		return sessiondispatcher.NewExecutor(delegated, service, budget)
	case envcontract.GroupEnvironments:
		return environments.NewExecutor(delegated, service, budget)
	case historycontract.GroupHistory:
		delegated.Dispatcher = nil
		service.Dispatcher = nil
		return history.NewExecutor(delegated, service, budget)
	default:
		panic(group)
	}
}

func TestEachExecutorOffersOnlyItsOwnActionGroup(t *testing.T) {
	for _, test := range []struct {
		group string
		want  []string
	}{
		{group: "environments", want: []string{"get", "list", "resume"}},
		{group: "sessions", want: []string{"cancel_input", "change_model", "change_reasoning_effort", "create", "get_dispatch", "get_session", "interrupt_turn", "list_sessions", "submit_input"}},
		{group: historycontract.GroupHistory, want: []string{historycontract.ActionGetSessionSummary, historycontract.ActionReadSessionEvents, historycontract.ActionReadTurns, historycontract.ActionWaitForTurn}},
	} {
		t.Run(test.group, func(t *testing.T) {
			executor, err := newExecutor(test.group, serviceexec.Peers{}, serviceexec.Peers{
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
