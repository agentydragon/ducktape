package typedproxy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedbackend"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func connect(t *testing.T, s pb.ExecutorServer) pb.ExecutorClient {
	t.Helper()
	server := grpc.NewServer()
	pb.RegisterExecutorServer(server, s)
	return pb.NewExecutorClient(grpcserver.ConnectInMemory(t, server))
}

func nativeBackend(t *testing.T) *native.Server {
	t.Helper()
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	return core
}

func testProxy(t *testing.T, backend pb.ExecutorServer) *Proxy {
	t.Helper()
	return testProxyWithCallLimit(t, backend, 64)
}

func testProxyWithCallLimit(t *testing.T, backend pb.ExecutorServer, limit int) *Proxy {
	t.Helper()
	p, err := New(t.Context(), connect(t, backend), Limits{SendTimeout: 10 * time.Second, MaxOpenConnections: 32, MaxOutstandingCallsPerConnection: limit}, func(ctx context.Context, _ *pb.ExecutionScope) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func openSession(t *testing.T, ctx context.Context, client pb.ExecutorClient, scope *pb.ExecutionScope) (pb.Executor_OpenSessionClient, *pb.OpenSessionResponse) {
	t.Helper()
	stream, err := client.OpenSession(ctx, &pb.OpenSessionRequest{Scope: scope, RequestId: "open"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil || first.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED || first.GetExecutionSessionId() == "" {
		t.Fatalf("open session = %v, %v", first, err)
	}
	return stream, first
}

func resume(ctx context.Context, client pb.ExecutorClient, scope *pb.ExecutionScope, id, requestID string) error {
	stream, err := client.OpenSession(ctx, &pb.OpenSessionRequest{Scope: scope, RequestId: requestID, ResumeSessionId: &id})
	if err != nil {
		return err
	}
	response, err := stream.Recv()
	if err == nil && (response.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED || response.GetExecutionSessionId() != id) {
		return fmt.Errorf("unexpected resume response: %v", response)
	}
	return err
}

func sampleFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sample")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func openFile(t *testing.T, client pb.ExecutorClient, scope *pb.ExecutionScope, id, handle, path string) {
	t.Helper()
	opened, err := client.OpenFile(t.Context(), &pb.OpenFileRequest{Scope: scope, ExecutionSessionId: id, RequestId: "open-file", HandleId: handle, Path: path})
	if err != nil || opened.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("open file = %v, %v", opened, err)
	}
}

// active reports whether an execution session is open or opening.
func active(p *Proxy) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.opening > 0 || len(p.sessions) > 0
}

type observeDetach struct {
	pb.ExecutorServer
	detached chan struct{}
}

func (b *observeDetach) OpenSession(req *pb.OpenSessionRequest, stream pb.Executor_OpenSessionServer) error {
	if req.GetResumeSessionId() == "" {
		defer close(b.detached)
	}
	return b.ExecutorServer.OpenSession(req, stream)
}

func TestDetachedSessionKeepsAttribution(t *testing.T) {
	core := nativeBackend(t)
	backend := &observeDetach{ExecutorServer: typedbackend.New(core, nil), detached: make(chan struct{})}
	owner := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "test-owner"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, opened := openSession(t, ctx, connect(t, backend), owner)
	id := opened.ExecutionSessionId
	cancel()
	channeltest.ClosedWithin(t, time.Second, backend.detached, "native backend detach")

	client := connect(t, testProxy(t, backend))
	for _, other := range []*pb.ExecutionScope{
		{Attribution: &pb.ExecutionScope_SessionId{SessionId: "test-other"}},
		{Attribution: &pb.ExecutionScope_IdentityUid{IdentityUid: "test-owner"}},
	} {
		if err := resume(t.Context(), client, other, id, "foreign"); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("foreign resume: %v, want PERMISSION_DENIED", err)
		}
	}
	if _, err := core.OpenSession(id); !errors.Is(err, native.ErrUnknownSession) {
		t.Fatalf("unattributed resume: %v, want unknown session", err)
	}
	if err := resume(t.Context(), client, owner, id, "same-owner"); err != nil {
		t.Fatalf("owner resume: %v", err)
	}
}

func TestProxyRetainsScopedSessionAndRunsProcess(t *testing.T) {
	core := nativeBackend(t)
	backend := connect(t, typedbackend.New(core, &pb.ExecutionShell{Name: "sh", Path: "/bin/sh"}))
	p, err := New(context.Background(), backend, Limits{SendTimeout: 10 * time.Second, MaxOpenConnections: 32, MaxOutstandingCallsPerConnection: 64}, func(ctx context.Context, scope *pb.ExecutionScope) error {
		if scope.GetSessionId() == "" {
			return status.Error(codes.PermissionDenied, "missing scope")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	client := connect(t, p)
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}
	_, first := openSession(t, t.Context(), client, scope)
	if first.GetShell().GetName() != "sh" || first.GetShell().GetPath() != "/bin/sh" {
		t.Fatalf("unexpected shell: %v", first.GetShell())
	}
	id := first.GetExecutionSessionId()
	if !active(p) {
		t.Fatal("open session not active")
	}
	_, err = client.StartProcess(context.Background(), &pb.StartProcessRequest{Scope: &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "other"}}, RequestId: "wrong", ExecutionSessionId: id, ProcessId: "p", Argv: []string{"/bin/echo", "hello"}, Cwd: "file:///tmp"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong scope: %v", err)
	}
	started, err := client.StartProcess(context.Background(), &pb.StartProcessRequest{Scope: scope, RequestId: "start", ExecutionSessionId: id, ProcessId: "p", Argv: []string{first.GetShell().GetPath(), "-c", "printf hello"}, Cwd: "file:///tmp"})
	if err != nil || started.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("start = %v, %v", started, err)
	}
	out, err := client.ReadProcess(context.Background(), &pb.ReadProcessRequest{Scope: scope, RequestId: "read", ExecutionSessionId: id, ProcessId: "p", MaxBytes: 1024, WaitMs: 1000})
	if err != nil || out.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED || len(out.Chunks) == 0 {
		t.Fatalf("read = %v, %v", out, err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if active(p) {
		t.Fatal("session remained active after close")
	}
}

type delayedBackend struct {
	pb.UnimplementedExecutorServer
	entered  chan struct{}
	release  chan struct{}
	finished chan error
}

func (b *delayedBackend) OpenSession(_ *pb.OpenSessionRequest, stream pb.Executor_OpenSessionServer) error {
	if err := stream.Send(&pb.OpenSessionResponse{Status: &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_COMPLETED}, ExecutionSessionId: "backend-session"}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return nil
}

func (b *delayedBackend) StartProcess(ctx context.Context, _ *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
	close(b.entered)
	select {
	case <-b.release:
		b.finished <- nil
		return &pb.StartProcessResponse{Status: &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_COMPLETED}}, nil
	case <-ctx.Done():
		b.finished <- ctx.Err()
		return nil, ctx.Err()
	}
}

func (b *delayedBackend) ReadProcess(context.Context, *pb.ReadProcessRequest) (*pb.ReadProcessResponse, error) {
	return &pb.ReadProcessResponse{Status: &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_COMPLETED}}, nil
}

func TestOutstandingCallLimit(t *testing.T) {
	b := &delayedBackend{entered: make(chan struct{}), release: make(chan struct{}), finished: make(chan error, 1)}
	client := connect(t, testProxyWithCallLimit(t, b, 1))
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}
	_, opened := openSession(t, t.Context(), client, scope)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.StartProcess(ctx, &pb.StartProcessRequest{Scope: scope, ExecutionSessionId: opened.ExecutionSessionId, RequestId: "start", ProcessId: "p", Argv: []string{"/bin/sh"}, Cwd: "file:///work"})
		done <- err
	}()
	channeltest.ClosedWithin(t, 5*time.Second, b.entered, "process start")
	read := func(id string) error {
		_, err := client.ReadProcess(ctx, &pb.ReadProcessRequest{Scope: scope, ExecutionSessionId: opened.ExecutionSessionId, RequestId: id, ProcessId: "p", MaxBytes: 1})
		return err
	}
	err := read("excess")
	close(b.release)
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("excess read = %v, want ResourceExhausted", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := read("after"); err != nil {
		t.Fatalf("read after completion: %v", err)
	}
}

func TestCanceledCallerDoesNotCancelAdmittedMutation(t *testing.T) {
	b := &delayedBackend{entered: make(chan struct{}), release: make(chan struct{}), finished: make(chan error, 1)}
	p := testProxy(t, b)
	client := connect(t, p)
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}
	_, first := openSession(t, t.Context(), client, scope)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := client.StartProcess(ctx, &pb.StartProcessRequest{Scope: scope, RequestId: "start", ExecutionSessionId: first.ExecutionSessionId})
		done <- err
	}()
	<-b.entered
	cancel()
	if err := <-done; status.Code(err) != codes.Canceled {
		t.Fatalf("caller cancellation = %v", err)
	}
	close(b.release)
	select {
	case err := <-b.finished:
		if err != nil {
			t.Fatalf("backend was canceled: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backend mutation did not finish")
	}
}

type blockedOpenBackend struct {
	pb.UnimplementedExecutorServer
	entered chan struct{}
}

func (b *blockedOpenBackend) OpenSession(_ *pb.OpenSessionRequest, stream pb.Executor_OpenSessionServer) error {
	close(b.entered)
	<-stream.Context().Done()
	return nil
}

func TestCloseCancelsOpeningSession(t *testing.T) {
	b := &blockedOpenBackend{entered: make(chan struct{})}
	p := testProxy(t, b)
	c := connect(t, p)
	stream, err := c.OpenSession(context.Background(), &pb.OpenSessionRequest{Scope: &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}, RequestId: "open"})
	if err != nil {
		t.Fatal(err)
	}
	<-b.entered
	if err = p.Close(); err != nil {
		t.Fatalf("close with opening session: %v", err)
	}
	if active(p) {
		t.Fatal("opening session remains active")
	}
	if _, err = stream.Recv(); err == nil {
		t.Fatal("expected interrupted opening stream")
	}
}

func TestResumeClosesPreviousConnectionFiles(t *testing.T) {
	for _, tc := range []struct {
		name     string
		released bool
	}{{"open", false}, {"already released by backend", true}} {
		t.Run(tc.name, func(t *testing.T) {
			core := nativeBackend(t)
			client := connect(t, testProxy(t, typedbackend.New(core, nil)))
			scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}
			_, first := openSession(t, t.Context(), client, scope)
			id := first.ExecutionSessionId
			openFile(t, client, scope, id, "handle", sampleFile(t))
			if tc.released {
				// The proxy still tracks the handle when the backend releases it independently.
				session, err := core.Session(native.Attribution{SessionID: scope.GetSessionId()}, id)
				if err != nil {
					t.Fatal(err)
				}
				if err := session.CloseFile("handle"); err != nil {
					t.Fatal(err)
				}
			}
			if err := resume(t.Context(), client, scope, id, "resume"); err != nil {
				t.Fatal(err)
			}
			response, err := client.ReadFile(t.Context(), &pb.ReadFileRequest{Scope: scope, ExecutionSessionId: id, RequestId: "read", HandleId: "handle", Length: 10})
			if err != nil || response.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_REJECTED || response.GetStatus().GetUpstreamCode() != typedbackend.UnknownFileCode {
				t.Fatalf("read old handle = %v, %v, want unknown file", response, err)
			}
		})
	}
}

// Hold only CloseFile. Opening a session and a handle still uses the native backend.
type delayedCloseBackend struct {
	*typedbackend.Server
	entered, release chan struct{}
	failure          *pb.ExecutionStatus
	err              error
}

func (b *delayedCloseBackend) CloseFile(ctx context.Context, r *pb.CloseFileRequest) (*pb.CloseFileResponse, error) {
	close(b.entered)
	select {
	case <-b.release:
		if b.err != nil {
			return nil, b.err
		}
		if b.failure != nil {
			return &pb.CloseFileResponse{Status: b.failure}, nil
		}
		return b.Server.CloseFile(ctx, r)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestResumeWaitsForPreviousHandleCleanup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure *pb.ExecutionStatus
		err     error
	}{
		{name: "confirmed"},
		{name: "rejected for another reason", failure: &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_REJECTED}},
		{name: "unknown outcome", failure: &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_UNKNOWN}},
		{name: "lost response", err: status.Error(codes.Internal, "close failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &delayedCloseBackend{
				Server:  typedbackend.New(nativeBackend(t), nil),
				entered: make(chan struct{}), release: make(chan struct{}),
				failure: tc.failure, err: tc.err,
			}
			proxy := testProxy(t, b)
			client := connect(t, proxy)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}
			_, first := openSession(t, ctx, client, scope)
			id := first.ExecutionSessionId
			openFile(t, client, scope, id, "h", sampleFile(t))
			received := make(chan error, 1)
			go func() { received <- resume(ctx, client, scope, id, "resume") }()
			select {
			case <-b.entered:
				if slots := proxy.activeSlots(); slots != 1 {
					t.Errorf("resume during handle cleanup used %d slots, want 1", slots)
				}
			case err := <-received:
				t.Fatalf("resumed without cleanup: %v", err)
			case <-ctx.Done():
				t.Fatal("cleanup did not start")
			}
			select {
			case err := <-received:
				t.Fatalf("resumed before cleanup completed: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			close(b.release)
			err := <-received
			if tc.failure == nil && tc.err == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if status.Code(err) != codes.Unavailable {
				t.Fatalf("resume after unconfirmed cleanup = %v, want Unavailable", err)
			}
			if err := resume(ctx, client, scope, id, "retry"); status.Code(err) != codes.Unavailable {
				t.Fatalf("retry after unconfirmed cleanup = %v, want Unavailable", err)
			}
		})
	}
}

func TestProcessChangeForwardedOnHeldSession(t *testing.T) {
	p := testProxy(t, typedbackend.New(nativeBackend(t), &pb.ExecutionShell{Name: "bash", Path: "/bin/bash"}))
	c := connect(t, p)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}
	stream, first := openSession(t, ctx, c, scope)
	res, err := c.StartProcess(ctx, &pb.StartProcessRequest{Scope: scope, ExecutionSessionId: first.ExecutionSessionId, RequestId: "start", ProcessId: "change", Argv: []string{"/bin/sh", "-c", "echo output"}, Cwd: "file:///tmp"})
	if err != nil || res.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED {
		t.Fatalf("start %v %v", res, err)
	}
	change, err := stream.Recv()
	if err != nil || !change.GetProcessChanged() || len(change.GetNativeFrames()) != 0 {
		t.Fatalf("change %v %v", change, err)
	}
}

type blockingStream struct {
	ctx              context.Context
	started, release chan struct{}
	once             sync.Once
}

func (s *blockingStream) Send(*pb.OpenSessionResponse) error {
	s.once.Do(func() { close(s.started) })
	<-s.release
	return nil
}
func (s *blockingStream) SetHeader(metadata.MD) error  { return nil }
func (s *blockingStream) SendHeader(metadata.MD) error { return nil }
func (s *blockingStream) SetTrailer(metadata.MD)       {}
func (s *blockingStream) Context() context.Context     { return s.ctx }
func (s *blockingStream) SendMsg(any) error            { return nil }
func (s *blockingStream) RecvMsg(any) error            { return nil }
func TestCloseDoesNotWaitForBlockedResponseSend(t *testing.T) {
	p := testProxy(t, typedbackend.New(nativeBackend(t), &pb.ExecutionShell{Name: "bash", Path: "/bin/bash"}))
	stream := &blockingStream{ctx: t.Context(), started: make(chan struct{}), release: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- p.OpenSession(&pb.OpenSessionRequest{Scope: &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}, RequestId: "open"}, stream)
	}()
	select {
	case <-stream.started:
	case <-time.After(5 * time.Second):
		close(stream.release)
		t.Fatal("response send did not start")
	}
	closed := make(chan error, 1)
	go func() { closed <- p.Close() }()
	select {
	case err := <-closed:
		close(stream.release)
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(2 * time.Second):
		close(stream.release)
		t.Fatal("close blocked on the response send")
	}
	channeltest.ReceiveWithin(t, 2*time.Second, done, "OpenSession return")
}

func TestClosedHandlesDoNotAccumulate(t *testing.T) {
	p := testProxy(t, typedbackend.New(nativeBackend(t), &pb.ExecutionShell{Name: "bash", Path: "/bin/bash"}))
	c := connect(t, p)
	ctx := t.Context()
	scope := &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}
	_, first := openSession(t, ctx, c, scope)
	id := first.ExecutionSessionId
	path := sampleFile(t)
	for i := range 16 {
		handle := fmt.Sprintf("handle-%d", i)
		openFile(t, c, scope, id, handle, path)
		closed, err := c.CloseFile(ctx, &pb.CloseFileRequest{Scope: scope, RequestId: "close-file", ExecutionSessionId: id, HandleId: handle})
		if err != nil || closed.GetStatus().GetOutcome() != pb.ExecutionStatus_OUTCOME_COMPLETED {
			t.Fatalf("close: %v %v", closed, err)
		}
	}
	p.mu.Lock()
	count := len(p.sessions[id].handles)
	p.mu.Unlock()
	if count != 0 {
		t.Fatalf("%d closed handles retained", count)
	}
}

func TestConfiguredSendDeadline(t *testing.T) {
	p := testProxy(t, typedbackend.New(nativeBackend(t), nil))
	p.limits.SendTimeout = 25 * time.Millisecond
	stream := &blockingStream{ctx: t.Context(), started: make(chan struct{}), release: make(chan struct{})}
	defer close(stream.release)
	done := make(chan error, 1)
	go func() {
		done <- p.OpenSession(&pb.OpenSessionRequest{Scope: &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "one"}}, RequestId: "open"}, stream)
	}()
	if err := channeltest.ReceiveWithin(t, 2*time.Second, done, "blocked native send"); !errors.Is(err, streaming.ErrSendTimeout) {
		t.Fatalf("blocked native send: %v", err)
	}
}
