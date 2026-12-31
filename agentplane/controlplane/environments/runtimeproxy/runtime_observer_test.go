package runtimeproxy

import (
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	runtimecontrol "github.com/agentydragon/ducktape/agentplane/env/runtime/control"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentruntimestatepb "github.com/agentydragon/ducktape/agentplane/proto/environmentruntimestatepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	ctrlcache "sigs.k8s.io/controller-runtime/pkg/cache"
)

type observedRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	environmentUID string
	incarnationUID string
	bootID         string
	facts          *environmentruntimestatepb.EnvironmentRuntimeFacts
	calls          atomic.Int32
	quiesceCalls   atomic.Int32
}

func (r *observedRuntime) WatchState(request *environmentruntimepb.WatchStateRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	if request.GetEnvironmentUid() != r.environmentUID || request.GetIncarnationUid() != r.incarnationUID ||
		request.GetObserveOnly() {
		return status.Error(codes.FailedPrecondition, "invalid Runtime observation fence")
	}
	if err := stream.Send(&environmentruntimepb.WatchStateResponse{
		EnvironmentUid:           request.EnvironmentUid,
		EnvironmentRuntimeBootId: r.bootID, IncarnationUid: request.IncarnationUid,
		Facts: r.facts,
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (r *observedRuntime) validateFence(ctx context.Context) error {
	md, _ := metadata.FromIncomingContext(ctx)
	for key, want := range map[string]string{
		"agentplane-environment-uid":             r.environmentUID,
		"agentplane-incarnation-uid":             r.incarnationUID,
		"agentplane-environment-runtime-boot-id": r.bootID,
	} {
		got := md.Get(key)
		if len(got) != 1 {
			return status.Errorf(codes.InvalidArgument, "Runtime request requires one %s", key)
		}
		if got[0] != want {
			return status.Errorf(codes.FailedPrecondition, "Runtime request has stale %s", key)
		}
	}
	return nil
}

func (r *observedRuntime) GetStatus(ctx context.Context, _ *sessionpb.GetStatusRequest) (*sessionpb.GetStatusResponse, error) {
	if err := r.validateFence(ctx); err != nil {
		return nil, err
	}
	r.calls.Add(1)
	return &sessionpb.GetStatusResponse{}, nil
}

func (r *observedRuntime) Quiesce(ctx context.Context, _ *sessionpb.QuiesceRequest) (*sessionpb.QuiesceResponse, error) {
	if err := r.validateFence(ctx); err != nil {
		return nil, err
	}
	r.quiesceCalls.Add(1)
	return &sessionpb.QuiesceResponse{Stage: sessionpb.QuiesceStage_QUIESCE_STAGE_QUIESCED}, nil
}

func TestRuntimeObserverPublishesIdentityAndFencesRPCs(t *testing.T) {
	for _, mode := range []peertls.SecurityMode{peertls.MutualTLS, peertls.Insecure} {
		t.Run(string(mode), func(t *testing.T) {
			testRuntimeObserver(t, mode)
		})
	}
}

func TestAnyServerReplicaObservesAndCallsOneRuntime(t *testing.T) {
	for _, uri := range []string{peertls.RuntimeProxyURI} {
		t.Run(uri, func(t *testing.T) { testAnyReplicaObservesAndCallsOneRuntime(t, uri) })
	}
}

func testAnyReplicaObservesAndCallsOneRuntime(t *testing.T, uri string) {
	f := newEnvironmentFixture(t)
	f.serverTLS = f.ca.Issue(t, uri)
	serverA := f.newServer(t)
	serverB := f.newServer(t)
	destinationA, backend := startProductionRuntime(t, f, serverA)
	destinationB, err := serverB.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	destinationB.Target = destinationA.Target

	cancelA, doneA, _ := runObserver(t, serverA, destinationA)
	cancelB, doneB, resultB := runObserver(t, serverB, destinationB)
	defer cancelB()
	awaitConnection(t, serverA, string(f.environment.UID), "shared-runtime-boot", doneA)
	connectionB := awaitConnection(t, serverB, string(f.environment.UID), "shared-runtime-boot", doneB)
	clientA := startProxyClient(t, serverA)
	clientB := startProxyClient(t, serverB)
	if _, err := clientA.GetStatus(f.callerContext(peertls.AppURI), &sessionpb.GetStatusRequest{EnvironmentUid: string(f.environment.UID)}); err != nil {
		t.Fatalf("Server A did not call the shared Runtime: %v", err)
	}
	if _, err := clientB.GetStatus(f.callerContext(peertls.AppURI), &sessionpb.GetStatusRequest{EnvironmentUid: string(f.environment.UID)}); err != nil {
		t.Fatalf("Server B did not call the shared Runtime: %v", err)
	}
	if got := backend.calls.Load(); got != 2 {
		t.Fatalf("shared Runtime received %d calls, want one from each Server", got)
	}

	cancelA()
	waitObserver(t, doneA)
	if _, err := clientB.GetStatus(f.callerContext(peertls.AppURI), &sessionpb.GetStatusRequest{EnvironmentUid: string(f.environment.UID)}); err != nil {
		t.Fatalf("Server B stopped serving after observer A closed: %v", err)
	}
	cancelA, doneA, _ = runObserver(t, serverA, destinationA)
	defer cancelA()
	awaitConnection(t, serverA, string(f.environment.UID), "shared-runtime-boot", doneA)
	if _, err := clientB.GetStatus(f.callerContext(peertls.AppURI), &sessionpb.GetStatusRequest{EnvironmentUid: string(f.environment.UID)}); err != nil {
		t.Fatalf("Server B stopped serving after observer A restarted: %v", err)
	}
	if current, err := serverB.connections.holder(string(f.environment.UID)); err != nil || current != connectionB {
		t.Fatalf("Server A changed Server B's local connection: %v, %+v", err, current)
	}
	if got := backend.calls.Load(); got != 4 {
		t.Fatalf("shared Runtime received %d calls after observer restart, want 4", got)
	}

	credentials, err := f.serverTLS.ClientCredentials(destinationA.PeerURI)
	if err != nil {
		t.Fatal(err)
	}
	directConn := grpcserver.NewClient(t, destinationA.Target, grpc.WithTransportCredentials(credentials), grpc.WithNoProxy())
	directClient := environmentruntimepb.NewEnvironmentRuntimeClient(directConn)
	staleWatch, err := directClient.WatchState(t.Context(), &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: string(f.environment.UID), IncarnationUid: "replaced-incarnation",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := staleWatch.Recv(); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("Runtime accepted a stale incarnation observation: %v", err)
	}
	staleBoot := metadata.AppendToOutgoingContext(
		t.Context(),
		"agentplane-environment-uid", string(f.environment.UID),
		"agentplane-incarnation-uid", string(f.pod.UID),
		"agentplane-environment-runtime-boot-id", "retired-runtime-boot",
	)
	if _, err := directClient.GetStatus(staleBoot, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("Runtime accepted a stale boot fence: %v", err)
	}
	staleIncarnation := metadata.AppendToOutgoingContext(
		t.Context(),
		"agentplane-environment-uid", string(f.environment.UID),
		"agentplane-incarnation-uid", "replaced-incarnation",
		"agentplane-environment-runtime-boot-id", "shared-runtime-boot",
	)
	if _, err := directClient.GetStatus(staleIncarnation, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("Runtime accepted a stale incarnation call: %v", err)
	}
	if got := backend.calls.Load(); got != 4 {
		t.Fatalf("stale direct calls reached the Runtime backend: calls=%d", got)
	}
	// The Executor on the same listener shares the fence: its stand-in answers Unimplemented
	// only if a call gets past it.
	otherEnvironment := metadata.AppendToOutgoingContext(
		t.Context(),
		"agentplane-environment-uid", "replaced-environment",
		"agentplane-incarnation-uid", string(f.pod.UID),
		"agentplane-environment-runtime-boot-id", "shared-runtime-boot",
	)
	directExecutor := executorpb.NewExecutorClient(directConn)
	for _, stale := range []struct {
		name string
		ctx  context.Context
		want codes.Code
	}{
		{"Environment", otherEnvironment, codes.PermissionDenied},
		{"incarnation", staleIncarnation, codes.Unavailable},
		{"boot", staleBoot, codes.Unavailable},
	} {
		if _, err := directExecutor.StartProcess(stale.ctx, &executorpb.StartProcessRequest{}); status.Code(err) != stale.want {
			t.Fatalf("Executor StartProcess with a stale %s = %v, want %v", stale.name, err, stale.want)
		}
	}
	select {
	case err := <-resultB:
		t.Fatalf("Server B observer stopped while Server A restarted: %v", err)
	default:
	}
}

type statusOnlyRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	calls atomic.Int32
}

func (r *statusOnlyRuntime) GetStatus(context.Context, *sessionpb.GetStatusRequest) (*sessionpb.GetStatusResponse, error) {
	r.calls.Add(1)
	return &sessionpb.GetStatusResponse{}, nil
}

func startProductionRuntime(t *testing.T, f *environmentFixture, g *Server) (forwarding.Destination, *statusOnlyRuntime) {
	t.Helper()
	destination, err := g.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	opened, err := (peertls.Security{Mode: peertls.MutualTLS, TLS: &f.runtimeTLS}).Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = opened.Close() })
	backend := &statusOnlyRuntime{}
	changes := make(chan struct{})
	runtimeServer := runtimecontrol.New(runtimecontrol.Config{
		EnvironmentUID: destination.Identity.Uid, BootID: "shared-runtime-boot", ListenAddress: "127.0.0.1:0",
		Security: opened, IsClosing: func() bool { return false }, AdoptIncarnation: func(context.Context, string) error { return nil },
		Facts: func() (*environmentruntimestatepb.EnvironmentRuntimeFacts, error) {
			return &environmentruntimestatepb.EnvironmentRuntimeFacts{}, nil
		},
		Changes: func() <-chan struct{} { return changes },
	}, backend, &harnesshostpb.UnimplementedHarnessHostServer{})
	listener, server, err := runtimeServer.Listen(&executorpb.UnimplementedExecutorServer{})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	destination.Target = listener.Addr().String()

	controllerTLS := f.ca.Issue(t, peertls.EnvironmentControllerURI)
	controllerCredentials, err := controllerTLS.ClientCredentials(destination.PeerURI)
	if err != nil {
		t.Fatal(err)
	}
	controllerConn := grpcserver.NewClient(t, destination.Target, grpc.WithTransportCredentials(controllerCredentials), grpc.WithNoProxy())
	controllerCtx, stopController := context.WithCancel(t.Context())
	t.Cleanup(stopController)
	controllerWatch, err := environmentruntimepb.NewEnvironmentRuntimeClient(controllerConn).WatchState(controllerCtx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: destination.Identity.Uid, IncarnationUid: destination.PodUID, ObserveOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := controllerWatch.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if bound.GetEnvironmentUid() != destination.Identity.Uid || bound.GetIncarnationUid() != destination.PodUID || bound.GetEnvironmentRuntimeBootId() != "shared-runtime-boot" {
		t.Fatalf("Runtime did not bind its Controller-observed identity: %v", bound)
	}
	return destination, backend
}

func startProxyClient(t *testing.T, g *Server) environmentruntimepb.EnvironmentRuntimeClient {
	t.Helper()
	return environmentruntimepb.NewEnvironmentRuntimeClient(serveServer(t, g, g.RegisterProxy))
}

func testRuntimeObserver(t *testing.T, mode peertls.SecurityMode) {
	t.Helper()
	f := newEnvironmentFixture(t)
	g := f.newServer(t)
	g.config.RunnerSecurity = peertls.Security{Mode: mode}
	runtimeSecurity := peertls.Security{Mode: mode}
	if mode == peertls.MutualTLS {
		g.config.RunnerSecurity.TLS = &f.serverTLS
		runtimeSecurity.TLS = &f.runtimeTLS
	}
	destination, err := g.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := runtimeSecurity.ServerCredentials(peertls.RuntimeProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds))
	runtime := &observedRuntime{
		environmentUID: string(f.environment.UID), incarnationUID: string(f.pod.UID), bootID: "test-runner-boot",
		facts: &environmentruntimestatepb.EnvironmentRuntimeFacts{
			QuiesceStage:  sessionpb.QuiesceStage_QUIESCE_STAGE_FLUSHING,
			SetupsRunning: true,
		},
	}
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, runtime)
	executorpb.RegisterExecutorServer(server, &echoForwardExecutor{})
	destination.Target = grpcserver.Serve(t, server)
	cancel, done, _ := runObserver(t, g, destination)
	connection := awaitConnection(t, g, string(f.environment.UID), "test-runner-boot", done)
	if _, err := connection.Runtime.GetStatus(t.Context(), &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatal(err)
	}
	if runtime.calls.Load() != 1 {
		t.Fatal("Runtime call did not reach server")
	}
	if mode == peertls.MutualTLS {
		testGatewayExecution(t, f, g, destination)
	}
	cancel()
	waitObserver(t, done)
	if _, err := g.connections.holder(string(f.environment.UID)); status.Code(err) != codes.Unavailable {
		t.Fatal("closed Runtime connection remained callable: ", err)
	}
}

// The standalone Gateway authenticates its own Runtime connection using mTLS.
func testGatewayExecution(t *testing.T, f *environmentFixture, g *Server, destination forwarding.Destination) {
	t.Helper()
	gateway, _ := assignedGateway(t, f, destination, "test-runner-boot")
	publicConn := serveServer(t, g, gateway.RegisterGateway)
	execCtx, stopExec := context.WithTimeout(grpcmethods.Caller(t.Context(), peertls.CentralSamplerURI), 5*time.Second)
	defer stopExec()
	exec, err := executorpb.NewExecutorClient(publicConn).OpenSession(execCtx, &executorpb.OpenSessionRequest{
		Scope: &executorpb.ExecutionScope{
			Destination: &identitypb.EnvironmentDestination{
				Target: &identitypb.EnvironmentTarget{Uid: string(f.environment.UID)},
			},
			Attribution: &executorpb.ExecutionScope_SessionId{SessionId: "test-runner-exec-session"},
		},
		RequestId: "open-session-request",
	})
	if err != nil {
		t.Fatal(err)
	}
	opened, err := exec.Recv()
	if err != nil || opened.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED || opened.GetExecutionSessionId() != "forwarded-session" {
		t.Fatalf("Runtime execution session was not forwarded: %v %v", opened, err)
	}
	if opened.GetIncarnationUid() != string(f.pod.UID) {
		t.Fatalf("first open did not bind current incarnation: %v", opened)
	}
	if len(opened.GetNativeFrames()) != 1 || string(opened.GetNativeFrames()[0].GetPayload()) != `{"id":"1","result":{}}` {
		t.Fatalf("Server changed execution evidence: %v", opened.GetNativeFrames())
	}
	unfenced := &executorpb.ExecutionScope{Destination: &identitypb.EnvironmentDestination{
		Target: &identitypb.EnvironmentTarget{Uid: string(f.environment.UID)},
	}, Attribution: &executorpb.ExecutionScope_SessionId{SessionId: "test-runner-exec-session"}}
	resumedID := opened.GetExecutionSessionId()
	resume, err := executorpb.NewExecutorClient(publicConn).OpenSession(execCtx, &executorpb.OpenSessionRequest{Scope: unfenced, ResumeSessionId: &resumedID, RequestId: "unfenced-resume"})
	if err == nil {
		_, err = resume.Recv()
	}
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unfenced resume = %v", err)
	}
	_, err = executorpb.NewExecutorClient(publicConn).StartProcess(execCtx, &executorpb.StartProcessRequest{Scope: unfenced, ExecutionSessionId: resumedID, RequestId: "unfenced-start"})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unfenced unary = %v", err)
	}
	quiescing := f.environment.DeepCopy()
	quiescing.Status.OperatingMode = environmentapi.OperatingModeSuspended
	quiescing.Status.StopStage = observedstate.StopStageQuiescing
	if err := f.rows.WriteStatus(t.Context(), quiescing); err != nil {
		t.Fatal(err)
	}
	started, err := executorpb.NewExecutorClient(publicConn).StartProcess(execCtx, &executorpb.StartProcessRequest{
		Scope: &executorpb.ExecutionScope{
			Destination: &identitypb.EnvironmentDestination{
				Target: &identitypb.EnvironmentTarget{Uid: string(f.environment.UID)},
			},
			ExpectedIncarnationUid: string(f.pod.UID), Attribution: &executorpb.ExecutionScope_SessionId{SessionId: "test-runner-exec-session"},
		},
		ExecutionSessionId: opened.GetExecutionSessionId(), RequestId: "start-after-quiesce", ProcessId: "proc-1",
	})
	if err != nil || started.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("existing-session unary call during quiescing = %v, %v", started, err)
	}
	stopExec()
}

func TestRemovingOldConnectionKeepsItsSuccessor(t *testing.T) {
	identity := &identitypb.EnvironmentTarget{Namespace: "test", Name: "box", Uid: "environment-uid"}
	connections := newConnections()
	old := &forwarding.Connection{Destination: forwarding.Destination{Identity: identity}, Ended: make(chan struct{})}
	successor := &forwarding.Connection{Destination: forwarding.Destination{Identity: identity}, Ended: make(chan struct{})}
	connections.accept(old)
	connections.accept(successor)
	connections.remove(old, forwarding.ErrSuperseded)
	if current, err := connections.holder(identity.Uid); err != nil || current != successor {
		t.Fatalf("removing an old observer removed its successor: %v, %+v", err, current)
	}
}

type echoForwardExecutor struct {
	executorpb.UnimplementedExecutorServer
}

func (*echoForwardExecutor) OpenSession(request *executorpb.OpenSessionRequest, stream grpc.ServerStreamingServer[executorpb.OpenSessionResponse]) error {
	md, _ := metadata.FromIncomingContext(stream.Context())
	if len(md.Get("agentplane-environment-runtime-boot-id")) != 1 || len(md.Get("agentplane-environment-uid")) != 1 ||
		len(md.Get("agentplane-incarnation-uid")) != 1 {
		return status.Error(codes.PermissionDenied, "missing executor fence")
	}
	if request.GetScope().GetExpectedIncarnationUid() != md.Get("agentplane-incarnation-uid")[0] {
		return status.Error(codes.FailedPrecondition, "request did not carry verified Runtime incarnation")
	}
	if err := stream.Send(&executorpb.OpenSessionResponse{
		Status:             &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED},
		ExecutionSessionId: "forwarded-session",
		NativeFrames:       []*executorpb.ExecutionNativeFrame{{Direction: "inbound", Payload: []byte(`{"id":"1","result":{}}`)}},
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (*echoForwardExecutor) StartProcess(ctx context.Context, request *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get("agentplane-environment-runtime-boot-id")) != 1 || len(md.Get("agentplane-environment-uid")) != 1 ||
		len(md.Get("agentplane-incarnation-uid")) != 1 {
		return nil, status.Error(codes.PermissionDenied, "missing executor fence")
	}
	return &executorpb.StartProcessResponse{
		Status:    &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED},
		ProcessId: request.GetProcessId(),
	}, nil
}

func TestRuntimeCertificateCannotFollowReplacementCredentials(t *testing.T) {
	f := newEnvironmentFixture(t)
	g := f.newServer(t)
	destination, err := g.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.validateRuntimeDestination(t.Context(), destination); err != nil {
		t.Fatal(err)
	}
	pod := f.pod.DeepCopy()
	pod.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey] = "test-replacement-credential"
	if _, err := api.Clientset.CoreV1().Pods(f.namespace).Update(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.validateRuntimeDestination(t.Context(), destination); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("old certificate followed replacement: %v", err)
	}
	newURI, err := workloadid.ID{Namespace: f.namespace, Name: f.environment.Name, CredentialID: "test-replacement-credential"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	destination.PeerURI = newURI
	if err := g.validateRuntimeDestination(t.Context(), destination); err != nil {
		t.Fatalf("current credential was rejected: %v", err)
	}
}

// reconnectingRuntime replaces its boot after the first observation ends without changing Pod identity.
type reconnectingRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	environmentUID string
	incarnationUID string
	observations   atomic.Int32
	disconnect     chan struct{}
}

func (r *reconnectingRuntime) WatchState(request *environmentruntimepb.WatchStateRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	if request.GetEnvironmentUid() != r.environmentUID || request.GetIncarnationUid() != r.incarnationUID ||
		request.GetObserveOnly() {
		return status.Error(codes.FailedPrecondition, "invalid Runtime observation fence")
	}
	observation := r.observations.Add(1)
	if err := stream.Send(&environmentruntimepb.WatchStateResponse{
		EnvironmentUid: request.EnvironmentUid, IncarnationUid: request.IncarnationUid,
		EnvironmentRuntimeBootId: fmt.Sprintf("boot-%d", observation),
		Facts:                    &environmentruntimestatepb.EnvironmentRuntimeFacts{},
	}); err != nil {
		return err
	}
	if observation == 1 {
		select {
		case <-r.disconnect:
			return status.Error(codes.Unavailable, "runtime restarted")
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (r *reconnectingRuntime) GetStatus(ctx context.Context, _ *sessionpb.GetStatusRequest) (*sessionpb.GetStatusResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if got := md.Get("agentplane-environment-uid"); len(got) != 1 || got[0] != r.environmentUID {
		return nil, status.Error(codes.FailedPrecondition, "stale Runtime Environment")
	}
	if got := md.Get("agentplane-incarnation-uid"); len(got) != 1 || got[0] != r.incarnationUID {
		return nil, status.Error(codes.FailedPrecondition, "stale Runtime incarnation")
	}
	if got := md.Get("agentplane-environment-runtime-boot-id"); len(got) != 1 || got[0] != fmt.Sprintf("boot-%d", r.observations.Load()) {
		return nil, status.Error(codes.Unavailable, "stale Runtime boot metadata")
	}
	return &sessionpb.GetStatusResponse{}, nil
}

func TestRuntimeObserverReconnectsBeforeNextDiscoveryAndFencesOldBoot(t *testing.T) {
	f := newEnvironmentFixture(t)
	pod := f.pod.DeepCopy()
	pod.Status.PodIP = "127.0.0.1"
	if _, err := api.Clientset.CoreV1().Pods(f.namespace).UpdateStatus(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	g := f.newServer(t)
	g.config.RunnerSecurity = peertls.Security{Mode: peertls.Insecure}
	// The only discovery event: transport loss must trigger its own retry.
	g.RuntimeDiscoveryHandler().OnAdd(f.pod, true)
	listener, err := net.Listen("tcp", "127.0.0.1:9090")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	runtime := &reconnectingRuntime{
		environmentUID: string(f.environment.UID), incarnationUID: string(f.pod.UID), disconnect: make(chan struct{}),
	}
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, runtime)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	go func() { finished <- g.RunRuntimeObservers(ctx) }()
	defer func() {
		cancel()
		<-finished
	}()
	first := awaitConnection(t, g, string(f.environment.UID), "boot-1", ctx.Done())
	close(runtime.disconnect)
	second := awaitConnection(t, g, string(f.environment.UID), "boot-2", ctx.Done())
	if second.PodUID != first.PodUID {
		t.Fatalf("reconnect changed incarnation: first=%+v second=%+v", first, second)
	}
	g.connections.remove(first, forwarding.ErrSuperseded)
	if _, err := second.Runtime.GetStatus(ctx, &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("replacement Runtime did not serve calls: %v", err)
	}
	stale := grpcserver.NewClient(t, second.Target, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithNoProxy())
	oldCtx := metadata.NewOutgoingContext(ctx, metadata.Pairs(
		"agentplane-environment-uid", first.Identity.Uid, "agentplane-incarnation-uid", first.PodUID,
		"agentplane-environment-runtime-boot-id", first.BootID,
	))
	if _, err := environmentruntimepb.NewEnvironmentRuntimeClient(stale).GetStatus(oldCtx, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("old boot remained usable after reconnect: %v", err)
	}
}

func TestRuntimeObserverKeepsUnchangedDestinationOnEnvironmentUpdate(t *testing.T) {
	f := newEnvironmentFixture(t)
	g := f.newServer(t)
	destination, err := g.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	// A status update causes another read of the same identity into a new protobuf value.
	updated := f.environment.DeepCopy()
	updated.Status.OperatingMode = environmentapi.OperatingModeSuspended
	updated.Status.StopStage = observedstate.StopStageQuiescing
	if err := f.rows.WriteStatus(t.Context(), updated); err != nil {
		t.Fatal(err)
	}
	oldDone := make(chan struct{})
	cancelled := false
	active := map[string]runtimeObserver{
		f.environment.Name: {destination: destination, cancel: func() { cancelled = true }, done: oldDone},
	}
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	if err := g.reconcileObserver(ctx, f.environment.Name, active, &workers); err != nil {
		t.Fatal(err)
	}
	if cancelled || active[f.environment.Name].done != oldDone {
		t.Fatal("an unchanged destination replaced the live runtime observer")
	}
}

func TestReconcileWaitsForCanceledObserverBeforeStartingSuccessor(t *testing.T) {
	f := newEnvironmentFixture(t)
	g := f.newServer(t)
	oldDestination, err := g.runtimeDestination(t.Context(), f.environment)
	if err != nil {
		t.Fatal(err)
	}
	updatedPod := f.pod.DeepCopy()
	updatedPod.Status.PodIP = "192.0.2.21"
	if _, err := api.Clientset.CoreV1().Pods(f.namespace).UpdateStatus(t.Context(), updatedPod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	cancelRequested := make(chan struct{})
	oldDone := make(chan struct{})
	active := map[string]runtimeObserver{
		f.environment.Name: {
			destination: oldDestination,
			cancel:      func() { close(cancelRequested) },
			done:        oldDone,
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	var workers sync.WaitGroup
	defer func() {
		cancel()
		workers.Wait()
	}()
	reconciled := make(chan error, 1)
	go func() { reconciled <- g.reconcileObserver(ctx, f.environment.Name, active, &workers) }()
	channeltest.ClosedWithin(t, time.Second, cancelRequested, "old observer cancellation")
	select {
	case err := <-reconciled:
		t.Fatalf("reconcile started its successor before the old observer stopped: %v", err)
	default:
	}
	if active[f.environment.Name].done != oldDone {
		t.Fatal("reconcile replaced the active observer before it stopped")
	}
	close(oldDone)
	select {
	case err := <-reconciled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("reconcile did not start a successor after the old observer stopped")
	}
	if active[f.environment.Name].destination.Target == oldDestination.Target {
		t.Fatal("successor kept the old Runtime destination")
	}
}

func TestRuntimeDiscoveryEnqueuesTheEnvironmentAnEventConcerns(t *testing.T) {
	g := &Server{observerQueue: workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[observerKey]())}
	defer g.observerQueue.ShutDown()
	handler := g.RuntimeDiscoveryHandler()
	labelled := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "test-runner-pod", Labels: map[string]string{reference.EnvironmentUIDLabel: "test-pod-box"}}}
	handler.OnUpdate(labelled, labelled)
	handler.OnAdd(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "test-unlabelled-pod"}}, false)
	handler.OnDelete(toolscache.DeletedFinalStateUnknown{Obj: &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "test-deleted-pod", Labels: map[string]string{reference.EnvironmentUIDLabel: "test-deleted-box"}}}})
	queued := make(map[string]struct{})
	for g.observerQueue.Len() > 0 {
		name, _ := g.observerQueue.Get()
		queued[name.uid] = struct{}{}
		g.observerQueue.Done(name)
	}
	if !maps.Equal(queued, map[string]struct{}{"test-pod-box": {}, "test-deleted-box": {}}) {
		t.Fatalf("queued Environments = %v", queued)
	}
}

// heartbeatingRuntime reports its state every few milliseconds, far faster than any production runtime.
type heartbeatingRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	heartbeats atomic.Int32
}

func (r *heartbeatingRuntime) WatchState(request *environmentruntimepb.WatchStateRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := stream.Send(&environmentruntimepb.WatchStateResponse{
			EnvironmentUid: request.EnvironmentUid, IncarnationUid: request.IncarnationUid,
			EnvironmentRuntimeBootId: "test-heartbeating-boot", Facts: &environmentruntimestatepb.EnvironmentRuntimeFacts{},
		}); err != nil {
			return err
		}
		r.heartbeats.Add(1)
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-ticker.C:
		}
	}
}

// countingTransport counts the requests made through it.
type countingTransport struct {
	next     http.RoundTripper
	requests *atomic.Int32
}

func (t countingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.requests.Add(1)
	return t.next.RoundTrip(request)
}

// Heartbeats read Pods from the inventory cache and the Environment from its row, never from the API server.
func TestRuntimeHeartbeatsMakeNoAPIServerRequests(t *testing.T) {
	f := newEnvironmentFixture(t)
	pod := f.pod.DeepCopy()
	pod.Status.PodIP = "127.0.0.1"
	if _, err := api.Clientset.CoreV1().Pods(f.namespace).UpdateStatus(t.Context(), pod, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	counted := rest.CopyConfig(api.Config)
	counted.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return countingTransport{next: next, requests: &requests}
	})
	inventory, err := ctrlcache.New(counted, ctrlcache.Options{Scheme: testscheme.New(t), DefaultNamespaces: map[string]ctrlcache.Config{f.namespace: {}}})
	if err != nil {
		t.Fatal(err)
	}
	health := watchhealth.New()
	g := f.newServerReading(t, inventory, health)
	g.config.RunnerSecurity = peertls.Security{Mode: peertls.Insecure}
	informer, err := inventory.GetInformer(t.Context(), &corev1.Pod{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := informer.AddEventHandler(g.RuntimeDiscoveryHandler()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cacheDone := make(chan error, 1)
	go func() { cacheDone <- inventory.Start(ctx) }()
	following := make(chan error, 1)
	go func() { following <- g.FollowEnvironmentRows(ctx, f.rows) }()
	if !inventory.WaitForCacheSync(ctx) {
		t.Fatal("cache did not sync")
	}
	health.MarkSynced()
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(environmentapi.EnvironmentRuntimeServicePort)))
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	runtime := &heartbeatingRuntime{}
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, runtime)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	finished := make(chan error, 1)
	go func() { finished <- g.RunRuntimeObservers(ctx) }()
	defer func() {
		cancel()
		<-finished
		<-cacheDone
		<-following
	}()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	awaitHeartbeats := func(count int32) {
		t.Helper()
		for runtime.heartbeats.Load() < count {
			select {
			case <-ctx.Done():
				t.Fatalf("runtime sent %d of %d heartbeats: %v", runtime.heartbeats.Load(), count, ctx.Err())
			case <-poll.C:
			}
		}
	}
	awaitConnection(t, g, string(f.environment.UID), "test-heartbeating-boot", ctx.Done())
	baseline := requests.Load()
	awaitHeartbeats(runtime.heartbeats.Load() + 50)
	if added := requests.Load() - baseline; added != 0 {
		t.Fatalf("50 runtime heartbeats made %d API server requests", added)
	}
}

// incarnationRuntime is one Environment's Runtime at every incarnation, reporting a boot named after the incarnation.
type incarnationRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	environmentUID string
}

func (r *incarnationRuntime) WatchState(request *environmentruntimepb.WatchStateRequest, stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse]) error {
	if request.GetEnvironmentUid() != r.environmentUID || request.GetObserveOnly() {
		return status.Error(codes.FailedPrecondition, "invalid Runtime observation fence")
	}
	if err := stream.Send(&environmentruntimepb.WatchStateResponse{
		EnvironmentUid: request.EnvironmentUid, IncarnationUid: request.IncarnationUid,
		EnvironmentRuntimeBootId: "test-boot-" + request.IncarnationUid, Facts: &environmentruntimestatepb.EnvironmentRuntimeFacts{},
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

// TestRuntimeObserversFollowEnvironmentRows runs no Environment informer: the recorded row starts the observer, and a new
// incarnation whose notice was lost replaces it once the listener reconnects. The Runtime answers once per
// observation, so no heartbeat can start the second observer.
func TestRuntimeObserversFollowEnvironmentRows(t *testing.T) {
	f := newEnvironmentFixture(t)
	pods := api.Clientset.CoreV1().Pods(f.namespace)
	serveLocally := func(pod *corev1.Pod) *corev1.Pod {
		t.Helper()
		pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "127.0.0.1", Conditions: []corev1.PodCondition{{
			Type: corev1.PodReady, Status: corev1.ConditionTrue,
		}}}
		served, err := pods.UpdateStatus(t.Context(), pod, metav1.UpdateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return served
	}
	serveLocally(f.pod.DeepCopy())
	g := f.newServer(t)
	g.config.RunnerSecurity = peertls.Security{Mode: peertls.Insecure}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(environmentapi.EnvironmentRuntimeServicePort)))
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, &incarnationRuntime{environmentUID: string(f.environment.UID)})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	following := make(chan error, 1)
	go func() { following <- g.FollowEnvironmentRows(ctx, f.rows) }()
	observing := make(chan error, 1)
	go func() { observing <- g.RunRuntimeObservers(ctx) }()
	defer func() {
		cancel()
		<-following
		<-observing
	}()
	awaitConnection(t, g, string(f.environment.UID), "test-boot-"+string(f.pod.UID), ctx.Done())

	replacement := f.pod.DeepCopy()
	replacement.ObjectMeta = metav1.ObjectMeta{
		Name: "test-runner-pod-b", Namespace: f.namespace, Labels: f.pod.Labels, OwnerReferences: f.pod.OwnerReferences,
	}
	replacement.Status = corev1.PodStatus{}
	if replacement, err = pods.Create(ctx, replacement, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement = serveLocally(replacement)
	environment := f.environment.DeepCopy()
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: replacement.Name, UID: string(replacement.UID)}
	recordstoretesting.ChangeWithLostNotice(t, f.db, environment)
	awaitConnection(t, g, string(f.environment.UID), "test-boot-"+string(replacement.UID), ctx.Done())
}
