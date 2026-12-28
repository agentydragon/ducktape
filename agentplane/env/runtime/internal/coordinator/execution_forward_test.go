package coordinator

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type directExecutionTestClient struct {
	ctx         context.Context
	runtime     environmentruntimepb.EnvironmentRuntimeClient
	harnessHost harnesshostpb.HarnessHostClient
	executor    executorpb.ExecutorClient
	callCtx     context.Context
	stopWatch   func() error
	incarnation string
	identity    *envconfig.Sandbox
}

func startDirectExecutionTestClient(t *testing.T, r *Runtime, incarnation string) *directExecutionTestClient {
	t.Helper()
	conn := dialControl(t, serveControl(t, r), r.security, "")
	ctx, cancel := context.WithTimeout(t.Context(), lifecycleTestTimeout)
	t.Cleanup(cancel)
	runtimeClient := environmentruntimepb.NewEnvironmentRuntimeClient(conn)
	bindTestIncarnation(t, runtimeClient, r.config.Launch.GetSandbox().GetUid(), incarnation)
	watchCtx, stopWatch := context.WithCancel(ctx)
	watch, err := runtimeClient.WatchState(watchCtx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: r.config.Launch.GetSandbox().GetUid(), IncarnationUid: incarnation,
	})
	if err != nil {
		stopWatch()
		t.Fatal(err)
	}
	first, err := watch.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return &directExecutionTestClient{
		ctx: ctx, runtime: runtimeClient, harnessHost: harnesshostpb.NewHarnessHostClient(conn),
		executor: executorpb.NewExecutorClient(conn), stopWatch: func() error {
			stopWatch()
			for {
				if _, err := watch.Recv(); err != nil {
					return err
				}
			}
		},
		callCtx:     fencedContext(ctx, r.config.Launch.GetSandbox().GetUid(), incarnation, first.GetEnvironmentRuntimeBootId()),
		incarnation: incarnation, identity: r.config.Launch.GetSandbox(),
	}
}

func (h *directExecutionTestClient) open(ctx context.Context, sessionID, requestID string) (executorpb.Executor_OpenSessionClient, error) {
	return h.executor.OpenSession(ctx, &executorpb.OpenSessionRequest{Scope: h.scope(sessionID), RequestId: requestID})
}

func (h *directExecutionTestClient) scope(sessionID string) *executorpb.ExecutionScope {
	return &executorpb.ExecutionScope{
		Destination: &identitypb.SandboxDestination{
			Target: &identitypb.EnvironmentTarget{Uid: h.identity.GetUid()},
		},
		ExpectedIncarnationUid: h.incarnation,
		Attribution:            &executorpb.ExecutionScope_SessionId{SessionId: sessionID},
	}
}

func (h *directExecutionTestClient) replaceWatch(incarnation string) error {
	if h.stopWatch != nil {
		_ = h.stopWatch()
	}
	watchCtx, stopWatch := context.WithCancel(h.ctx)
	watch, err := h.runtime.WatchState(watchCtx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: h.identity.GetUid(), IncarnationUid: incarnation,
	})
	if err != nil {
		stopWatch()
		return err
	}
	first, err := watch.Recv()
	if err != nil {
		return err
	}
	h.incarnation = incarnation
	h.callCtx = fencedContext(h.ctx, h.identity.GetUid(), incarnation, first.GetEnvironmentRuntimeBootId())
	h.stopWatch = func() error {
		stopWatch()
		for {
			if _, err := watch.Recv(); err != nil {
				return err
			}
		}
	}
	return nil
}

type executionTestServer struct {
	executorpb.UnimplementedExecutorServer
	opened, closed chan string
	notify         bool
}

func (s *executionTestServer) OpenSession(r *executorpb.OpenSessionRequest, stream executorpb.Executor_OpenSessionServer) error {
	id := "native-" + r.GetRequestId()
	if r.GetResumeSessionId() != "" {
		id = r.GetResumeSessionId()
	}
	response := &executorpb.OpenSessionResponse{Status: &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED}, ExecutionSessionId: id}
	if err := stream.Send(response); err != nil {
		return err
	}
	s.opened <- id
	defer func() {
		select {
		case s.closed <- id:
		default:
		}
	}()
	if s.notify {
		if err := stream.Send(&executorpb.OpenSessionResponse{NativeFrames: []*executorpb.ExecutionNativeFrame{{Direction: "notification", Payload: []byte("event")}}}); err != nil {
			return err
		}
	}
	<-stream.Context().Done()
	return nil
}

func startNativeExecutionTestServer(t *testing.T, notify bool) (string, <-chan string, <-chan string) {
	t.Helper()
	s := &executionTestServer{opened: make(chan string, 8), closed: make(chan string, 8), notify: notify}
	return startExecutorTestGRPC(t, s), s.opened, s.closed
}

func startExecutorTestGRPC(t *testing.T, service executorpb.ExecutorServer) string {
	t.Helper()
	return grpcserver.ServeRegistered(t, func(server *grpc.Server) { executorpb.RegisterExecutorServer(server, service) })
}

func TestWorkspaceWithoutHarnessStoreServesExecutorWithoutSessionStorage(t *testing.T) {
	url, _, _ := startNativeExecutionTestServer(t, false)
	config := executionRuntimeConfig(t, url, nil)
	config.Launch.Workspace = &envconfig.WorkspaceLaunch{Sandbox: config.Launch.Sandbox, VolumeUid: new("00000000-0000-4000-8000-000000000001")}
	config.StateDir = filepath.Join(t.TempDir(), "absent")
	r := newLifecycleRuntime(t, config)
	client := startDirectExecutionTestClient(t, r, "workspace-incarnation")
	stream, err := client.open(client.callCtx, "sampler-session", "open")
	if err != nil {
		t.Fatal(err)
	}
	response, err := stream.Recv()
	if err != nil || response.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("Executor OpenSession = %v, %v", response, err)
	}
	if _, err := client.harnessHost.CreateSession(client.callCtx, openLifecycleSession("native", config.WorkspaceRoot)); status.Code(err) != codes.Unimplemented {
		t.Fatalf("native placement error = %v", err)
	}
	if _, err := client.runtime.GetStatus(client.callCtx, &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no native Session storage, stat: %v", err)
	}
}

func TestOpenSessionSurvivesGatewayObserverLoss(t *testing.T) {
	url, opened, _ := startNativeExecutionTestServer(t, false)
	r := newExecutionRuntime(t, url, nil)
	client := startDirectExecutionTestClient(t, r, "incarnation-1")
	stream, err := client.open(client.callCtx, "sampler-session", "open-before-supersession")
	if err != nil {
		t.Fatalf("OpenSession RPC: %v", err)
	}
	response, err := stream.Recv()
	if err != nil || response.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("OpenSession before supersession = %v, err=%v", response, err)
	}
	waitResult(t, opened, "local execution session did not initialize")
	second, err := client.open(client.callCtx, "second-session", "second-open-before-supersession")
	if err != nil {
		t.Fatalf("second OpenSession RPC: %v", err)
	}
	secondResponse, err := second.Recv()
	if err != nil || secondResponse.GetStatus().GetOutcome() != executorpb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("second OpenSession before supersession = %v, err=%v", secondResponse, err)
	}
	waitResult(t, opened, "second local execution session did not initialize")

	if err := client.stopWatch(); status.Code(err) != codes.Canceled {
		t.Fatalf("Gateway observer cancellation = %v, want Canceled", err)
	}
	if _, err := client.runtime.GetStatus(client.callCtx, &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("GetStatus after Gateway observer loss: %v", err)
	}
	r.mu.Lock()
	activeCalls := len(r.execCalls)
	r.mu.Unlock()
	if activeCalls != 2 {
		t.Fatalf("active execution calls after observer loss = %d, want both native sessions retained", activeCalls)
	}
	if _, err := client.open(client.callCtx, "third-session", "third-open-after-observer-loss"); err != nil {
		t.Fatalf("OpenSession after Gateway observer loss: %v", err)
	}
	waitResult(t, opened, "new local execution session did not initialize after observer loss")
	r.mu.Lock()
	activeCalls = len(r.execCalls)
	r.mu.Unlock()
	if activeCalls != 3 {
		t.Fatalf("active execution calls after new OpenSession = %d, want 3", activeCalls)
	}
}

func directExecutionConfig(t *testing.T, executor executorpb.ExecutorServer) runtimeTestConfig {
	t.Helper()
	config := executionRuntimeConfig(t, "ws://unused", nil)
	config.deps.startExecution = func(context.Context, Config, string) (executionHandle, error) {
		return &executionServiceHandle{executor: executor, fence: func(context.Context) error { return nil }}, nil
	}
	return config
}

type blockingDirectExecutor struct {
	executorpb.UnimplementedExecutorServer
	started chan struct{}
	release chan struct{}
}

func newBlockingDirectExecutor() *blockingDirectExecutor {
	return &blockingDirectExecutor{started: make(chan struct{}), release: make(chan struct{})}
}

func (e *blockingDirectExecutor) startAndWaitForDispatch(t *testing.T, client *directExecutionTestClient, sessionID string) <-chan error {
	t.Helper()
	completed := make(chan error, 1)
	go func() {
		_, err := client.executor.StartProcess(client.callCtx, &executorpb.StartProcessRequest{Scope: client.scope(sessionID)})
		completed <- err
	}()
	select {
	case <-e.started:
	case err := <-completed:
		t.Fatalf("public StartProcess returned before direct dispatch: %v", err)
	case <-time.After(lifecycleTestTimeout):
		t.Fatal("public StartProcess did not reach the direct executor")
	}
	return completed
}

func (e *blockingDirectExecutor) StartProcess(ctx context.Context, _ *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
	close(e.started)
	select {
	case <-e.release:
		return &executorpb.StartProcessResponse{}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type mixedDirectExecutor struct {
	*blockingDirectExecutor
	streamCanceled chan struct{}
	releaseStream  chan struct{}
}

func (e *mixedDirectExecutor) OpenSession(_ *executorpb.OpenSessionRequest, stream executorpb.Executor_OpenSessionServer) error {
	if err := stream.Send(&executorpb.OpenSessionResponse{}); err != nil {
		return err
	}
	<-stream.Context().Done()
	close(e.streamCanceled)
	<-e.releaseStream
	return stream.Context().Err()
}

func TestExecutionDrainWaitsForInterleavedUnaryAndStream(t *testing.T) {
	executor := &mixedDirectExecutor{
		blockingDirectExecutor: newBlockingDirectExecutor(),
		streamCanceled:         make(chan struct{}),
		releaseStream:          make(chan struct{}),
	}
	config := directExecutionConfig(t, executor)
	r := newLifecycleRuntime(t, config)
	releaseStream := sync.OnceFunc(func() { close(executor.releaseStream) })
	t.Cleanup(releaseStream)
	client := startDirectExecutionTestClient(t, r, "incarnation-1")

	completed := executor.startAndWaitForDispatch(t, client, "unary-session")
	stream, err := client.open(client.callCtx, "stream-session", "open-while-unary-active")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatalf("OpenSession did not reach the direct executor: %v", err)
	}
	r.mu.Lock()
	admissions, calls := r.activeAdmissions, len(r.execCalls)
	r.mu.Unlock()
	if admissions != 1 || calls != 2 {
		t.Fatalf("active admissions/calls = %d/%d, want 1/2 while both handlers are active", admissions, calls)
	}
	close(executor.release)
	if err := waitResult(t, completed, "StartProcess"); err != nil {
		t.Fatalf("direct StartProcess: %v", err)
	}

	// A canceled drain context distinguishes an unfinished handler from an
	// empty registry without relying on how long the waiting goroutine ran.
	drainCtx, cancel := context.WithCancel(client.ctx)
	cancel()
	if err := r.drainExecutionCalls(drainCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("drain while the stream handler still owns work = %v, want Canceled", err)
	}
	waitSignal(t, executor.streamCanceled, "drain did not cancel the remaining stream")
	r.mu.Lock()
	admissions, calls = r.activeAdmissions, len(r.execCalls)
	r.mu.Unlock()
	if admissions != 0 || calls != 1 {
		t.Fatalf("active admissions/calls = %d/%d, want 0/1 until the stream handler returns", admissions, calls)
	}

	releaseStream()
	if _, err := stream.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("OpenSession after drain = %v, want Canceled", err)
	}
	if err := r.waitForExecutionCalls(client.ctx); err != nil {
		t.Fatalf("joining forwarded execution calls: %v", err)
	}
}

type failingAdmissionCountState struct {
	state.State
	failNext atomic.Bool
	failure  error
}

func (s *failingAdmissionCountState) UpdateWithConflicts(ctx context.Context, pointer resource.Pointer, update state.UpdaterFunc, options ...state.UpdateOption) (resource.Resource, error) {
	if pointer.Type() == lifecycle.AdmissionCountType && s.failNext.Swap(false) {
		return nil, s.failure
	}
	return s.State.UpdateWithConflicts(ctx, pointer, update, options...)
}

func TestDirectUnaryExecutionAdmissionFailureLeavesNoCall(t *testing.T) {
	executor := newBlockingDirectExecutor()
	close(executor.release)
	config := directExecutionConfig(t, executor)
	config.expectCloseError = true
	store := &failingAdmissionCountState{
		State:   state.WrapCore(inmem.NewState()),
		failure: status.Error(codes.Internal, "injected admission count write failure"),
	}
	r := newLifecycleRuntimeWithState(t, config, store)
	client := startDirectExecutionTestClient(t, r, "incarnation-1")
	request := &executorpb.StartProcessRequest{Scope: client.scope("unary-session")}
	store.failNext.Store(true)

	if _, err := client.executor.StartProcess(client.callCtx, request); status.Code(err) != codes.Internal || store.failNext.Load() {
		t.Fatalf("StartProcess with failed admission count write = %v, want injected failure", err)
	}
	if _, err := client.executor.StartProcess(client.callCtx, request); status.Code(err) != codes.Unavailable {
		t.Fatalf("StartProcess after failed admission count write = %v, want Unavailable", err)
	}
	select {
	case <-executor.started:
		t.Fatal("failed admission dispatched an execution call")
	default:
	}
	r.mu.Lock()
	admissions, calls := r.activeAdmissions, len(r.execCalls)
	r.mu.Unlock()
	if admissions != 0 || calls != 0 {
		t.Fatalf("failed admission retained work: active admissions=%d, registered calls=%d", admissions, calls)
	}
}

func TestStaleExecutionIncarnationReportsVerifiedIdentity(t *testing.T) {
	url, _, _ := startNativeExecutionTestServer(t, false)
	r := newExecutionRuntime(t, url, nil)
	client := startDirectExecutionTestClient(t, r, "current-incarnation")
	open := func(scope *executorpb.ExecutionScope, requestID string) error {
		stream, err := client.executor.OpenSession(client.callCtx, &executorpb.OpenSessionRequest{Scope: scope, RequestId: requestID})
		if err != nil {
			return err
		}
		_, err = stream.Recv()
		return err
	}

	stale := client.scope("sampler-session")
	stale.ExpectedIncarnationUid = "previous-incarnation"
	err := open(stale, "stale-incarnation")
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale OpenSession = %v, want FailedPrecondition", err)
	}
	var changed *executorpb.SandboxIncarnationChanged
	for _, detail := range status.Convert(err).Details() {
		if candidate, ok := detail.(*executorpb.SandboxIncarnationChanged); ok {
			changed = candidate
		}
	}
	if changed == nil || changed.GetSandboxUid() != client.identity.GetUid() || changed.GetIncarnationUid() != "current-incarnation" {
		t.Fatalf("stale OpenSession details = %v, want verified Sandbox %q and incarnation %q", status.Convert(err).Details(), client.identity.GetUid(), "current-incarnation")
	}

	for _, test := range []struct {
		name   string
		mutate func(*executorpb.ExecutionScope)
		code   codes.Code
	}{
		{name: "incomplete scope", mutate: func(scope *executorpb.ExecutionScope) { scope.ExpectedIncarnationUid = "" }, code: codes.InvalidArgument},
		{name: "missing target", mutate: func(scope *executorpb.ExecutionScope) { scope.Destination.Target = nil }, code: codes.InvalidArgument},
		{name: "foreign Sandbox", mutate: func(scope *executorpb.ExecutionScope) { scope.Destination.Target.Uid = "another-sandbox" }, code: codes.PermissionDenied},
		{name: "foreign Sandbox with long Session ID", mutate: func(scope *executorpb.ExecutionScope) {
			scope.Destination.Target.Uid = "another-sandbox"
			scope.Attribution = &executorpb.ExecutionScope_SessionId{SessionId: strings.Repeat("x", 129)}
		}, code: codes.PermissionDenied},
	} {
		t.Run(test.name, func(t *testing.T) {
			scope := client.scope("sampler-session")
			test.mutate(scope)
			err := open(scope, "rejected-scope")
			if status.Code(err) != test.code {
				t.Fatalf("OpenSession = %v, want %s", err, test.code)
			}
			for _, detail := range status.Convert(err).Details() {
				if _, ok := detail.(*executorpb.SandboxIncarnationChanged); ok {
					t.Fatalf("rejected request carried a rebind detail: %v", detail)
				}
			}
		})
	}
}

func TestDirectExecutionAdmissionClosesOnBackendLossBeforeControllerEvent(t *testing.T) {
	backendLife, loseBackend := context.WithCancel(t.Context())
	executor := newBlockingDirectExecutor()
	close(executor.release)
	config := executionRuntimeConfig(t, "ws://unused", nil)
	config.deps.startExecution = func(context.Context, Config, string) (executionHandle, error) {
		// There is deliberately no ProcessExit notification: admission must observe
		// the backend lifetime without waiting for a queued COSI loss event.
		return &executionServiceHandle{
			executor: executor, backendLife: backendLife,
			fence: func(context.Context) error { return nil },
		}, nil
	}
	r := newLifecycleRuntime(t, config)
	client := startDirectExecutionTestClient(t, r, "incarnation-1")
	loseBackend()
	_, err := client.executor.StartProcess(client.callCtx, &executorpb.StartProcessRequest{Scope: client.scope("lost-backend-session")})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("execution admission after backend loss: %v", err)
	}
	select {
	case <-executor.started:
		t.Fatal("backend loss dispatched a new execution call")
	default:
	}
}

func TestPassiveWatchCancellationPreservesAdmittedExecution(t *testing.T) {
	// This fixture explicitly selects insecure transport; the mTLS peer separation
	// is exercised by TestControllerPassiveWatchCoexistsWithGatewayAndCannotControl.
	executor := newBlockingDirectExecutor()
	config := directExecutionConfig(t, executor)
	r := newLifecycleRuntime(t, config)
	client := startDirectExecutionTestClient(t, r, "incarnation-1")
	completed := executor.startAndWaitForDispatch(t, client, "passive-session")
	watchCtx, cancelWatch := context.WithCancel(client.ctx)
	defer cancelWatch()
	watch, err := client.runtime.WatchState(watchCtx, &environmentruntimepb.WatchStateRequest{
		EnvironmentUid: client.identity.GetUid(), IncarnationUid: client.incarnation, ObserveOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot, err := watch.Recv(); err != nil || snapshot.GetFacts() == nil {
		t.Fatalf("passive watch during execution = %v, error = %v", snapshot, err)
	}
	cancelWatch()
	if _, err := watch.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("passive watch cancellation = %v", err)
	}
	close(executor.release)
	if err := waitResult(t, completed, "StartProcess after passive watch cancellation"); err != nil {
		t.Fatalf("admitted execution after passive cancellation: %v", err)
	}
	if err := client.replaceWatch(client.incarnation); err != nil {
		t.Fatalf("Gateway watch after passive cancellation: %v", err)
	}
}

type observerIndependentExecutor struct {
	executorpb.UnimplementedExecutorServer
	release chan struct{}
}

func (e *observerIndependentExecutor) OpenSession(_ *executorpb.OpenSessionRequest, stream executorpb.Executor_OpenSessionServer) error {
	if err := stream.Send(&executorpb.OpenSessionResponse{ExecutionSessionId: "before-observer-change"}); err != nil {
		return err
	}
	select {
	case <-stream.Context().Done():
		return stream.Context().Err()
	case <-e.release:
		return stream.Send(&executorpb.OpenSessionResponse{ExecutionSessionId: "after-observer-change"})
	}
}

func TestExecutionSurvivesGatewayObserverLoss(t *testing.T) {
	executor := &observerIndependentExecutor{release: make(chan struct{})}
	config := directExecutionConfig(t, executor)
	r := newLifecycleRuntime(t, config)
	client := startDirectExecutionTestClient(t, r, "incarnation")
	stream, err := client.open(client.callCtx, "observer-loss-session", "observer-loss-open")
	if err != nil {
		t.Fatal(err)
	}
	if response, err := stream.Recv(); err != nil || response.GetExecutionSessionId() != "before-observer-change" {
		t.Fatalf("initial execution response = %v, error=%v", response, err)
	}
	if err := client.stopWatch(); status.Code(err) != codes.Canceled {
		t.Fatalf("Gateway observer cancellation = %v, want Canceled", err)
	}
	if _, err := client.runtime.GetStatus(client.callCtx, &sessionpb.GetStatusRequest{}); err != nil {
		t.Fatalf("GetStatus after Gateway observer loss: %v", err)
	}
	close(executor.release)
	if response, err := stream.Recv(); err != nil || response.GetExecutionSessionId() != "after-observer-change" {
		t.Fatalf("execution response after observer loss = %v, error=%v", response, err)
	}
}
