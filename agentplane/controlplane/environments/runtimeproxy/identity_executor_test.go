package runtimeproxy

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func (f *environmentFixture) serveIdentityRuntime(t *testing.T, g *Server, boot string) {
	t.Helper()
	destination, err := g.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	security := peertls.Security{Mode: peertls.MutualTLS, TLS: &f.runtimeTLS}
	creds, err := security.ServerCredentials(peertls.RuntimeProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds))
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, &observedRuntime{environmentUID: string(f.environment.UID), incarnationUID: string(f.pod.UID), bootID: boot})
	executorpb.RegisterExecutorServer(server, &echoForwardExecutor{})
	destination.Target = grpcserver.Serve(t, server)
	_, done, _ := runObserver(t, g, destination)
	awaitConnection(t, g, string(f.environment.UID), boot, done)
	host, portString, err := net.SplitHostPort(destination.Target)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portString)
	if err != nil {
		t.Fatal(err)
	}
	generation := int64(1)
	if previous := f.environment.Status.RuntimeAssignment; previous != nil {
		generation = previous.Generation + 1
	}
	f.environment.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{
		Generation: generation, Admission: environmentapi.RuntimeServing, AcceptedBootID: boot,
		Host: host, Port: int32(port), ExpectedPeerURI: destination.PeerURI, IncarnationUID: string(f.pod.UID),
	}
	if err := f.rows.WriteStatus(t.Context(), f.environment); err != nil {
		t.Fatal(err)
	}
}

func TestIdentityExecutor(t *testing.T) {
	f := newEnvironmentFixture(t)
	policy := policyservicetesting.New(t, f.namespace, peertls.EnvironmentControllerURI)
	a := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "builder-a")
	b := workloadauthtesting.NewWorkload(t, api, policy, f.namespace, "builder-b")
	identities := policy.View()
	health := watchhealth.New()
	health.MarkSynced()
	grant := &auth.ServiceDelegationConfig{
		Actors:  []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}},
		Methods: []string{executorpb.Executor_OpenSession_FullMethodName, executorpb.Executor_StartProcess_FullMethodName},
	}
	config := Config{
		Namespace: f.namespace, RunnerSecurity: peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		ControllerServices: []string{peertls.ActionsURI},
		ExecutorWorkloads:  a.SVIDResolver(t, []string{f.namespace}, identities), ExecutorDelegation: grant,
	}
	g, err := New(config, f.objects, f.rows, health, identities)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := g.Methods()
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range grpcmethods.Of(executorpb.Executor_ServiceDesc) {
		if _, ok := methods[method.Name]; !ok {
			t.Errorf("%s is missing", method.Name)
		}
	}
	proxy := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, g.RegisterProxy, a.URI, b.URI, peertls.ActionsURI, peertls.CentralSamplerURI)
	client := executorpb.NewExecutorClient(proxy)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	direct := grpcmethods.Caller(ctx, a.URI)
	actor := grpcmethods.Caller(ctx, peertls.ActionsURI)
	delegated := grpcmethods.WithActionDelegation(t, actor, a.Identity)
	bind := func(identity auth.Identity) {
		t.Helper()
		f.environment.Spec.Identity = &environmentapi.IdentityRef{Name: identity.Name, UID: identity.UID}
		if err := f.rows.WriteSpec(ctx, f.environment); err != nil {
			t.Fatal(err)
		}
	}
	f.environment.Spec.Running = true
	// A stale display name matches B. Only A holds the bound UID.
	bind(auth.Identity{Name: b.Identity.Name, UID: a.Identity.UID})
	f.serveIdentityRuntime(t, g, "first-boot")
	target := &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: string(f.environment.UID)}}
	open := func(ctx context.Context) *executorpb.StartProcessRequest {
		t.Helper()
		stream, err := client.OpenSession(ctx, &executorpb.OpenSessionRequest{Scope: &executorpb.ExecutionScope{Destination: target}, RequestId: "open"})
		if err != nil {
			t.Fatal(err)
		}
		first, err := stream.Recv()
		if err != nil || first.GetIncarnationUid() != string(f.pod.UID) || first.GetExecutionSessionId() == "" {
			t.Fatalf("open: %v, %v", first, err)
		}
		return &executorpb.StartProcessRequest{Scope: &executorpb.ExecutionScope{Destination: target, ExpectedIncarnationUid: first.IncarnationUid}, ExecutionSessionId: first.ExecutionSessionId, RequestId: "start", ProcessId: "build", Argv: []string{"./build.sh"}}
	}
	start := func(ctx context.Context, request *executorpb.StartProcessRequest, want codes.Code) {
		t.Helper()
		response, err := client.StartProcess(ctx, request)
		if status.Code(err) != want || err == nil && response.GetProcessId() != request.ProcessId {
			t.Fatalf("start: %v, %v, want %v", response, err, want)
		}
	}
	command := open(direct)
	start(direct, command, codes.OK)
	command.Scope.Attribution = &executorpb.ExecutionScope_IdentityUid{IdentityUid: b.Identity.UID}
	start(direct, command, codes.InvalidArgument)
	command.Scope.Attribution = &executorpb.ExecutionScope_SessionId{SessionId: a.Identity.UID}
	start(delegated, command, codes.InvalidArgument)
	command.Scope.Attribution = nil
	legacy := proto.CloneOf(command)
	legacy.Scope.Destination = &identitypb.EnvironmentDestination{
		Target: &identitypb.EnvironmentTarget{Namespace: f.namespace, Name: f.environment.Name, Uid: string(f.environment.UID)},
		Owner:  &identitypb.ServiceAccount{Namespace: f.namespace, Name: f.environment.Name},
	}
	start(direct, legacy, codes.InvalidArgument)
	queued := open(delegated)
	start(delegated, queued, codes.OK)
	start(grpcmethods.Caller(ctx, b.URI), command, codes.PermissionDenied)
	start(grpcmethods.WithActionDelegation(t, actor, b.Identity), command, codes.PermissionDenied)
	start(actor, command, codes.PermissionDenied)
	start(grpcmethods.WithActionDelegation(t, grpcmethods.Caller(ctx, peertls.CentralSamplerURI), a.Identity), command, codes.PermissionDenied)
	if _, err := client.ReadProcess(delegated, &executorpb.ReadProcessRequest{Scope: command.Scope}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted delegated method: %v", err)
	}
	for caller, want := range map[context.Context]codes.Code{direct: codes.Unauthenticated, delegated: codes.PermissionDenied} {
		if _, err := environmentruntimepb.NewEnvironmentRuntimeClient(proxy).Quiesce(caller, nil); status.Code(err) != want {
			t.Fatalf("Identity lifecycle call: %v", err)
		}
	}
	// Simulate a dispatch delayed past a rebind. Keep the old Runtime healthy
	// so neither a broken connection nor a stale incarnation can mask an auth bug.
	queued.RequestId = "queued"
	bind(b.Identity)
	start(delegated, queued, codes.PermissionDenied)
	start(direct, command, codes.PermissionDenied)
	second := grpcmethods.Caller(ctx, b.URI)
	current := open(second)
	start(second, current, codes.OK)

	f.environment.Spec.Identity = nil
	if err := f.rows.WriteSpec(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	start(second, current, codes.PermissionDenied)
	bind(b.Identity)

	// The observer remains connected while the controller replaces its accepted boot.
	f.environment.Status.RuntimeAssignment.AcceptedBootID = "replacement"
	f.environment.Status.RuntimeAssignment.Generation++
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	start(second, current, codes.Unavailable)

	f.createReadyPod(t, "replacement")
	f.environment.Status.Incarnation = &environmentapi.Incarnation{Name: f.pod.Name, UID: string(f.pod.UID)}
	if err := f.rows.WriteStatus(ctx, f.environment); err != nil {
		t.Fatal(err)
	}
	f.serveIdentityRuntime(t, g, "replacement")
	start(second, current, codes.FailedPrecondition)
	start(second, open(second), codes.OK)
}
