package forwarding

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestExecutionConnectionOnlySignalsVerifiedIncarnationChanges(t *testing.T) {
	c := testConnection()
	identity := c.Identity
	gateway := assignedGateway(c)
	routeCalls := 0
	server := &executorServer{route: func(ctx context.Context, scope *executorpb.ExecutionScope, newSession bool) (*Connection, error) {
		routeCalls++
		return gateway.executionRoute(ctx, scope, newSession)
	}, timeout: gateway.timeout}
	scope := &executorpb.ExecutionScope{
		Destination: &identitypb.EnvironmentDestination{
			Target: &identitypb.EnvironmentTarget{Uid: identity.Uid},
		},
		ExpectedIncarnationUid: "previous-incarnation", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: "sampler-session"},
	}
	c.BootID = "previous-boot"

	_, _, _, err := server.executionConnection(t.Context(), scope, false)
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("stale execution scope = %v, want Unavailable", err)
	}
	for _, detail := range status.Convert(err).Details() {
		if _, ok := detail.(*executorpb.EnvironmentIncarnationChanged); ok {
			t.Fatalf("stale Server holder carried a rebind detail: %v", detail)
		}
	}
	unbound := proto.CloneOf(scope)
	unbound.ExpectedIncarnationUid = ""
	if _, _, _, err := server.executionConnection(t.Context(), unbound, true); status.Code(err) != codes.Unavailable {
		t.Fatalf("unbound open used stale Runtime holder: %v", err)
	}
	c.BootID = "boot"
	if _, err := checkedExecutor(&executorpb.ExecutionScope{
		Destination:            &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: "another-environment"}},
		ExpectedIncarnationUid: "previous-incarnation",
	}, c); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("wrong assignment UID = %v, want InvalidArgument before incarnation details", err)
	}
	foreign := proto.CloneOf(scope)
	foreign.ExpectedIncarnationUid = c.PodUID
	foreign.Attribution = &executorpb.ExecutionScope_IdentityUid{IdentityUid: scope.GetSessionId()}
	if _, _, _, err := server.executionConnection(t.Context(), foreign, false); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("gateway admitted Identity attribution: %v", err)
	}
	for _, destination := range []*identitypb.EnvironmentDestination{
		scope.Destination,
		{Target: &identitypb.EnvironmentTarget{Uid: identity.Uid}},
	} {
		unbound.Destination = destination
		_, connection, stop, err := server.executionConnection(t.Context(), unbound, true)
		if err != nil {
			t.Fatalf("unbound open for %v did not resolve current Runtime: %v", destination, err)
		}
		stop()
		if connection != c {
			t.Fatalf("bound wrong Runtime for %v", destination)
		}
	}
	_, _, _, err = server.executionConnection(t.Context(), scope, false)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale execution scope with current holder = %v, want FailedPrecondition", err)
	}
	var changed *executorpb.EnvironmentIncarnationChanged
	for _, detail := range status.Convert(err).Details() {
		if candidate, ok := detail.(*executorpb.EnvironmentIncarnationChanged); ok {
			changed = candidate
		}
	}
	if changed == nil || changed.GetEnvironmentUid() != identity.Uid || changed.GetIncarnationUid() != c.PodUID {
		t.Fatalf("stale execution details = %v, want verified Environment %q and incarnation %q", status.Convert(err).Details(), identity.Uid, c.PodUID)
	}

	for _, test := range []struct {
		name     string
		scope    *executorpb.ExecutionScope
		withdraw bool
		noRoute  bool
		code     codes.Code
	}{
		{name: "invalid scope", scope: &executorpb.ExecutionScope{Destination: scope.Destination, Attribution: scope.Attribution}, code: codes.InvalidArgument},
		{name: "wrong name", scope: &executorpb.ExecutionScope{
			Destination:            &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Name: "another", Uid: identity.Uid}},
			ExpectedIncarnationUid: scope.ExpectedIncarnationUid, Attribution: scope.Attribution,
		}, code: codes.InvalidArgument},
		{name: "wrong legacy namespace", scope: &executorpb.ExecutionScope{
			Destination: &identitypb.EnvironmentDestination{
				Target: &identitypb.EnvironmentTarget{Namespace: "other", Name: identity.Name, Uid: identity.Uid},
				Owner:  &identitypb.ServiceAccount{Namespace: "other", Name: identity.Name},
			},
			ExpectedIncarnationUid: scope.ExpectedIncarnationUid, Attribution: scope.Attribution,
		}, noRoute: true, code: codes.InvalidArgument},
		{name: "foreign Environment", scope: &executorpb.ExecutionScope{
			Destination: &identitypb.EnvironmentDestination{
				Target: &identitypb.EnvironmentTarget{Uid: "another-environment"},
			},
			ExpectedIncarnationUid: scope.ExpectedIncarnationUid, Attribution: scope.Attribution,
		}, code: codes.Unavailable},
		{name: "withdrawn assignment", scope: scope, withdraw: true, code: codes.Unavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			routeCallsBefore := routeCalls
			if test.withdraw {
				delete(gateway.observer.assignments, identity.Uid)
			}
			_, _, _, err := server.executionConnection(t.Context(), test.scope, false)
			if status.Code(err) != test.code {
				t.Fatalf("execution scope = %v, want %s", err, test.code)
			}
			if test.noRoute && routeCalls != routeCallsBefore {
				t.Fatalf("invalid legacy request reached routing %d times", routeCalls-routeCallsBefore)
			}
			for _, detail := range status.Convert(err).Details() {
				if _, ok := detail.(*executorpb.EnvironmentIncarnationChanged); ok {
					t.Fatalf("rejected request carried a rebind detail: %v", detail)
				}
				if test.name == "invalid scope" {
					if _, ok := detail.(*executorpb.ExecutionEnvironmentFailure); ok {
						t.Fatalf("unverified destination carried environment state: %v", detail)
					}
				}
			}
		})
	}
}

type testAuthority struct {
	environmentruntimepb.LifecycleAuthorityServiceClient
	err error
}

func (a *testAuthority) Check(context.Context, *environmentruntimepb.LifecycleAuthorityServiceCheckRequest, ...grpc.CallOption) (*environmentruntimepb.LifecycleAuthorityServiceCheckResponse, error) {
	return &environmentruntimepb.LifecycleAuthorityServiceCheckResponse{}, a.err
}

type quiesceRuntime struct {
	environmentruntimepb.EnvironmentRuntimeClient
	calls       int
	beforeReply func()
}

func (r *quiesceRuntime) Quiesce(_ context.Context, req *sessionpb.QuiesceRequest, _ ...grpc.CallOption) (*sessionpb.QuiesceResponse, error) {
	r.calls++
	if req.GetIfIdleSince().GetSeconds() != 42 {
		return nil, status.Error(codes.Aborted, "lost idle guard")
	}
	if r.beforeReply != nil {
		r.beforeReply()
	}
	return &sessionpb.QuiesceResponse{Stage: sessionpb.QuiesceStage_QUIESCE_STAGE_DRAINING}, nil
}

func TestGatewayQuiesceRequiresCurrentDrainThroughReply(t *testing.T) {
	runtime := &quiesceRuntime{}
	connection := testConnection()
	id := connection.Identity
	connection.Runtime = runtime
	gateway := assignedGateway(connection)
	o := gateway.observer
	a := o.assignments[id.Uid]
	authority := &testAuthority{}
	gateway.Authority = authority
	service := &gatewayLifecycle{gateway: gateway}
	req := &environmentruntimepb.GatewayLifecycleServiceQuiesceRequest{
		EnvironmentUid: id.Uid, AssignmentGeneration: a.Generation, IncarnationUid: "pod", AcceptedBootId: "boot",
		Request: &sessionpb.QuiesceRequest{IfIdleSince: &timestamppb.Timestamp{Seconds: 42}},
	}
	req.Fence = &environmentruntimepb.LifecycleFence{EnvironmentUid: id.Uid, AssignmentGeneration: a.Generation, IncarnationUid: "pod", AcceptedBootId: "boot", Operation: environmentruntimepb.LifecycleFence_OPERATION_QUIESCE}
	reject := func(want codes.Code) {
		t.Helper()
		if response, err := service.Quiesce(t.Context(), req); response != nil || status.Code(err) != want {
			t.Fatalf("Quiesce = %v, %v; want %s", response, err, want)
		}
	}
	reject(codes.Aborted) // Serving, not draining.
	a.Admission = environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING
	req.AcceptedBootId = ""
	reject(codes.InvalidArgument)
	req.AcceptedBootId = "old-boot"
	req.Fence.AcceptedBootId = "old-boot"
	reject(codes.Aborted)
	req.AcceptedBootId = "boot"
	req.Fence.AcceptedBootId = "boot"
	a.Generation++
	reject(codes.Aborted)
	req.AssignmentGeneration = a.Generation
	req.Fence.AssignmentGeneration = a.Generation
	req.IncarnationUid = "old-pod"
	req.Fence.IncarnationUid = "old-pod"
	reject(codes.Aborted)
	req.IncarnationUid = "pod"
	req.Fence.IncarnationUid = "pod"
	authority.err = status.Error(codes.FailedPrecondition, "lost leadership")
	reject(codes.FailedPrecondition)
	authority.err = nil
	if runtime.calls != 0 {
		t.Fatalf("invalid requests reached Runtime %d times", runtime.calls)
	}
	response, err := service.Quiesce(t.Context(), req)
	if err != nil || response.GetResponse().GetStage() != sessionpb.QuiesceStage_QUIESCE_STAGE_DRAINING {
		t.Fatalf("forwarding with idle guard: %v, %v", response, err)
	}
	runtime.beforeReply = func() { a.Generation++ }
	reject(codes.Aborted)
	req.AssignmentGeneration = a.Generation
	req.Fence.AssignmentGeneration = a.Generation
	runtime.beforeReply = func() { delete(o.assignments, id.Uid) }
	reject(codes.Unavailable)
	if runtime.calls != 3 {
		t.Fatalf("got %d Runtime calls, want one per admitted request", runtime.calls)
	}
}

// A proxied call can take a connection from holder just before its observer ends it and closes the
// ClientConn; gRPC then fails the call Canceled ("the client connection is closing"), which callers
// do not retry.
func TestCallOnEndedConnectionReportsTheEnd(t *testing.T) {
	conn, err := grpc.NewClient("passthrough:///test-runner.invalid:1", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	connection := &Connection{Ended: make(chan struct{})}
	connection.direct = &fencedRuntimeConn{conn: conn, headers: metadata.MD{}, connection: connection}
	connection.Runtime = environmentruntimepb.NewEnvironmentRuntimeClient(connection.direct)
	connection.End(ErrSuperseded)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := connection.Runtime.GetStatus(t.Context(), &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Aborted {
		t.Fatalf("call on an ended connection = %v, want the connection's end (Aborted)", err)
	}
}

func TestRoutedScopeFillsAndChecksTheDestination(t *testing.T) {
	destination := &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: "routed-environment"}}
	for _, test := range []struct {
		name    string
		request *executorpb.StartProcessRequest
		want    *identitypb.EnvironmentDestination
		code    codes.Code
	}{
		{name: "field only", request: &executorpb.StartProcessRequest{EnvironmentUid: "routed-environment", Scope: &executorpb.ExecutionScope{}}, want: destination},
		{name: "matching field", request: &executorpb.StartProcessRequest{EnvironmentUid: "routed-environment", Scope: &executorpb.ExecutionScope{Destination: destination}}, want: destination},
		{name: "destination only", request: &executorpb.StartProcessRequest{Scope: &executorpb.ExecutionScope{Destination: destination}}, want: destination},
		{name: "field names another Environment", request: &executorpb.StartProcessRequest{
			EnvironmentUid: "another-environment", Scope: &executorpb.ExecutionScope{Destination: destination},
		}, code: codes.InvalidArgument},
	} {
		t.Run(test.name, func(t *testing.T) {
			original := proto.CloneOf(test.request)
			routed, err := routedScope(test.request)
			if status.Code(err) != test.code {
				t.Fatalf("routedScope = %v, want %s", err, test.code)
			}
			if err == nil && !proto.Equal(routed.GetScope().GetDestination(), test.want) {
				t.Fatalf("routed destination = %v, want %v", routed.GetScope().GetDestination(), test.want)
			}
			if !proto.Equal(test.request, original) {
				t.Fatalf("routedScope changed the caller's request to %v", test.request)
			}
		})
	}
}
