package orchestrationv1

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/types"
)

const profileTestToken = "delegated-profile-test-token"

func TestCallerIdentityOrchestrationUsesOnlyDelegatedPeers(t *testing.T) {
	f := newFixture(t)
	owned := f.launch(t, "profile-owned")
	foreign := f.launch(t, "profile-foreign")
	callerIdentity := f.sandboxIdentity(t, owned)
	caller := store.IdentityCaller{Identity: store.Identity{Name: callerIdentity.GetName(), UID: callerIdentity.GetUid()}}
	sessionID := uuid.NewString()
	peer := &orchestrationProfilePeer{
		identities: map[string]*identitypb.Identity{owned.Name: callerIdentity, foreign.Name: f.sandboxIdentity(t, foreign)},
		session: &dispatcherpb.Session{
			SessionId: sessionID,
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
				EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: owned.Name, Uid: string(owned.UID)}, Harness: sessionpb.Harness_HARNESS_CODEX},
			}},
			Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_ACCEPTED},
		},
		summary: summaryOf(f, sessionID, owned, nil),
	}
	server := grpc.NewServer(grpc.UnaryInterceptor(peer.capture))
	environmentpb.RegisterEnvironmentServiceServer(server, peer)
	dispatcherpb.RegisterSessionDispatcherServer(server, peer)
	historypb.RegisterHistoryServiceServer(server, peer)
	address := grpcserver.Serve(t, server)
	tokenPath := filepath.Join(t.TempDir(), "delegated-token")
	if err := os.WriteFile(tokenPath, []byte(profileTestToken), 0o600); err != nil {
		t.Fatal(err)
	}
	connection, err := workloadgrpc.DialDelegated(address, tokenPath, 10*time.Second, nil, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	routes := &profileRouteCalls{}
	f.executor.environment = profileCountEnvironmentClient{EnvironmentServiceClient: f.executor.environment, routes: routes}
	f.executor.dispatcher = profileCountDispatcherClient{SessionDispatcherClient: f.executor.dispatcher, routes: routes}
	f.executor.history = profileCountHistoryClient{HistoryServiceClient: f.executor.history, routes: routes}
	f.executor.callerEnvironment = environmentpb.NewEnvironmentServiceClient(connection)
	f.executor.callerDispatcher = dispatcherpb.NewSessionDispatcherClient(connection)
	f.executor.callerHistory = historypb.NewHistoryServiceClient(connection)

	provenance := map[string]struct{}{}
	for _, action := range []struct {
		name string
		args any
	}{
		{contract.ActionListSessions, map[string]any{"sandbox": map[string]string{"name": owned.Name, "uid": string(owned.UID)}}},
		{contract.ActionGetSession, map[string]any{"sandbox": map[string]string{"name": owned.Name, "uid": string(owned.UID)}, "session_id": sessionID}},
		{contract.ActionSubmitInput, map[string]any{
			"sandbox": map[string]string{"name": owned.Name, "uid": string(owned.UID)}, "session_id": sessionID,
			"command_id": uuid.NewString(), "text": "through caller profile",
		}},
	} {
		outcome, runErr, requestID, executionID := runCallerProfile(t, f, caller, action.name, action.args)
		if runErr != nil || outcome.State != store.ExecutionSucceeded {
			t.Fatalf("%s outcome=%+v error=%v", action.name, outcome, runErr)
		}
		provenance[requestID.String()+":"+executionID.String()] = struct{}{}
	}

	// A caller-profile EnvironmentService denial cannot fall through to the broker, which could access this live Sandbox.
	peer.rejectEnvironmentName = foreign.Name
	foreignOutcome, foreignErr, foreignRequest, foreignExecution := runCallerProfile(t, f, caller, contract.ActionSubmitInput, map[string]any{
		"sandbox": map[string]string{"name": foreign.Name, "uid": string(foreign.UID)}, "session_id": uuid.NewString(),
		"command_id": uuid.NewString(), "text": "must remain refused",
	})
	if foreignErr != nil || foreignOutcome.State != store.ExecutionFailed || foreignOutcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ENVIRONMENT_REFUSED {
		t.Fatalf("foreign Sandbox outcome=%+v error=%v, want environment_refused", foreignOutcome, foreignErr)
	}
	provenance[foreignRequest.String()+":"+foreignExecution.String()] = struct{}{}
	if peer.count("/SubmitInput") != 1 {
		t.Errorf("delegated SubmitInput calls = %d after foreign-target refusal, want only the successful request", peer.count("/SubmitInput"))
	}

	// A caller-profile create cannot create a Session on a Sandbox acting as another Identity.
	peer.rejectEnvironmentName = ""
	createOutcome, createErr, createRequest, createExecution := runCallerProfile(t, f, caller, contract.ActionCreateSession, map[string]any{
		"sandbox": map[string]string{"name": foreign.Name, "uid": string(foreign.UID)}, "session_id": uuid.NewString(),
		"setup_script": "true", "spec": map[string]any{"harness": "HARNESS_CODEX", "model": "test-model", "cwd": "/test/{session_id}"},
	})
	if createErr != nil || createOutcome.State != store.ExecutionFailed || createOutcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED {
		t.Fatalf("create_session on foreign Identity outcome=%+v error=%v, want rejected", createOutcome, createErr)
	}
	provenance[createRequest.String()+":"+createExecution.String()] = struct{}{}
	if peer.count("/CreateSession") != 0 {
		t.Errorf("delegated CreateSession calls = %d after Identity mismatch, want zero", peer.count("/CreateSession"))
	}

	// Launch writes Identities and grants as the service, so a caller profile must reject before provisioning.
	setsBefore := len(f.identities.DatabasePolicySets(t))
	bindingsBefore := len(f.identities.DatabasePolicyBindings(t))
	launchName := "caller-profile-launch"
	launchOutcome, launchErr, _, _ := runCallerProfile(t, f, caller, contract.ActionLaunchSandbox, map[string]any{
		"name": launchName, "template": "test-template", "policy_sets": []string{},
	})
	if launchErr != nil || launchOutcome.State != store.ExecutionFailed || launchOutcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED {
		t.Fatalf("caller-profile launch outcome=%+v error=%v, want rejected", launchOutcome, launchErr)
	}
	if _, found := f.records.Get(t, types.NamespacedName{Namespace: f.namespace, Name: launchName}); found {
		t.Errorf("caller-profile launch provisioned Sandbox %q", launchName)
	}
	if _, found := f.lookupIdentity(t, launchName); found {
		t.Errorf("caller-profile launch provisioned Identity %q", launchName)
	}
	if len(f.identities.DatabasePolicySets(t)) != setsBefore || len(f.identities.DatabasePolicyBindings(t)) != bindingsBefore {
		t.Error("caller-profile launch provisioned PolicySets or PolicyBindings")
	}

	if direct := routes.snapshot(); len(direct) != 0 {
		t.Errorf("caller-profile Actions used broker peers: %v", direct)
	}
	for _, call := range peer.snapshot() {
		if !proto.Equal(call.envelope.GetIdentity(), callerIdentity) {
			t.Errorf("%s delegated Identity = %v, want %v", call.method, call.envelope.GetIdentity(), callerIdentity)
		}
		if call.authorization != auth.DelegatedScheme+" "+profileTestToken {
			t.Errorf("%s authorization = %q", call.method, call.authorization)
		}
		if _, found := provenance[call.envelope.GetAction().GetRequestId()+":"+call.envelope.GetAction().GetExecutionId()]; !found {
			t.Errorf("%s provenance = %v, which belongs to no caller-profile Action", call.method, call.envelope.GetAction())
		}
	}
	for _, method := range []string{"/FindSessions", "/BatchGetSessionSummaries", "/GetEnvironment", "/GetSession", "/GetSessionSummary", "/ListDispatches", "/SubmitInput"} {
		if peer.count(method) == 0 {
			t.Errorf("delegated peer did not receive %s", method)
		}
	}
}

func runCallerProfile(
	t *testing.T, f fixture, caller store.IdentityCaller, action string, arguments any,
) (store.ExecutionOutcome, error, uuid.UUID, uuid.UUID) {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	requestID, executionID := uuid.New(), uuid.New()
	outcome, runErr := f.executor.attempt(t.Context(), store.ExecutionRequest{
		RequestID: requestID, ExecutionID: executionID,
		Action:           store.ActionIdentity{Group: f.executor.group, Name: action},
		ExecutionProfile: &executionprofile.Profile{ID: "caller", Mode: executionprofile.CallerIdentity},
		Arguments:        encoded, Caller: caller,
	})
	return outcome, runErr, requestID, executionID
}

type orchestrationProfilePeer struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	dispatcherpb.UnimplementedSessionDispatcherServer
	historypb.UnimplementedHistoryServiceServer

	mu                    sync.Mutex
	calls                 []orchestrationProfileCall
	identities            map[string]*identitypb.Identity
	rejectEnvironmentName string
	session               *dispatcherpb.Session
	summary               *historypb.SessionSummary
}

type orchestrationProfileCall struct {
	method        string
	authorization string
	envelope      *delegationpb.Delegation
}

func (p *orchestrationProfilePeer) capture(ctx context.Context, request any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	call := orchestrationProfileCall{method: info.FullMethod}
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if values := md.Get("authorization"); len(values) == 1 {
			call.authorization = values[0]
		}
		if values := md.Get(auth.DelegationMetadataKey); len(values) == 1 {
			call.envelope = new(delegationpb.Delegation)
			if err := proto.Unmarshal([]byte(values[0]), call.envelope); err != nil {
				call.envelope = nil
			}
		}
	}
	p.mu.Lock()
	p.calls = append(p.calls, call)
	p.mu.Unlock()
	return next(ctx, request)
}

func (p *orchestrationProfilePeer) snapshot() []orchestrationProfileCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]orchestrationProfileCall(nil), p.calls...)
}

func (p *orchestrationProfilePeer) count(suffix string) int {
	count := 0
	for _, call := range p.snapshot() {
		if strings.HasSuffix(call.method, suffix) {
			count++
		}
	}
	return count
}

func (p *orchestrationProfilePeer) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error) {
	p.mu.Lock()
	rejected := request.GetTarget().GetName() == p.rejectEnvironmentName
	identity := p.identities[request.GetTarget().GetName()]
	p.mu.Unlock()
	if rejected {
		return nil, status.Error(codes.PermissionDenied, "caller cannot read this Sandbox")
	}
	return &environmentpb.EnvironmentDescriptor{Target: proto.CloneOf(request.GetTarget()), IdentityName: proto.String(identity.GetName()), IdentityUid: proto.String(identity.GetUid())}, nil
}

func (p *orchestrationProfilePeer) ListEnvironments(context.Context, *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	return &environmentpb.ListEnvironmentsResponse{}, nil
}

func (p *orchestrationProfilePeer) SubmitInput(_ context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	return &dispatcherpb.SubmitInputResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: request.GetSessionId(), SandboxUid: request.GetExpectedSandboxUid(),
		State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}, nil
}

func (p *orchestrationProfilePeer) CreateSession(_ context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	return &dispatcherpb.CreateSessionResponse{Session: &dispatcherpb.Session{SessionId: request.GetSessionId()}}, nil
}

func (p *orchestrationProfilePeer) GetSession(context.Context, *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	return &dispatcherpb.GetSessionResponse{Session: proto.CloneOf(p.session)}, nil
}

func (p *orchestrationProfilePeer) ListDispatches(context.Context, *dispatcherpb.ListDispatchesRequest) (*dispatcherpb.ListDispatchesResponse, error) {
	return &dispatcherpb.ListDispatchesResponse{}, nil
}

func (p *orchestrationProfilePeer) GetSessionSummary(context.Context, *historypb.GetSessionSummaryRequest) (*historypb.SessionSummary, error) {
	return proto.CloneOf(p.summary), nil
}

func (p *orchestrationProfilePeer) FindSessions(_ context.Context, request *historypb.FindSessionsRequest) (*historypb.FindSessionsResponse, error) {
	if p.summary.GetSandbox().GetUid() != request.GetSandboxUid() {
		return &historypb.FindSessionsResponse{}, nil
	}
	return &historypb.FindSessionsResponse{Sessions: []*historypb.SessionSandbox{{SessionId: p.summary.GetSessionId(), Sandbox: p.summary.GetSandbox()}}}, nil
}

func (p *orchestrationProfilePeer) BatchGetSessionSummaries(_ context.Context, request *historypb.BatchGetSessionSummariesRequest) (*historypb.BatchGetSessionSummariesResponse, error) {
	for _, sessionID := range request.GetSessionIds() {
		if sessionID == p.summary.GetSessionId() {
			return &historypb.BatchGetSessionSummariesResponse{Summaries: []*historypb.SessionSummary{proto.CloneOf(p.summary)}}, nil
		}
	}
	return &historypb.BatchGetSessionSummariesResponse{}, nil
}

type profileRouteCalls struct {
	mu    sync.Mutex
	calls []string
}

func (r *profileRouteCalls) record(method string) {
	r.mu.Lock()
	r.calls = append(r.calls, method)
	r.mu.Unlock()
}

func (r *profileRouteCalls) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

type profileCountEnvironmentClient struct {
	environmentpb.EnvironmentServiceClient
	routes *profileRouteCalls
}

func (c profileCountEnvironmentClient) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest, options ...grpc.CallOption) (*environmentpb.EnvironmentDescriptor, error) {
	c.routes.record("EnvironmentService.GetEnvironment")
	return c.EnvironmentServiceClient.GetEnvironment(ctx, request, options...)
}

func (c profileCountEnvironmentClient) ListEnvironments(ctx context.Context, request *environmentpb.ListEnvironmentsRequest, options ...grpc.CallOption) (*environmentpb.ListEnvironmentsResponse, error) {
	c.routes.record("EnvironmentService.ListEnvironments")
	return c.EnvironmentServiceClient.ListEnvironments(ctx, request, options...)
}

type profileCountDispatcherClient struct {
	dispatcherpb.SessionDispatcherClient
	routes *profileRouteCalls
}

func (c profileCountDispatcherClient) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest, options ...grpc.CallOption) (*dispatcherpb.CreateSessionResponse, error) {
	c.routes.record("SessionDispatcher.CreateSession")
	return c.SessionDispatcherClient.CreateSession(ctx, request, options...)
}

func (c profileCountDispatcherClient) SubmitInput(ctx context.Context, request *dispatcherpb.SubmitInputRequest, options ...grpc.CallOption) (*dispatcherpb.SubmitInputResponse, error) {
	c.routes.record("SessionDispatcher.SubmitInput")
	return c.SessionDispatcherClient.SubmitInput(ctx, request, options...)
}

func (c profileCountDispatcherClient) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest, options ...grpc.CallOption) (*dispatcherpb.GetSessionResponse, error) {
	c.routes.record("SessionDispatcher.GetSession")
	return c.SessionDispatcherClient.GetSession(ctx, request, options...)
}

func (c profileCountDispatcherClient) ListDispatches(ctx context.Context, request *dispatcherpb.ListDispatchesRequest, options ...grpc.CallOption) (*dispatcherpb.ListDispatchesResponse, error) {
	c.routes.record("SessionDispatcher.ListDispatches")
	return c.SessionDispatcherClient.ListDispatches(ctx, request, options...)
}

type profileCountHistoryClient struct {
	historypb.HistoryServiceClient
	routes *profileRouteCalls
}

func (c profileCountHistoryClient) GetSessionSummary(ctx context.Context, request *historypb.GetSessionSummaryRequest, options ...grpc.CallOption) (*historypb.SessionSummary, error) {
	c.routes.record("HistoryService.GetSessionSummary")
	return c.HistoryServiceClient.GetSessionSummary(ctx, request, options...)
}

func (c profileCountHistoryClient) FindSessions(ctx context.Context, request *historypb.FindSessionsRequest, options ...grpc.CallOption) (*historypb.FindSessionsResponse, error) {
	c.routes.record("HistoryService.FindSessions")
	return c.HistoryServiceClient.FindSessions(ctx, request, options...)
}

func (c profileCountHistoryClient) BatchGetSessionSummaries(ctx context.Context, request *historypb.BatchGetSessionSummariesRequest, options ...grpc.CallOption) (*historypb.BatchGetSessionSummariesResponse, error) {
	c.routes.record("HistoryService.BatchGetSessionSummaries")
	return c.HistoryServiceClient.BatchGetSessionSummaries(ctx, request, options...)
}
