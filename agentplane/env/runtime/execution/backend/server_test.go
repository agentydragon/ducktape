package backend

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"google.golang.org/protobuf/proto"

	controlpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/companion/control/controlpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	"github.com/cosi-project/runtime/pkg/controller/runtime"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"go.uber.org/zap"
	"google.golang.org/grpc"
)

func TestShellValidateExecutable(t *testing.T) {
	dir := t.TempDir()
	executable := filepath.Join(dir, "executable")
	nonExecutable := filepath.Join(dir, "non-executable")
	for path, mode := range map[string]os.FileMode{executable: 0700, nonExecutable: 0600} {
		if err := os.WriteFile(path, nil, mode); err != nil {
			t.Fatal(err)
		}
	}
	symlink := filepath.Join(dir, "bash")
	if err := os.Symlink(executable, symlink); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, path, want string }{
		{"file", executable, ""},
		{"symlink", symlink, ""},
		{"missing", filepath.Join(dir, "missing"), "no such file"},
		{"directory", dir, "regular file"},
		{"permission", nonExecutable, "not executable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := (Shell{Name: "bash", Path: test.path}).ValidateExecutable()
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("shell validation = %v, want %q", err, test.want)
			}
		})
	}
}

func TestStartOwnedUsesManagedProcessAdmission(t *testing.T) {
	const endpoint = "ws://127.0.0.1:4501"
	const binary = "/test/bin/executor"
	limits := limitstest.Execution()
	limits.Native.MaxSessions = new(int32(3))
	wantPrefix := []string{binary, "serve", "--listen", endpoint, "--shell-name", "sh", "--shell-path", "/bin/sh", "--limits-proto"}
	wantErr := errors.New("managed admission refused")
	var observed supervision.ProcessConfig
	start := StartOwned(StartConfig{
		Config: Config{Owner: OwnerSystemd, Placement: PlacementDirect, URL: endpoint, Limits: limits, Shutdown: ShutdownPolicy{FenceTimeout: 51 * time.Second, StopGrace: 2 * time.Second}, Shell: &Shell{Name: "sh", Path: "/bin/sh"}},
		Binary: binary, StateDir: "/state",
		Environment: map[string]string{"PATH": "/bin", "OPENAI_API_KEY": "secret"},
		LaunchProcess: func(_ context.Context, config supervision.ProcessConfig) (*supervision.ManagedProcess, error) {
			observed = config
			return nil, wantErr
		},
	})
	if _, err := start(t.Context()); !errors.Is(err, wantErr) {
		t.Fatalf("managed start error = %v, want %v", err, wantErr)
	}
	if observed.StopGrace != 2*time.Second || observed.FenceTimeout != 51*time.Second || observed.Dir != "/state" || len(observed.Command) != len(wantPrefix)+1 || !slices.Equal(observed.Command[:len(wantPrefix)], wantPrefix) {
		t.Fatalf("managed process configuration = %+v", observed)
	}
	wire, err := base64.RawURLEncoding.DecodeString(observed.Command[len(wantPrefix)])
	if err != nil {
		t.Fatal(err)
	}
	var received envconfig.ExecutionLimits
	if err := proto.Unmarshal(wire, &received); err != nil || !proto.Equal(&received, limits) {
		t.Fatalf("execution startup limits: %v, %v; want %v", &received, err, limits)
	}
	if _, found := observed.Env["OPENAI_API_KEY"]; found || observed.Env["PATH"] != "/bin" {
		t.Fatal("managed executor received an unexpected environment")
	}
}

func TestStartOwnedIsOwnedAndFencedByProcessController(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	store := state.WrapCore(inmem.NewState())
	engine, err := runtime.NewRuntime(store, zap.L().Named("executor-process-test"))
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	const namespace resource.Namespace = "executor-test"
	host := supervision.NewHost(ctx, store, namespace, supervision.RuntimeDomain, &workers, func(err error) { t.Errorf("process host: %v", err) })
	if err := engine.RegisterQController(host.Controller()); err != nil {
		t.Fatal(err)
	}
	engineDone := make(chan error, 1)
	go func() { engineDone <- engine.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-engineDone; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("process engine: %v", err)
		}
		workers.Wait()
	}()
	binary := filepath.Join(t.TempDir(), "executor")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	supervisor, err := supervision.NewPID1Supervisor()
	if err != nil {
		t.Fatal(err)
	}
	start := StartOwned(StartConfig{
		Config: Config{Owner: OwnerSystemd, Placement: PlacementDirect, URL: "ws://127.0.0.1:4501", Limits: limitstest.Execution(), Shutdown: testShutdown, Shell: &Shell{Name: "sh", Path: "/bin/sh"}}, Binary: binary, StateDir: t.TempDir(),
		LaunchProcess: func(ctx context.Context, config supervision.ProcessConfig) (*supervision.ManagedProcess, error) {
			return host.Launch(ctx, "execution-service", 42, supervisor, config)
		},
	})
	instance, err := start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = instance.Stop(context.Background()) }()
	items, err := store.List(ctx, resource.NewMetadata(namespace, supervision.DesiredStateType, "", resource.VersionUndefined))
	if err != nil || len(items.Items) != 1 {
		t.Fatalf("executor desired states = %v, error %v", items, err)
	}
	id := items.Items[0].Metadata().ID()
	desired, found, err := supervision.ReadDesiredState(ctx, store, namespace, id)
	if err != nil || !found || desired.Owner != "execution-service" || desired.Generation != 42 || desired.StopTimeout != testShutdown.FenceTimeout {
		t.Fatalf("executor desired state = %+v, found=%t, error=%v", desired, found, err)
	}
	status, found, err := supervision.ReadStatus(ctx, store, namespace, id)
	if err != nil || !found || status.Phase != supervision.Running || status.PID != instance.PID {
		t.Fatalf("executor process status = %+v, found=%t, error=%v", status, found, err)
	}
	if err := instance.Stop(ctx); err != nil {
		t.Fatalf("fence managed executor: %v", err)
	}
	if _, found, err := supervision.ReadDesiredState(ctx, store, namespace, id); err != nil || found {
		t.Fatalf("executor intent after fence: found=%t error=%v", found, err)
	}
}

type changingCompanion struct {
	controlpb.UnimplementedCompanionControlServiceServer
	mu          sync.Mutex
	inspections int
	fences      []string
}

func (s *changingCompanion) Inspect(context.Context, *controlpb.InspectRequest) (*controlpb.InspectResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inspections++
	if s.inspections == 1 {
		return &controlpb.InspectResponse{Generation: "g1", Owned: true}, nil
	}
	return &controlpb.InspectResponse{Generation: "g2", Owned: true}, nil
}

func (s *changingCompanion) Fence(_ context.Context, request *controlpb.FenceRequest) (*controlpb.FenceResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fences = append(s.fences, request.GetGeneration())
	return &controlpb.FenceResponse{}, nil
}

func TestFenceContainerBindsDelayedInspectToObservedGeneration(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "companion.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	fake := &changingCompanion{}
	controlpb.RegisterCompanionControlServiceServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := FenceContainer(ctx, socket, "g1"); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.fences) != 1 || fake.fences[0] != "g1" {
		t.Fatalf("delayed fences = %v, want only g1", fake.fences)
	}
}

type claimTestCompanion struct {
	controlpb.UnimplementedCompanionControlServiceServer
	released chan struct{}
	shutdown chan *controlpb.CompanionShutdown
}

func (s *claimTestCompanion) Claim(request *controlpb.ClaimRequest, stream grpc.ServerStreamingServer[controlpb.ClaimResponse]) error {
	s.shutdown <- request.GetShutdown()
	if err := stream.Send(&controlpb.ClaimResponse{Generation: "g1"}); err != nil {
		return err
	}
	<-stream.Context().Done()
	close(s.released)
	return stream.Context().Err()
}

func (s *claimTestCompanion) Inspect(context.Context, *controlpb.InspectRequest) (*controlpb.InspectResponse, error) {
	select {
	case <-s.released:
		return &controlpb.InspectResponse{Generation: "g2"}, nil
	default:
		return &controlpb.InspectResponse{Generation: "g1", Owned: true}, nil
	}
}

func (s *claimTestCompanion) Fence(context.Context, *controlpb.FenceRequest) (*controlpb.FenceResponse, error) {
	return &controlpb.FenceResponse{}, nil
}

func TestClaimHandshakeContextDoesNotEndEstablishedLease(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "companion.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	fake := &claimTestCompanion{released: make(chan struct{}), shutdown: make(chan *controlpb.CompanionShutdown, 1)}
	controlpb.RegisterCompanionControlServiceServer(server, fake)
	go func() { _ = server.Serve(listener) }()
	defer server.Stop()
	handshake, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	instance, err := claimContainer(handshake, socket, map[string]string{"PATH": "/usr/bin"}, nil, nil, (ShutdownPolicy{FenceTimeout: 63 * time.Second, StopGrace: 2 * time.Second}).Companion())
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	policy := <-fake.shutdown
	if policy.GetFenceTimeout().AsDuration() != 21*time.Second || policy.GetStopGrace().AsDuration() != 2*time.Second {
		t.Fatalf("claim sent shutdown %+v, want a 21s companion fence and 2s stop grace", policy)
	}
	cancel()
	select {
	case <-fake.released:
		t.Fatal("canceling the handshake ended the established lease")
	case <-time.After(100 * time.Millisecond):
	}
	stop, finish := context.WithTimeout(context.Background(), 3*time.Second)
	defer finish()
	if err := instance.Stop(stop); err != nil {
		t.Fatalf("stop and fence claim: %v", err)
	}
	select {
	case <-fake.released:
	default:
		t.Fatal("stop did not release the claim")
	}
}

var testShutdown = ShutdownPolicy{FenceTimeout: 42 * time.Second, StopGrace: time.Second}

func configuredBackend(config Config) Config {
	config.Readiness = Readiness{Timeout: time.Second, ProbeTimeout: 200 * time.Millisecond, ProbeInterval: 100 * time.Millisecond}
	config.Health = HealthPolicy{FailureWindow: 8 * time.Second, ProbeTimeout: 600 * time.Millisecond}
	config.Shutdown = testShutdown
	return config
}

func TestConfigurationRejectsPartialOrOverlappingLaunchers(t *testing.T) {
	for _, endpoint := range []string{"", "ws://0.0.0.0:4501", "ws://127.0.0.1:0", "wss://127.0.0.1:4501", "ws://127.0.0.1:4501/path", "ws://user@127.0.0.1:4501"} {
		if err := configuredBackend(Config{URL: endpoint, Owner: OwnerCompanion, Placement: PlacementDirect, ContainerSocket: "/run/test-executor.sock"}).Validate(nil); err == nil {
			t.Fatalf("accepted %q", endpoint)
		}
	}
	const endpoint = "ws://127.0.0.1:4501"
	if err := configuredBackend(Config{URL: endpoint, Owner: OwnerCompanion, Placement: PlacementDirect, ContainerSocket: "/run/test-executor.sock"}).Validate(nil); err != nil {
		t.Fatal(err)
	}
	limits := supervision.ResourceLimits{CPUQuotaMicros: 100000, MemoryMaxBytes: 64 * 1024 * 1024, PidsMax: 32, ReadBPS: 1, WriteBPS: 1, ReadIOPS: 1, WriteIOPS: 1}
	harnessLauncher := &supervision.SystemdLauncher{Slice: supervision.WorkloadSlice, AggregateLimits: limits, ProcessLimits: limits}
	executorLauncher := *harnessLauncher
	executorLauncher.Slice = supervision.ExecutorSlice
	if err := configuredBackend(Config{URL: endpoint, Owner: OwnerSystemd, Placement: PlacementDirect, Launcher: &executorLauncher}).Validate(harnessLauncher); err != nil {
		t.Fatal(err)
	}
	invalidLauncher := executorLauncher
	invalidLauncher.ProcessLimits.MemoryMaxBytes++
	for _, config := range []Config{
		{URL: endpoint},
		{URL: endpoint, Owner: OwnerCompanion, Placement: PlacementDirect, ContainerSocket: "relative"},
		{URL: endpoint, Owner: OwnerCompanion, Placement: PlacementDirect, ContainerSocket: "/run/test.sock", Launcher: harnessLauncher},
		{URL: endpoint, Owner: OwnerSystemd, Placement: PlacementDirect, Launcher: harnessLauncher},
		{URL: endpoint, Owner: OwnerSystemd, Placement: PlacementDirect, Launcher: &supervision.SystemdLauncher{Slice: "invalid.slice"}},
		{URL: endpoint, Owner: OwnerSystemd, Placement: PlacementDirect, Launcher: &invalidLauncher},
	} {
		if err := configuredBackend(config).Validate(harnessLauncher); err == nil {
			t.Fatalf("accepted %+v", config)
		}
	}
}

func TestOnlyACompanionMayAskForAnEphemeralPort(t *testing.T) {
	for _, tc := range []struct {
		url                    string
		validURL, validCompany bool
	}{
		{"ws://127.0.0.1:4501", true, true},
		{"ws://127.0.0.1:0", false, true},
		{"ws://127.0.0.1", false, false},
		{"ws://127.0.0.1:65536", false, false},
		{"ws://0.0.0.0:4501", false, false},
		{"wss://127.0.0.1:4501", false, false},
		{"ws://127.0.0.1:4501/path", false, false},
	} {
		if got := ValidateURL(tc.url) == nil; got != tc.validURL {
			t.Errorf("ValidateURL(%q) accepted = %v, want %v", tc.url, got, tc.validURL)
		}
		if got := ValidateCompanionURL(tc.url) == nil; got != tc.validCompany {
			t.Errorf("ValidateCompanionURL(%q) accepted = %v, want %v", tc.url, got, tc.validCompany)
		}
	}
}

func TestCommandPassesConfiguredShell(t *testing.T) {
	got, err := Command("/bin/executor", "ws://127.0.0.1:4501", limitstest.Execution(), &Shell{Name: "bash", Path: "/run/current-system/sw/bin/bash"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/bin/executor", "serve", "--listen", "ws://127.0.0.1:4501", "--shell-name", "bash", "--shell-path", "/run/current-system/sw/bin/bash"}
	if len(got) != len(want)+2 || !slices.Equal(got[:len(want)], want) || got[len(want)] != "--limits-proto" {
		t.Fatalf("command = %q, want %q", got, want)
	}
}

func TestCommandRejectsMissingShell(t *testing.T) {
	if _, err := Command("/test/bin/executor", "ws://127.0.0.1:4501", limitstest.Execution(), nil); err == nil {
		t.Fatal("execution command accepted an omitted shell")
	}
}

func TestMonitorRequiresConsecutiveFailuresSpanningConfiguredWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := HealthPolicy{FailureWindow: healthInterval, ProbeTimeout: 400 * time.Millisecond}
		var probes int
		badProbe := errors.New("test probe failed")
		err := Monitor(t.Context(), policy, "test backend", func(ctx context.Context) error {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) != policy.ProbeTimeout {
				t.Fatalf("probe deadline = %v (present=%t), want %s", deadline, ok, policy.ProbeTimeout)
			}
			probes++
			if probes == 2 {
				return nil // Success breaks the failure streak.
			}
			return badProbe
		})
		if !errors.Is(err, ErrExecutionBackendLost) || !errors.Is(err, badProbe) || probes != 4 {
			t.Fatalf("monitor ended after %d probes with %v; want failure at probe 4", probes, err)
		}
	})
}
