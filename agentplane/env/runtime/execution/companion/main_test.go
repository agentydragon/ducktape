package companion

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/companion/control"
	controlpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/companion/control/controlpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

func startCompanion(t *testing.T, config Config) (context.Context, controlpb.CompanionControlServiceClient, *controlpb.InspectResponse) {
	t.Helper()
	supervisor, err := supervision.NewPID1Supervisor()
	if err != nil {
		t.Fatal(err)
	}
	config.HealthListen = "127.0.0.1:0"
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	served := make(chan error, 1)
	go func() { served <- serve(ctx, config, supervisor) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("companion after cancellation: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("companion did not stop")
		}
	})
	eventually.PathExists(t, config.Socket, 10*time.Millisecond, 10*time.Second)
	connection, err := control.Dial(config.Socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	client := controlpb.NewCompanionControlServiceClient(connection)
	initial := waitForIdle(t, client, "")
	healthStatus, err := healthpb.NewHealthClient(connection).Check(ctx, &healthpb.HealthCheckRequest{
		Service: controlpb.CompanionControlService_ServiceDesc.ServiceName,
	})
	if err != nil || healthStatus.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("gRPC health = %+v, %v", healthStatus, err)
	}
	return ctx, client, initial
}

func TestCompanionRefusesUnavailableCodexAndKeepsServing(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "control.sock")
	ctx, client, initial := startCompanion(t, Config{
		Socket: socket, CodexBinary: filepath.Join(dir, "absent-codex"), Listen: "ws://127.0.0.1:4501",
	})
	info, err := os.Stat(socket)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("ownership socket mode = %v, %v; want 0600", info, err)
	}
	health := &http.Client{Timeout: 5 * time.Second}
	checkHealth := func() {
		t.Helper()
		response, err := health.Get("http://" + initial.GetHealthAddress() + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("unclaimed companion health = %d, want 200", response.StatusCode)
		}
	}
	checkHealth()

	for attempt := 1; attempt <= 2; attempt++ {
		stream, err := client.Claim(ctx, &controlpb.ClaimRequest{
			Environment: map[string]string{"PATH": "/usr/bin"}, Implementation: "codex",
		})
		if err != nil {
			t.Fatalf("claim %d: %v", attempt, err)
		}
		_, err = stream.Recv()
		if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "absent-codex") {
			t.Errorf("claim %d returned %v, want a refusal with its reason", attempt, err)
		}
		checkHealth()
	}

	current, err := client.Inspect(ctx, &controlpb.InspectRequest{})
	if err != nil {
		t.Fatalf("inspect after refusals: %v", err)
	}
	if current.GetOwned() || current.GetGeneration() == "" {
		t.Errorf("inspect after refusals = %+v, want an idle generation", current)
	}
}

func TestCompanionBindsSocketPathAtTheUnixPathLimit(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "cs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	const sunPathMax = 107 // sizeof(sockaddr_un.sun_path) less the terminating NUL
	socket := filepath.Join(dir, strings.Repeat("s", sunPathMax-len(dir)-1))
	if len(socket) != sunPathMax {
		t.Fatalf("socket path length = %d, want %d", len(socket), sunPathMax)
	}
	startCompanion(t, Config{
		Socket: socket, CodexBinary: filepath.Join(dir, "absent-codex"), Listen: "ws://127.0.0.1:4501",
	})
	info, err := os.Stat(socket)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("ownership socket mode = %v, %v; want 0600", info, err)
	}
}

func TestFenceRequestsStayWithTheirOwnerGeneration(t *testing.T) {
	state := &companionOwnership{
		status:        companionStatus{Generation: "g1", Owned: true},
		fenceRequests: make(chan struct{}, 1),
	}
	state.requestFence("g1")
	state.requestFence("g1") // Duplicate lease EOF and explicit fence requests coalesce.
	if len(state.fenceRequests) != 1 || state.pendingFence != "g1" {
		t.Fatalf("duplicate g1 fence requests: pending=%q wakes=%d", state.pendingFence, len(state.fenceRequests))
	}
	<-state.fenceRequests
	state.mu.Lock()
	state.pendingFence = ""
	state.fencing = true
	state.mu.Unlock()
	state.requestFence("g1") // A request during the in-progress fence cannot remain queued.
	if len(state.fenceRequests) != 0 {
		t.Fatal("duplicate g1 fence remained queued during its fence")
	}
	state.mu.Lock()
	state.status = companionStatus{Generation: "g2", Owned: true}
	state.fencing = false
	state.mu.Unlock()
	state.requestFence("g1") // Delayed inspect response or old lease EOF.
	if len(state.fenceRequests) != 0 {
		t.Fatal("stale g1 fence request targeted the new owner")
	}
	state.requestFence("g2")
	if len(state.fenceRequests) != 1 || state.pendingFence != "g2" {
		t.Fatalf("g2 fence lost behind stale g1: pending=%q wakes=%d", state.pendingFence, len(state.fenceRequests))
	}
}

func TestClaimStreamOwnsExecutorUntilCanceledOrFenced(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "control.sock")
	binary := filepath.Join(dir, "fake-codex")
	ready := filepath.Join(dir, "ready")
	exit := filepath.Join(dir, "exit")
	script := "#!/bin/sh\n: > \"$READY_FILE\"\nwhile [ ! -e \"$EXIT_FILE\" ]; do sleep 0.05; done\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, inspector, _ := startCompanion(t, Config{
		Socket: socket, Binary: binary, CodexBinary: binary, Listen: "ws://127.0.0.1:4501",
	})
	if _, err := inspector.Fence(ctx, &controlpb.FenceRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty fence generation returned %v, want InvalidArgument", err)
	}
	previous := ""
	for _, ending := range []string{"cancel stream", "close transport", "explicit fence", "executor exit"} {
		t.Run(ending, func(t *testing.T) {
			_ = os.Remove(ready)
			_ = os.Remove(exit)
			connection, err := control.Dial(socket)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			leaseCtx, release := context.WithCancel(ctx)
			defer release()
			leaseClient := controlpb.NewCompanionControlServiceClient(connection)
			stream, err := leaseClient.Claim(leaseCtx, &controlpb.ClaimRequest{
				Environment: map[string]string{"PATH": "/usr/bin:/bin", "READY_FILE": ready, "EXIT_FILE": exit},
			})
			if err != nil {
				t.Fatal(err)
			}
			claim, err := stream.Recv()
			if err != nil || claim.GetGeneration() == "" {
				t.Fatalf("claim = %+v, %v", claim, err)
			}
			eventually.PathExists(t, ready, 10*time.Millisecond, 5*time.Second)
			// A stale fence must not target this successor.
			if previous != "" {
				if _, err := inspector.Fence(ctx, &controlpb.FenceRequest{Generation: previous}); err != nil {
					t.Fatal(err)
				}
			}
			current, err := inspector.Inspect(ctx, &controlpb.InspectRequest{})
			if err != nil || !current.GetOwned() || current.GetGeneration() != claim.GetGeneration() {
				t.Fatalf("active claim = %+v, %v; want %s", current, err, claim.GetGeneration())
			}
			switch ending {
			case "cancel stream":
				release()
				// Canceling one RPC must leave other RPCs on the same gRPC channel usable.
				waitForIdle(t, leaseClient, claim.GetGeneration())
			case "close transport":
				_ = connection.Close()
			case "explicit fence":
				if _, err := inspector.Fence(ctx, &controlpb.FenceRequest{Generation: claim.GetGeneration()}); err != nil {
					t.Fatal(err)
				}
				if _, err := stream.Recv(); err != io.EOF {
					t.Fatalf("fenced claim stream = %v, want EOF", err)
				}
			case "executor exit":
				if err := os.WriteFile(exit, []byte("exit"), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := stream.Recv(); err != io.EOF {
					t.Fatalf("exited executor stream = %v, want EOF", err)
				}
			}
			waitForIdle(t, inspector, claim.GetGeneration())
			previous = claim.GetGeneration()
		})
	}
}

func TestExecutorExitDoesNotWaitForAnEscapedOutputHolder(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "control.sock")
	binary := filepath.Join(dir, "fake-native")
	holder, exit := filepath.Join(dir, "holder-pid"), filepath.Join(dir, "exit")
	// The holder keeps the executor's output pipes open, ignores TERM and outlives the executor.
	script := "#!/bin/sh\n" +
		"setsid /bin/sh -c 'echo $$ > \"$HOLDER_FILE.tmp\"; mv \"$HOLDER_FILE.tmp\" \"$HOLDER_FILE\"; trap \"\" TERM; while :; do sleep 1; done' &\n" +
		"while [ ! -e \"$EXIT_FILE\" ]; do sleep 0.01; done\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, client, _ := startCompanion(t, Config{Socket: socket, Binary: binary, CodexBinary: binary, Listen: "ws://127.0.0.1:4501"})
	stream, err := client.Claim(ctx, &controlpb.ClaimRequest{
		Environment: map[string]string{"PATH": "/usr/bin:/bin", "HOLDER_FILE": holder, "EXIT_FILE": exit},
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := stream.Recv()
	if err != nil || claim.GetGeneration() == "" {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	eventually.PathExists(t, holder, 10*time.Millisecond, 5*time.Second)
	recorded, err := os.ReadFile(holder)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(recorded)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exit, []byte("exit"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != io.EOF {
		t.Fatalf("exited executor stream = %v, want EOF", err)
	}
	waitForIdle(t, client, claim.GetGeneration())
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("escaped output holder %d after the fence: %v, want it gone", pid, err)
	}
}

func waitForIdle(t *testing.T, client controlpb.CompanionControlServiceClient, previous string) *controlpb.InspectResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var current *controlpb.InspectResponse
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		var err error
		current, err = client.Inspect(ctx, &controlpb.InspectRequest{})
		idle := err == nil && !current.GetOwned() && current.GetGeneration() != "" && current.GetGeneration() != previous
		return idle, fmt.Sprintf("waiting for an idle companion after generation %q: inspect = %+v, %v", previous, current, err)
	})
	return current
}

func TestEphemeralExecutorPortIsHeldByTheCompanionAndInheritedByTheNativeBackend(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "control.sock")
	binary := filepath.Join(dir, "fake-native")
	args, held, ready, exit := filepath.Join(dir, "args"), filepath.Join(dir, "held"), filepath.Join(dir, "ready"), filepath.Join(dir, "exit")
	script := "#!/bin/sh\necho \"$@\" > \"$ARGS_FILE\"\n[ -S /dev/fd/3 ] && : > \"$HELD_FILE\"\n: > \"$READY_FILE\"\n" +
		"while [ ! -e \"$EXIT_FILE\" ]; do sleep 0.05; done\n"
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, client, before := startCompanion(t, Config{
		Socket: socket, Binary: binary, CodexBinary: binary, Listen: "ws://127.0.0.1:0",
	})

	// The companion reports the ports it chose, and keeps the executor's before any backend runs: nothing else
	// can bind it in between.
	executorURL, err := url.Parse(before.GetListenUrl())
	if err != nil || executorURL.Scheme != "ws" || executorURL.Hostname() != "127.0.0.1" || executorURL.Port() == "" || executorURL.Port() == "0" {
		t.Fatalf("executor URL %q (%v), want ws://127.0.0.1 with the chosen port", before.GetListenUrl(), err)
	}
	if _, port, err := net.SplitHostPort(before.GetHealthAddress()); err != nil || port == "" || port == "0" {
		t.Fatalf("health address %q (%v), want the chosen port", before.GetHealthAddress(), err)
	}
	if other, err := net.Listen("tcp", executorURL.Host); err == nil {
		other.Close()
		t.Fatalf("another process bound the executor port %s while no backend ran", executorURL.Host)
	}

	// Only the native backend inherits it, as descriptor 3.
	codexClaim, err := client.Claim(ctx, &controlpb.ClaimRequest{Implementation: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := codexClaim.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("codex claim on an ephemeral port returned %v, want InvalidArgument", err)
	}
	stream, err := client.Claim(ctx, &controlpb.ClaimRequest{
		Environment: map[string]string{"PATH": "/usr/bin:/bin", "ARGS_FILE": args, "HELD_FILE": held, "READY_FILE": ready, "EXIT_FILE": exit},
	})
	if err != nil {
		t.Fatal(err)
	}
	if claim, err := stream.Recv(); err != nil || claim.GetGeneration() == "" {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	eventually.PathExists(t, ready, 10*time.Millisecond, 5*time.Second)
	if got, err := os.ReadFile(args); err != nil || strings.TrimSpace(string(got)) != "serve --listen fd:3" {
		t.Fatalf("backend arguments %q (%v), want serve --listen fd:3", got, err)
	}
	if _, err := os.Stat(held); err != nil {
		t.Fatalf("backend did not inherit a socket as descriptor 3: %v", err)
	}
	after, err := client.Inspect(ctx, &controlpb.InspectRequest{})
	if err != nil || after.GetListenUrl() != before.GetListenUrl() {
		t.Fatalf("executor URL after the claim = %q (%v), want %q", after.GetListenUrl(), err, before.GetListenUrl())
	}
}

func TestCommandPassesClaimedShellAndLimits(t *testing.T) {
	c := &companionControl{config: Config{Binary: "/bin/executor"}, executor: executorEndpoint{url: "ws://127.0.0.1:4501"}}
	command, files, err := c.command(&controlpb.ClaimRequest{Implementation: "native", ShellName: "bash", ShellPath: "/run/current-system/sw/bin/bash", LimitsJson: `{"native":{"max_sessions":3}}`})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		defer f.Close()
	}
	want := []string{"/bin/executor", "serve", "--listen", "ws://127.0.0.1:4501", "--shell-name", "bash", "--shell-path", "/run/current-system/sw/bin/bash", "--limits-json", `{"native":{"max_sessions":3}}`}
	if !slices.Equal(command, want) {
		t.Fatalf("command = %q, want %q", command, want)
	}
}
