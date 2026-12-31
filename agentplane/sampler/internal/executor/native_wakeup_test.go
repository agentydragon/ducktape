package executor

import (
	"context"
	"strings"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedbackend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedproxy"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	execfake "github.com/agentydragon/ducktape/agentplane/testing/executor"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
)

func nativeSetupClient(t *testing.T) pb.ExecutorClient {
	t.Helper()
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	server := grpc.NewServer()
	pb.RegisterExecutorServer(server, typedbackend.New(core, &pb.ExecutionShell{Name: "bash", Path: "/bin/bash"}))
	return pb.NewExecutorClient(grpcserver.ConnectInMemory(t, server))
}

func setupExecutor(t *testing.T, client pb.ExecutorClient) *Executor {
	t.Helper()
	fake := &execfake.Client{
		OnOpenSession: func(ctx context.Context, r *pb.OpenSessionRequest) (grpc.ServerStreamingClient[pb.OpenSessionResponse], error) {
			return client.OpenSession(ctx, r)
		},
		OnStartProcess: func(ctx context.Context, r *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
			return client.StartProcess(ctx, r)
		},
		OnReadProcess: func(ctx context.Context, r *pb.ReadProcessRequest) (*pb.ReadProcessResponse, error) {
			return client.ReadProcess(ctx, r)
		},
	}
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	return newFakeExecutor(t, store, owner, fake)
}

func TestSetupRecoversAfterConnectionExhaustion(t *testing.T) {
	proxy, err := typedproxy.New(t.Context(), nativeSetupClient(t), typedproxy.Limits{MaxOpenConnections: 1, MaxOutstandingCallsPerConnection: 64, SendTimeout: 10 * time.Second}, func(context.Context, *pb.ExecutionScope) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = proxy.Close() })
	// A client cancellation alone does not prove that reserveOpen can admit a new session.
	released := make(chan struct{})
	holder := grpc.NewServer(grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		defer close(released)
		return handler(srv, ss)
	}))
	pb.RegisterExecutorServer(holder, proxy)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := pb.NewExecutorClient(grpcserver.ConnectInMemory(t, holder)).OpenSession(ctx, &pb.OpenSessionRequest{RequestId: "holder", Scope: &pb.ExecutionScope{Attribution: &pb.ExecutionScope_SessionId{SessionId: "holder"}}})
	if err != nil {
		t.Fatal(err)
	}
	if response, err := stream.Recv(); err != nil || response.GetExecutionSessionId() == "" {
		t.Fatalf("holder: %v %v", response, err)
	}
	server := grpc.NewServer()
	pb.RegisterExecutorServer(server, proxy)
	client := pb.NewExecutorClient(grpcserver.ConnectInMemory(t, server))
	e := setupExecutor(t, client)
	attempt, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	var output string
	collect := func(_ string, data []byte) error { output += string(data); return nil }
	_, err = e.Setup(attempt, "printf rejected", collect)
	if attempt.Err() != nil || err == nil || !strings.Contains(err.Error(), "max_open_connections=1") || !strings.Contains(err.Error(), "retry") || output != "" {
		t.Fatalf("saturated setup: error=%v context=%v output=%q", err, attempt.Err(), output)
	}
	cancel()
	select {
	case <-released:
	case <-time.After(3 * time.Second):
		t.Fatal("connection was not released")
	}
	fresh := setupExecutor(t, client)
	retry, finish := context.WithTimeout(t.Context(), 8*time.Second)
	defer finish()
	if code, err := fresh.Setup(retry, "printf recovered", collect); err != nil || code != 0 || output != "recovered" {
		t.Fatalf("fresh setup: code=%d output=%q error=%v", code, output, err)
	}
}

func TestSilentSetupCompletesAfterLongReadTimeout(t *testing.T) {
	e := setupExecutor(t, nativeSetupClient(t))
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var output string
	code, err := e.Setup(ctx, "sleep 2; printf 'awake\\n'", func(_ string, data []byte) error { output += string(data); return nil })
	if err != nil || code != 0 || output != "awake\n" {
		t.Fatalf("setup code=%d output=%q error=%v", code, output, err)
	}
}
