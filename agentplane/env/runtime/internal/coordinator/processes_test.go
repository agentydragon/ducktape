package coordinator

import (
	"context"
	"io"
	"os"
	"os/exec"
	"slices"
	"syscall"
	"testing"
	"time"

	api "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	pb "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/service"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedbackend"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// The test Runtime fences its PID namespace on close. Represent the
// independently owned backend command with pipes outside that namespace.
type echoCommand struct {
	input *os.File
	done  chan error
}

func (c *echoCommand) Wait(ctx context.Context) (int, syscall.Signal, error) {
	select {
	case err := <-c.done:
		return 0, 0, err
	case <-ctx.Done():
		return 0, 0, ctx.Err()
	}
}

func (c *echoCommand) Release(context.Context) error                      { _ = c.input.Close(); return nil }
func (c *echoCommand) Signal(ctx context.Context, _ syscall.Signal) error { return c.Release(ctx) }

func launchEcho(_ context.Context, cmd *exec.Cmd, _ bool) (native.ManagedCommand, error) {
	in, err := unix.Dup(int(cmd.Stdin.(*os.File).Fd()))
	if err != nil {
		return nil, err
	}
	out, err := unix.Dup(int(cmd.Stdout.(*os.File).Fd()))
	if err != nil {
		_ = unix.Close(in)
		return nil, err
	}
	c := &echoCommand{input: os.NewFile(uintptr(in), "input"), done: make(chan error, 1)}
	output := os.NewFile(uintptr(out), "output")
	go func() {
		_, err := io.Copy(output, c.input)
		_ = output.Close()
		c.done <- err
	}()
	return c, nil
}

func TestCallerProcessSurvivesRuntimeReplacement(t *testing.T) {
	launch := func(ctx context.Context, cmd *exec.Cmd, tty bool) (native.ManagedCommand, error) {
		if !slices.Equal(cmd.Env, []string{"TEST_CHILD=template"}) {
			t.Errorf("process received unexpected environment: %q", cmd.Env)
		}
		return launchEcho(ctx, cmd, tty)
	}
	core, err := native.NewWithLauncher(limitstest.Native(), launch, lifecycleTestTimeout, lifecycleTestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	backend := grpc.NewServer()
	pb.RegisterProcessBackendServiceServer(backend, &typedbackend.ProcessServer{Native: core})
	client := pb.NewProcessBackendServiceClient(grpcserver.ConnectInMemory(t, backend))
	const uid = "aceb28ad-b4bc-467a-b68a-6db5c0969b6c"
	scope := &executorpb.ExecutionScope{Attribution: &executorpb.ExecutionScope_IdentityUid{IdentityUid: "test-caller"}}
	var id string
	t.Run("start", func(t *testing.T) {
		cfg := directExecutionConfig(t, &service.API{Processes: client})
		cfg.Launch.Environment.Uid = new(uid)
		cfg.ProcessEnvironment = map[string]string{"TEST_CHILD": "template"}
		c := startDirectExecutionTestClient(t, newLifecycleRuntime(t, cfg), "first-incarnation")
		req := &pb.StartProcessRequest{Scope: scope, Environment: map[string]string{"TEST_CHILD": "upstream"}, Request: &api.StartProcessRequest{EnvironmentUid: uid, Argv: []string{"/bin/cat"}, Cwd: "file:///tmp", IdleTimeout: durationpb.New(time.Minute), PipeStdin: true, Wait: durationpb.New(0)}}
		if _, err := c.processes.StartProcess(c.ctx, req); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("missing connection metadata: %v", err)
		}
		started, err := c.processes.StartProcess(c.callCtx, req)
		if err != nil {
			t.Fatal(err)
		}
		id = started.GetResponse().GetProcessId()
	})
	if id == "" {
		t.Fatal("missing process ID")
	}
	cfg := directExecutionConfig(t, &service.API{Processes: client})
	cfg.Launch.Environment.Uid = new(uid)
	c := startDirectExecutionTestClient(t, newLifecycleRuntime(t, cfg), "second-incarnation")
	_, err = c.processes.WriteProcess(c.callCtx, &pb.WriteProcessRequest{Scope: scope, Request: &api.WriteProcessRequest{EnvironmentUid: uid, ProcessId: id, Text: "still here", CloseStdin: true}})
	if err != nil {
		t.Fatal(err)
	}
	req := &pb.ReadProcessRequest{Scope: scope, Request: &api.ReadProcessRequest{EnvironmentUid: uid, ProcessId: id, Wait: durationpb.New(time.Second)}}
	var got string
	for {
		result, err := c.processes.ReadProcess(c.callCtx, req)
		if err != nil {
			t.Fatal(err)
		}
		output := result.GetResponse().GetOutput()
		got += output.GetStdout()
		req.Request.Offset = output.GetNextOffset()
		if output.GetClosed() && !output.GetMore() {
			break
		}
	}
	if got != "still here" {
		t.Fatalf("output = %q", got)
	}
}
