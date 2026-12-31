package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/codexshim"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedbackend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/protobuf/proto"
)

type remoteCommand struct{ *supervision.RemoteCommand }

func (p remoteCommand) Wait(ctx context.Context) (int, error) {
	result, err := p.RemoteCommand.Wait(ctx)
	return result.Code, err
}

func remoteLauncher(socket string, d supervision.CommandTimeouts) native.CommandLauncher {
	return func(ctx context.Context, cmd *exec.Cmd, tty bool) (native.ManagedCommand, error) {
		stdin, _ := cmd.Stdin.(*os.File)
		stdout, _ := cmd.Stdout.(*os.File)
		stderr, _ := cmd.Stderr.(*os.File)
		command, err := d.StartRemoteCommand(ctx, socket, supervision.CommandConfig{
			Path: cmd.Path, Argv: cmd.Args, Dir: cmd.Dir, Environment: cmd.Environ(), TTY: tty,
		}, supervision.CommandFiles{Stdin: stdin, Stdout: stdout, Stderr: stderr})
		if err != nil {
			return nil, err
		}
		return remoteCommand{command}, nil
	}
}

// runServer hosts both APIs in one supervised execution process and session registry.
func runServer(args []string) int {
	if os.Getpid() == 1 {
		fmt.Fprintln(os.Stderr, "execution backend must not run as PID 1; its supervisor owns orphan reaping")
		return 1
	}
	flags := flag.NewFlagSet("agentplane-execution-service serve", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	ws := flags.String("listen", "", "Codex WebSocket URL")
	limitsProto := flags.String("limits-proto", "", "internal startup payload: base64url-encoded ExecutionLimits protobuf")
	shellName := flags.String("shell-name", "bash", "shell name")
	shellPath := flags.String("shell-path", "/bin/bash", "absolute shell path")
	var d supervision.CommandTimeouts
	d.BindFlags(flags)
	commandSocket := flags.String("command-socket", "", "Runtime-owned command launcher socket")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 64
	}
	if !strings.HasPrefix(*ws, "fd:") {
		if err := backend.ValidateURL(*ws); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 64
		}
	}
	shellFlags := 0
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "shell-name" || f.Name == "shell-path" {
			shellFlags++
		}
	})
	if shellFlags == 1 {
		fmt.Fprintln(os.Stderr, "executor shell name and path must be supplied together")
		return 64
	}
	if shellFlags > 0 {
		if err := (backend.Shell{Name: *shellName, Path: *shellPath}).ValidateExecutable(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 64
		}
	}
	limits, err := decodeLimits(*limitsProto)
	if err != nil {
		fmt.Fprintln(os.Stderr, "execution limits:", err)
		return 64
	}
	var core *native.Server
	switch {
	case *commandSocket != "":
		if err := d.Validate(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 64
		}
		core, err = native.NewWithLauncher(limits.GetNative(), remoteLauncher(*commandSocket, d), d.Startup, d.Fence)
	case d != (supervision.CommandTimeouts{}):
		fmt.Fprintln(os.Stderr, "command timeouts require a command socket")
		return 64
	default:
		core, err = native.NewWithLimits(limits.GetNative())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "execution limits:", err)
		return 64
	}
	defer core.Close()
	listener, err := backend.OpenListener(*ws)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer listener.Close()
	rpc := grpc.NewServer(requestvalidation.ServerOptions()...)
	pb.RegisterExecutorServer(rpc, typedbackend.New(core, &pb.ExecutionShell{Name: *shellName, Path: *shellPath}))
	healthService := health.NewServer()
	healthService.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(rpc, healthService)
	shim := codexshim.Handler{Server: core, Limits: limits.GetCodex()}
	if shellFlags > 0 {
		shim.ShellName, shim.ShellPath = *shellName, *shellPath
	}
	web := &http.Server{Handler: h2c.NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc") {
			rpc.ServeHTTP(w, r)
			return
		}
		shim.ServeHTTP(w, r)
	}), &http2.Server{})}
	done := make(chan error, 1)
	go func() { done <- web.Serve(listener) }()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	select {
	case <-ctx.Done():
	case err := <-core.Fatal():
		fmt.Fprintln(os.Stderr, "execution process ownership lost:", err)
		healthService.Shutdown()
		rpc.Stop()
		_ = web.Close()
		return 1
	case err := <-done:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(os.Stderr, err)
			rpc.Stop()
			_ = web.Close()
			return 1
		}
	}
	healthService.Shutdown()
	rpc.Stop()
	_ = web.Close()
	return 0
}

func decodeLimits(input string) (*envconfig.ExecutionLimits, error) {
	const maxLimitsBytes = 64 << 10
	if base64.RawURLEncoding.DecodedLen(len(input)) > maxLimitsBytes {
		return nil, errors.New("execution limits exceed 64 KiB")
	}
	wire, err := base64.RawURLEncoding.DecodeString(input)
	if err != nil {
		return nil, err
	}
	limits := new(envconfig.ExecutionLimits)
	if err := proto.Unmarshal(wire, limits); err != nil {
		return nil, err
	}
	if err := protosettings.Validate(limits); err != nil {
		return nil, err
	}
	return limits, nil
}
