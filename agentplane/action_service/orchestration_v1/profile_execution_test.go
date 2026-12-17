package orchestrationv1

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestCallerIdentityOrchestrationUsesOnlyDelegatedPeers(t *testing.T) {
	f := newFixture(t)
	owned := f.launch(t, "profile-owned")
	foreign := f.launch(t, "profile-foreign")
	callerIdentity := f.sandboxIdentity(t, owned)
	caller := store.IdentityCaller{Identity: store.Identity{Name: callerIdentity.GetName(), UID: callerIdentity.GetUid()}}
	sessionID := uuid.NewString()
	peer := &orchestrationProfilePeer{
		environments: map[string]*environmentpb.EnvironmentDescriptor{string(owned.UID): f.sandbox(t, owned.Name), string(foreign.UID): f.sandbox(t, foreign.Name)},
		session: &dispatcherpb.Session{
			SessionId: sessionID,
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
				EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: owned.Name, Uid: string(owned.UID)}, Harness: sessionpb.Harness_HARNESS_CODEX},
			}},
			Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_ACCEPTED},
		},
	}
	ca := transporttesting.NewCA(t)
	serverTLS, err := ca.Issue(t, peertls.SessionDispatcherURI).WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.UnaryInterceptor(peer.capture), grpc.Creds(credentials.NewTLS(serverTLS)))
	environmentpb.RegisterEnvironmentServiceServer(server, peer)
	dispatcherpb.RegisterSessionDispatcherServer(server, peer)
	address := grpcserver.Serve(t, server)
	actionsTLS := ca.IssueClientTLS(t, peertls.ActionsURI, peertls.SessionDispatcherURI)
	connection, err := workloadgrpc.DialDelegated(address, "", 10*time.Second, actionsTLS, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })

	routes := &profileRouteCalls{}
	f.executor.environment = profileCountEnvironmentClient{EnvironmentServiceClient: f.executor.environment, routes: routes}
	f.executor.dispatcher = profileCountDispatcherClient{SessionDispatcherClient: f.executor.dispatcher, routes: routes}
	f.executor.callerEnvironment = environmentpb.NewEnvironmentServiceClient(connection)
	f.executor.callerDispatcher = dispatcherpb.NewSessionDispatcherClient(connection)

	provenance := map[string]struct{}{}
	for _, action := range []struct {
		name string
		args any
	}{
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
	if direct := routes.snapshot(); len(direct) != 0 {
		t.Errorf("caller-profile Actions used broker peers: %v", direct)
	}
	if f.findSandbox(t, launchName) != nil {
		t.Errorf("caller-profile launch provisioned Sandbox %q", launchName)
	}
	if _, found := f.lookupIdentity(t, launchName); found {
		t.Errorf("caller-profile launch provisioned Identity %q", launchName)
	}
	if len(f.identities.DatabasePolicySets(t)) != setsBefore || len(f.identities.DatabasePolicyBindings(t)) != bindingsBefore {
		t.Error("caller-profile launch provisioned PolicySets or PolicyBindings")
	}

	for _, call := range peer.snapshot() {
		if !proto.Equal(call.envelope.GetIdentity(), callerIdentity) {
			t.Errorf("%s delegated Identity = %v, want %v", call.method, call.envelope.GetIdentity(), callerIdentity)
		}
		if call.authorization != "" {
			t.Errorf("%s authorization = %q, want none beside the Action Service SVID", call.method, call.authorization)
		}
		if _, found := provenance[call.envelope.GetAction().GetRequestId()+":"+call.envelope.GetAction().GetExecutionId()]; !found {
			t.Errorf("%s provenance = %v, which belongs to no caller-profile Action", call.method, call.envelope.GetAction())
		}
	}
	for _, method := range []string{"/GetEnvironment", "/GetSession", "/SubmitInput"} {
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

	mu                    sync.Mutex
	calls                 []orchestrationProfileCall
	environments          map[string]*environmentpb.EnvironmentDescriptor
	rejectEnvironmentName string
	session               *dispatcherpb.Session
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
	env := p.environments[request.GetEnvironmentUid()]
	rejected := env.GetName() == p.rejectEnvironmentName
	p.mu.Unlock()
	if rejected {
		return nil, status.Error(codes.PermissionDenied, "caller cannot read this Sandbox")
	}
	if env == nil {
		return nil, status.Error(codes.NotFound, "environment not found")
	}
	return proto.CloneOf(env), nil
}

func (p *orchestrationProfilePeer) ListEnvironments(context.Context, *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	return &environmentpb.ListEnvironmentsResponse{}, nil
}

func (p *orchestrationProfilePeer) SubmitInput(_ context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	return &dispatcherpb.SubmitInputResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: request.GetSessionId(),
		State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}, nil
}

func (p *orchestrationProfilePeer) GetSession(context.Context, *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	return &dispatcherpb.GetSessionResponse{Session: proto.CloneOf(p.session)}, nil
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

func (c profileCountDispatcherClient) SubmitInput(ctx context.Context, request *dispatcherpb.SubmitInputRequest, options ...grpc.CallOption) (*dispatcherpb.SubmitInputResponse, error) {
	c.routes.record("SessionDispatcher.SubmitInput")
	return c.SessionDispatcherClient.SubmitInput(ctx, request, options...)
}

func (c profileCountDispatcherClient) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest, options ...grpc.CallOption) (*dispatcherpb.GetSessionResponse, error) {
	c.routes.record("SessionDispatcher.GetSession")
	return c.SessionDispatcherClient.GetSession(ctx, request, options...)
}
