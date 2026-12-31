package coordinator

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	environmentruntimetransporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpc_health_v1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func TestForwardRuntimeServesHealthAndFencesStateAndDirectCalls(t *testing.T) {
	for _, mode := range []environmentruntimetransport.SecurityMode{environmentruntimetransport.MutualTLS, environmentruntimetransport.Insecure} {
		t.Run(string(mode), func(t *testing.T) {
			testRuntimeHealthAndFencing(t, mode)
		})
	}
}

func testRuntimeHealthAndFencing(t *testing.T, mode environmentruntimetransport.SecurityMode) {
	t.Helper()
	_, peers := startControl(t, lifecycleConfig(t, t.TempDir(), "/bin/false"), mode)
	conn := peers.dial(t, environmentruntimetransport.RuntimeProxyURI)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	health, err := grpc_health_v1.NewHealthClient(conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
	if err != nil || health.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
		t.Fatalf("pre-watch health = %v, error %v; want SERVING", health, err)
	}

	peers.bind(t, "environment-uid", "pod-uid-1")
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if first.GetEnvironmentRuntimeBootId() == "" || first.GetEnvironmentUid() != "environment-uid" || first.GetIncarnationUid() != "pod-uid-1" || first.GetFacts() == nil {
		t.Fatalf("first WatchState response has invalid identity or facts: %v", first)
	}

	callContext := func(incarnation, bootID string) context.Context {
		return fencedContext(ctx, "environment-uid", incarnation, bootID)
	}
	statusClient := environmentruntimepb.NewEnvironmentRuntimeClient(conn)
	hostClient := harnesshostpb.NewHarnessHostClient(conn)
	current := callContext("pod-uid-1", first.GetEnvironmentRuntimeBootId())
	if _, err := statusClient.GetStatus(current, &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("current GetStatus = %v", err)
	}
	if _, err := statusClient.GetStatus(current, &sessionpb.GetStatusRequest{EnvironmentUid: "environment-uid"}); err != nil {
		t.Fatalf("GetStatus routed to this Environment = %v", err)
	}
	if _, err := statusClient.GetStatus(current, &sessionpb.GetStatusRequest{EnvironmentUid: "other-environment"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("GetStatus routed to another Environment = %v, want PermissionDenied", err)
	}
	routedWatch, err := hostClient.WatchSessions(current, &harnesshostpb.WatchSessionsRequest{EnvironmentUid: "other-environment"})
	if err == nil {
		_, err = routedWatch.Recv()
	}
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("WatchSessions routed to another Environment = %v, want PermissionDenied", err)
	}
	for _, stale := range []context.Context{callContext("old-pod", first.GetEnvironmentRuntimeBootId()), callContext("pod-uid-1", "old-boot")} {
		if _, err := statusClient.GetStatus(stale, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
			t.Fatalf("stale GetStatus = %v", err)
		}
	}
	if _, err := statusClient.GetStatus(ctx, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("GetStatus without fencing metadata = %v, want Unauthenticated", err)
	}
	if _, err := statusClient.GetStatus(callContext("pod-uid-1", "old-runner-boot"), &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("GetStatus for old Environment Runtime boot = %v, want Unavailable", err)
	}
	if _, err := hostClient.SubmitInput(callContext("pod-uid-1", "old-runner-boot"), &harnesshostpb.SubmitInputRequest{
		Guard: initialGuard(), SessionId: "not-created", CommandId: "stale-boot-input", Text: "must not be admitted",
	}); status.Code(err) != codes.Unavailable {
		t.Fatalf("SubmitInput for old Environment Runtime boot = %v, want retryable rejection before admission", err)
	}
	currentStatus, err := statusClient.GetStatus(callContext("pod-uid-1", first.GetEnvironmentRuntimeBootId()), &sessionpb.GetStatusRequest{})
	if err != nil {
		t.Fatalf("current-epoch GetStatus: %v", err)
	}
	if currentStatus.GetEnvironmentRuntimeBootId() != first.GetEnvironmentRuntimeBootId() {
		t.Fatalf("GetStatus boot ID = %q, WatchState boot ID = %q", currentStatus.GetEnvironmentRuntimeBootId(), first.GetEnvironmentRuntimeBootId())
	}
	newWatch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := newWatch.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if second.GetIncarnationUid() != "pod-uid-1" || second.GetEnvironmentRuntimeBootId() != first.GetEnvironmentRuntimeBootId() {
		t.Fatalf("successor WatchState response = %v", second)
	}
	if _, err := statusClient.GetStatus(callContext("pod-uid-1", second.GetEnvironmentRuntimeBootId()), &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("independent watcher changed call authorization: %v", err)
	}
	staleExecution, err := executorpb.NewExecutorClient(conn).OpenSession(
		callContext("pod-uid-1", first.GetEnvironmentRuntimeBootId()),
		&executorpb.OpenSessionRequest{
			Scope: &executorpb.ExecutionScope{
				Destination: &identitypb.EnvironmentDestination{
					Target: &identitypb.EnvironmentTarget{Uid: "environment-uid"},
				},
				ExpectedIncarnationUid: "pod-uid-2", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: "sampler-session"},
			},
			RequestId: "stale-open-session",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := staleExecution.Recv(); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("OpenSession for a stale incarnation = %v, want FailedPrecondition", err)
	}
}

func TestRuntimeRejectsMismatchedControlCertificate(t *testing.T) {
	ca := environmentruntimetransporttesting.NewCA(t)
	for _, tc := range []struct {
		name, uri   string
		workloadAPI bool
	}{
		{"another Environment", "spiffe://agentplane/other/another/credential-id", false},
		{"rotated file credential", "spiffe://agentplane/test/environment/replaced", false},
		{"rotated Workload API credential", "spiffe://agentplane/test/environment/replaced", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := lifecycleConfig(t, t.TempDir(), "/bin/false").Config
			material := ca.Issue(t, tc.uri)
			if tc.workloadAPI {
				api := environmentruntimetransporttesting.NewWorkloadAPI(t, material, tc.uri)
				config.Control.Security = &peertlsconfig.Security{Transport: &peertlsconfig.Security_Mtls{
					Mtls: &peertlsconfig.TLS{WorkloadApiSocket: proto.String(api.Endpoint)},
				}}
			} else {
				config.Control.Security = mtlsSecurity(material)
			}
			if _, err := New(config); err == nil || !strings.Contains(err.Error(), "control certificate does not match the launch") {
				t.Fatalf("expected a control credential mismatch, got %v", err)
			}
		})
	}
}

func TestForwardRuntimeRetriesSameAdmissionAfterLostReplyAndWatchCancellation(t *testing.T) {
	workspace := t.TempDir()
	_, peers := startControl(t, lifecycleConfig(t, workspace, "/bin/false"), environmentruntimetransport.MutualTLS)
	var cancelFirst context.CancelFunc
	var firstCursor uint64
	dropFirstReply := true
	delayed, release := make(chan struct{}), make(chan struct{})
	unaryInterceptor := func(
		callCtx context.Context,
		method string,
		request, response any,
		connection *grpc.ClientConn,
		invoke grpc.UnaryInvoker,
		options ...grpc.CallOption,
	) error {
		if input, ok := request.(*harnesshostpb.SubmitInputRequest); ok && input.CommandId == "late" {
			close(delayed)
			select {
			case <-release:
			case <-callCtx.Done():
				return callCtx.Err()
			}
		}
		err := invoke(callCtx, method, request, response, connection, options...)
		if method == harnesshostpb.HarnessHost_SubmitInput_FullMethodName && err == nil && dropFirstReply {
			dropFirstReply = false
			firstCursor = response.(*harnesshostpb.SubmitInputResponse).GetAdmission().GetCursor()
			cancelFirst()
			return status.Error(codes.Unavailable, "simulated lost Session admission reply")
		}
		return err
	}
	conn := peers.dial(t, environmentruntimetransport.RuntimeProxyURI, grpc.WithUnaryInterceptor(unaryInterceptor))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client := environmentruntimepb.NewEnvironmentRuntimeClient(conn)
	hostClient := harnesshostpb.NewHarnessHostClient(conn)
	watchCtx, cancelWatch := context.WithCancel(ctx)
	peers.bind(t, "environment-uid", "pod-uid")
	watch, err := client.WatchState(watchCtx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid",
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil {
		t.Fatal(err)
	}
	callContext := func(parent context.Context, bootID string) context.Context {
		return fencedContext(parent, "environment-uid", "pod-uid", bootID)
	}
	if _, err := hostClient.CreateSession(callContext(ctx, first.GetEnvironmentRuntimeBootId()), openLifecycleSession("session-1", filepath.Join(workspace, "project"))); err != nil {
		t.Fatal(err)
	}
	submitCtx, cancelSubmit := context.WithCancel(ctx)
	cancelFirst = cancelSubmit
	if _, err := hostClient.SubmitInput(callContext(submitCtx, first.GetEnvironmentRuntimeBootId()), &harnesshostpb.SubmitInputRequest{
		Guard: initialGuard(), SessionId: "session-1", CommandId: "same-command", Text: "hello",
	}); status.Code(err) != codes.Unavailable {
		t.Fatalf("first direct SubmitInput error = %v, want the simulated lost reply", err)
	}
	if submitCtx.Err() != context.Canceled {
		t.Fatalf("first SubmitInput context error = %v, want cancellation after admission", submitCtx.Err())
	}
	cancelSubmit()
	if firstCursor == 0 {
		t.Fatal("lost reply did not carry a durable admission cursor")
	}
	cancelWatch()
	var watchErr error
	for {
		_, watchErr = watch.Recv()
		if watchErr != nil {
			break
		}
	}
	if status.Code(watchErr) != codes.Canceled {
		t.Fatalf("Gateway watch cancellation = %v, want Canceled", watchErr)
	}
	if _, err := client.GetStatus(callContext(ctx, first.GetEnvironmentRuntimeBootId()), &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("GetStatus after canceled WatchState: %v", err)
	}
	retry, err := hostClient.SubmitInput(callContext(ctx, first.GetEnvironmentRuntimeBootId()), &harnesshostpb.SubmitInputRequest{
		Guard: initialGuard(), SessionId: "session-1", CommandId: "same-command", Text: "hello",
	})
	if err != nil {
		t.Fatalf("retry with the admitted command ID after observer loss: %v", err)
	}
	if retry.GetAdmission().GetCursor() != firstCursor {
		t.Fatalf("retry cursor=%d, want original %d", retry.GetAdmission().GetCursor(), firstCursor)
	}
	next, err := hostClient.SubmitInput(callContext(ctx, first.GetEnvironmentRuntimeBootId()), &harnesshostpb.SubmitInputRequest{
		Guard: initialGuard(), SessionId: "session-1", CommandId: "next-command", Text: "world",
	})
	if err != nil {
		t.Fatalf("next input after observer loss: %v", err)
	}
	if next.GetAdmission().GetCursor() <= firstCursor {
		t.Fatalf("next input cursor=%d, want greater than retained cursor %d", next.GetAdmission().GetCursor(), firstCursor)
	}

	// Pause a request already issued by the caller until retirement has
	// committed. Its Runtime incarnation is still valid; placement is not.
	bound := callContext(ctx, first.GetEnvironmentRuntimeBootId())
	guard := &harnesshostpb.DeliveryGuard{EnvironmentUid: "environment-uid", PlacementGeneration: 1}
	late := make(chan error, 1)
	go func() {
		_, err := hostClient.SubmitInput(bound, &harnesshostpb.SubmitInputRequest{
			SessionId: "session-1", CommandId: "late", Text: "stale", Guard: guard,
		})
		late <- err
	}()
	select {
	case <-delayed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := hostClient.FenceSession(bound, &harnesshostpb.FenceSessionRequest{SessionId: "session-1", Guard: guard}); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-late; status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("admission crossing a completed fence: %v", err)
	}
}

func TestForwardRuntimeRejectsUnconfiguredExecutionSession(t *testing.T) {
	_, peers := startControl(t, lifecycleConfig(t, t.TempDir(), "/bin/false"), environmentruntimetransport.MutualTLS)
	conn := peers.dial(t, environmentruntimetransport.RuntimeProxyURI)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	peers.bind(t, "environment-uid", "pod-uid")
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid",
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil {
		t.Fatal(err)
	}
	callContext := fencedContext(ctx, "environment-uid", "pod-uid", first.GetEnvironmentRuntimeBootId())
	executorClient := executorpb.NewExecutorClient(conn)
	refused, err := executorClient.OpenSession(callContext, &executorpb.OpenSessionRequest{
		Scope: &executorpb.ExecutionScope{
			Destination: &identitypb.EnvironmentDestination{
				Target: &identitypb.EnvironmentTarget{Uid: "environment-uid"},
			},
			ExpectedIncarnationUid: "pod-uid", Attribution: &executorpb.ExecutionScope_SessionId{SessionId: "session-1"},
		},
		RequestId: "open-unconfigured-session",
	})
	if err != nil {
		t.Fatal(err)
	}
	response, err := refused.Recv()
	if err != nil || response.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_REJECTED {
		t.Fatalf("unconfigured execution session response = %v, %v; want rejected outcome", response, err)
	}
	if _, err := refused.Recv(); err != io.EOF {
		t.Fatalf("rejected execution session stream ended with %v, want EOF", err)
	}
}

type burstExecutor struct {
	executorpb.UnimplementedExecutorServer
	sent chan error
}

func (s *burstExecutor) OpenSession(_ *executorpb.OpenSessionRequest, stream executorpb.Executor_OpenSessionServer) error {
	if err := stream.Send(&executorpb.OpenSessionResponse{Status: &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED}, ExecutionSessionId: "native-session"}); err != nil {
		return err
	}
	for i := range 12 {
		payload := []byte(fmt.Sprintf(`{"method":"codex/event","params":{"index":%d,"data":%q}}`, i, strings.Repeat("x", 600_000)))
		if err := stream.Send(&executorpb.OpenSessionResponse{NativeFrames: []*executorpb.ExecutionNativeFrame{{Direction: "notification", Payload: payload}}}); err != nil {
			select {
			case s.sent <- err:
			default:
			}
			return err
		}
	}
	s.sent <- nil
	<-stream.Context().Done()
	return nil
}

func TestForwardRuntimeBackpressuresExecutorOutputBurst(t *testing.T) {
	const burst = 12
	const notificationData = 600_000
	backend := &burstExecutor{sent: make(chan error, 1)}
	address := startExecutorTestGRPC(t, backend)
	r := newExecutionRuntime(t, address, nil)
	client := startDirectExecutionTestClient(t, r, "pod-uid")
	stream, err := client.executor.OpenSession(client.callCtx, &executorpb.OpenSessionRequest{Scope: client.scope("session-1"), RequestId: "open-notification-session"})
	if err != nil {
		t.Fatal(err)
	}
	opened, err := stream.Recv()
	if err != nil || opened.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("execution session readiness = %v, %v", opened, err)
	}
	var transferred int
	for i := range burst {
		response, err := stream.Recv()
		if err != nil {
			t.Fatalf("receive notification %d: %v", i, err)
		}
		if len(response.GetNativeFrames()) != 1 {
			t.Fatalf("notification response %d = %v", i, response)
		}
		frame := response.GetNativeFrames()[0]
		want := []byte(fmt.Sprintf(`{"method":"codex/event","params":{"index":%d,"data":%q}}`, i, strings.Repeat("x", notificationData)))
		if frame.GetDirection() != "notification" || string(frame.GetPayload()) != string(want) {
			t.Fatalf("notification %d changed: direction=%q payload bytes=%d", i, frame.GetDirection(), len(frame.GetPayload()))
		}
		transferred += len(frame.GetPayload())
	}
	select {
	case err := <-backend.sent:
		if err != nil {
			t.Fatalf("executor produced notifications: %v", err)
		}
	case <-client.ctx.Done():
		t.Fatal("executor notification stream did not finish")
	}
	const maxNativeFrameBytes = 1 << 20
	if transferred <= 2*maxNativeFrameBytes {
		t.Fatalf("native evidence transferred %d bytes, want more than %d", transferred, 2*maxNativeFrameBytes)
	}
}

func TestControllerBindsRuntimeForIndependentAuthenticatedProxyReplicas(t *testing.T) {
	_, peers := startControl(t, lifecycleConfig(t, t.TempDir(), "/bin/false"), environmentruntimetransport.MutualTLS)
	controllerConn := peers.dial(t, environmentruntimetransport.ControlPlaneObserverURI)
	controller := environmentruntimepb.NewEnvironmentRuntimeClient(controllerConn)
	gateway := environmentruntimepb.NewEnvironmentRuntimeClient(peers.dial(t, environmentruntimetransport.RuntimeProxyURI))
	gatewayB := environmentruntimepb.NewEnvironmentRuntimeClient(peers.dial(t, environmentruntimetransport.RuntimeProxyURI))
	ctx, cancel := context.WithTimeout(t.Context(), lifecycleTestTimeout)
	defer cancel()
	passiveCtx, cancelPassive := context.WithCancel(ctx)
	defer cancelPassive()
	passiveRequest := &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid", ObserveOnly: true,
	}
	// Gateway replicas cannot choose the workload UID before the Controller binds it.
	for _, client := range []environmentruntimepb.EnvironmentRuntimeClient{gateway, gatewayB} {
		stream, err := client.WatchState(ctx, &environmentruntimepb.WatchStateRequest{EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid"})
		if err == nil {
			_, err = stream.Recv()
		}
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("Gateway established incarnation before Controller: %v", err)
		}
	}
	passive, err := controller.WatchState(passiveCtx, passiveRequest)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := passive.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if initial.GetFacts() == nil || initial.GetEnvironmentRuntimeBootId() == "" || initial.GetIncarnationUid() != "pod-uid" {
		t.Fatalf("passive snapshot = %v", initial)
	}
	gatewayWatchCtx, cancelGatewayWatch := context.WithCancel(ctx)
	defer cancelGatewayWatch()
	watchA, err := gateway.WatchState(gatewayWatchCtx, &environmentruntimepb.WatchStateRequest{EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid"})
	if err != nil {
		t.Fatal(err)
	}
	snapshotA, err := watchA.Recv()
	if err != nil {
		t.Fatal(err)
	}
	watchB, err := gatewayB.WatchState(ctx, &environmentruntimepb.WatchStateRequest{EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid"})
	if err != nil {
		t.Fatal(err)
	}
	snapshotB, err := watchB.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if snapshotA.GetEnvironmentRuntimeBootId() != initial.GetEnvironmentRuntimeBootId() || snapshotB.GetEnvironmentRuntimeBootId() != initial.GetEnvironmentRuntimeBootId() {
		t.Fatalf("independent Gateway snapshots: %v, %v", snapshotA, snapshotB)
	}
	call := func(uid, incarnation, boot string) context.Context { return fencedContext(ctx, uid, incarnation, boot) }
	checkReplicas := func() {
		t.Helper()
		for _, client := range []environmentruntimepb.EnvironmentRuntimeClient{gateway, gatewayB} {
			if _, err := client.GetStatus(call("environment-uid", "pod-uid", initial.GetEnvironmentRuntimeBootId()), &sessionpb.GetStatusRequest{}); err != nil {
				t.Fatalf("current replica call: %v", err)
			}
			for _, stale := range []context.Context{call("environment-uid", "old-pod", initial.GetEnvironmentRuntimeBootId()), call("environment-uid", "pod-uid", "old-boot")} {
				if _, err := client.GetStatus(stale, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
					t.Fatalf("stale replica call admitted: %v", err)
				}
			}
			if _, err := client.GetStatus(call("old-environment", "pod-uid", initial.GetEnvironmentRuntimeBootId()), &sessionpb.GetStatusRequest{}); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("foreign Environment call admitted: %v", err)
			}
		}
	}
	checkReplicas()
	cancelGatewayWatch()
	if _, err := watchA.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("Gateway A watch cancellation: %v", err)
	}
	checkReplicas()
	callCtx := call("environment-uid", "pod-uid", initial.GetEnvironmentRuntimeBootId())
	for _, test := range []struct {
		name    string
		client  environmentruntimepb.EnvironmentRuntimeClient
		request *environmentruntimepb.WatchStateRequest
		code    codes.Code
	}{
		{name: "Gateway cannot observe passively", client: gateway, request: passiveRequest, code: codes.Unauthenticated},
		{name: "Controller cannot open Gateway watch", client: controller, request: &environmentruntimepb.WatchStateRequest{EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid"}, code: codes.Unauthenticated},
		{name: "foreign Environment", client: controller, request: &environmentruntimepb.WatchStateRequest{EnvironmentUid: "foreign", IncarnationUid: "pod-uid", ObserveOnly: true}, code: codes.PermissionDenied},
		{name: "missing Environment", client: controller, request: &environmentruntimepb.WatchStateRequest{IncarnationUid: "pod-uid", ObserveOnly: true}, code: codes.InvalidArgument},
		{name: "missing incarnation", client: controller, request: &environmentruntimepb.WatchStateRequest{EnvironmentUid: "environment-uid", ObserveOnly: true}, code: codes.InvalidArgument},
		{name: "Gateway cannot adopt old UID", client: gateway, request: &environmentruntimepb.WatchStateRequest{EnvironmentUid: "environment-uid", IncarnationUid: "old-pod"}, code: codes.FailedPrecondition},
		{name: "passive cannot replace incarnation", client: controller, request: &environmentruntimepb.WatchStateRequest{EnvironmentUid: "environment-uid", IncarnationUid: "replacement", ObserveOnly: true}, code: codes.FailedPrecondition},
	} {
		t.Run(test.name, func(t *testing.T) {
			stream, err := test.client.WatchState(ctx, test.request)
			if err == nil {
				_, err = stream.Recv()
			}
			if status.Code(err) != test.code {
				t.Fatalf("WatchState error = %v, want %s", err, test.code)
			}
		})
	}
	proxy := environmentruntimepb.NewEnvironmentRuntimeClient(peers.dial(t, environmentruntimetransport.RuntimeProxyURI))
	if _, err := proxy.GetStatus(callCtx, &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("role-specific Runtime proxy status: %v", err)
	}
	proxyWatch, err := proxy.WatchState(ctx, passiveRequest)
	if err == nil {
		_, err = proxyWatch.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Runtime proxy must not inherit Controller passive watch: %v", err)
	}
	unlisted := environmentruntimepb.NewEnvironmentRuntimeClient(peers.dial(t, environmentruntimetransport.SessionsURI))
	if _, err := unlisted.GetStatus(callCtx, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unavailable {
		t.Fatalf("Sessions bypassed the Runtime proxy TLS allowlist: %v", err)
	}
	if _, err := controller.GetStatus(callCtx, &sessionpb.GetStatusRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Controller GetStatus with valid Gateway metadata = %v", err)
	}
	if _, err := executorpb.NewExecutorClient(controllerConn).StartProcess(callCtx, &executorpb.StartProcessRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Controller Executor call with valid Gateway metadata = %v", err)
	}
	// Controller observation may overlap Gateway observation without owning its lifetime.
	second, err := controller.WatchState(ctx, passiveRequest)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot, err := second.Recv(); err != nil || snapshot.GetEnvironmentRuntimeBootId() != initial.GetEnvironmentRuntimeBootId() {
		t.Fatalf("concurrent passive snapshot = %v, error = %v", snapshot, err)
	}
	cancelPassive()
	if _, err := passive.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("canceled passive watch = %v", err)
	}
	checkReplicas()
	if _, err := gateway.GetStatus(callCtx, &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("Gateway call after passive cancellation: %v", err)
	}
}

func TestPassiveWatchAdoptsReplacementAfterRestoringSealedState(t *testing.T) {
	config := lifecycleConfig(t, t.TempDir(), "/bin/false")
	_, retained, closeBacking := openPersistentEnvironmentState(t, config.StateDir)
	if err := retained.AdoptIncarnation("old-pod"); err != nil {
		t.Fatal(err)
	}
	if err := retained.EnterLameduck(); err != nil {
		t.Fatal(err)
	}
	if err := closeBacking(); err != nil {
		t.Fatal(err)
	}
	config.HistoryIngress = &envconfig.Endpoint{Target: proto.String(startAcknowledgingHistory(t))}
	// Start a fresh Runtime without the fixture's ordinary initial Gateway adoption.
	// It must restore the seal and let the Controller name the replacement Pod.
	r, err := newTestRuntime(t, config.Config, nil, config.deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), lifecycleTestTimeout)
		defer cancel()
		if err := r.Close(ctx); err != nil {
			t.Errorf("close restored Runtime: %v", err)
		}
	})
	if err := r.startSessions(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), lifecycleTestTimeout)
	defer cancel()
	if err := r.waitForInitialSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if uid, found, err := r.state.SealedUID(); err != nil || !found || uid != "old-pod" {
		t.Fatalf("restored seal = %q, found=%t, error=%v", uid, found, err)
	}
	// The fixture explicitly uses insecure transport at both endpoints.
	conn := dialControl(t, serveControl(t, r), r.security, "")
	watch, err := environmentruntimepb.NewEnvironmentRuntimeClient(conn).WatchState(ctx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: "environment-uid", IncarnationUid: "new-pod", ObserveOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if response, err := watch.Recv(); err != nil || response.GetIncarnationUid() != "new-pod" || response.GetFacts() == nil {
		t.Fatalf("replacement passive observation = %v, error=%v", response, err)
	}
	if uid, known := r.state.IncarnationUID(); !known || uid != "new-pod" {
		t.Fatalf("Runtime incarnation = %q, known=%t", uid, known)
	}
	if uid, found, err := r.state.SealedUID(); err != nil || found {
		t.Fatalf("replacement retained prior seal = %q, found=%t, error=%v", uid, found, err)
	}
}

// Bind through the same distinct Controller operation used by production. The
// binding outlives this observation; Gateway tests cannot install it themselves.
func bindTestIncarnation(t *testing.T, client environmentruntimepb.EnvironmentRuntimeClient, environmentUID, incarnation string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lifecycleTestTimeout)
	defer cancel()
	stream, err := client.WatchState(ctx, &environmentruntimepb.WatchStateRequest{EnvironmentUid: environmentUID, IncarnationUid: incarnation, ObserveOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("Controller initial binding: %v", err)
	}
}
