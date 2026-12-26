package coordinator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/cosistate"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/workspace"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/cosi-project/runtime/pkg/state"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
)

const lifecycleTestTimeout = 10 * time.Second

func waitClosingSessionStage(t *testing.T, r *Runtime, stage lifecycle.Stage) {
	t.Helper()
	waitRuntime(t, r, func() bool {
		desired := environmentDesired(r)
		progress, found, err := lifecycle.ReadStatus(t.Context(), r.lifecycleState)
		return err == nil && found && desired.Mode == lifecycle.Closing &&
			progress.Generation == desired.Generation && progress.Stage >= stage
	}, fmt.Sprintf("Closing Session aggregate stage %v", stage))
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case workspace.HelperMode:
			os.Exit(workspace.Main(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

type runtimeTestConfig struct {
	Config
	deps             runtimeDeps
	expectCloseError bool
	testBacking      io.Closer
}

func lifecycleConfig(t *testing.T, workspace string, bootstrap *string, binary string) runtimeTestConfig {
	t.Helper()
	root := t.TempDir()
	launch := &envconfig.Launch{Sandbox: &envconfig.Sandbox{Namespace: proto.String("test"), Name: proto.String("sandbox"), Uid: proto.String("sandbox-uid")}, Bootstrap: bootstrap}
	config := Config{
		StateDir: root, RuntimeDir: t.TempDir(), Launch: launch, Supervision: "pid1", Control: insecureControl(),
		InitializationCwd: workspace, WorkspaceRoot: workspace,
		Claude:            &harness.LaunchConfig{Binary: binary, BaseURL: "http://unused.invalid", Token: "test"},
		ModelConfigClient: fixtureModelConfig{},
	}
	return runtimeTestConfig{Config: config}
}

// mtlsSecurity is the settings form of mTLS control security with a test certificate.
func mtlsSecurity(tls environmentruntimetransport.Config) *peertlsconfig.Security {
	return &peertlsconfig.Security{Transport: &peertlsconfig.Security_Mtls{Mtls: &peertlsconfig.TLS{
		CertFile: proto.String(tls.CertFile), KeyFile: proto.String(tls.KeyFile), CaFile: proto.String(tls.CAFile),
	}}}
}

func insecureControl() *envconfig.EnvironmentRuntimeControl {
	return &envconfig.EnvironmentRuntimeControl{ListenAddress: proto.String("127.0.0.1:0"), Security: &peertlsconfig.Security{
		Transport: &peertlsconfig.Security_Insecure_{Insecure: &peertlsconfig.Security_Insecure{}},
	}}
}

// The fixture exercises the production Runtime and its shared component controllers.
func newLifecycleRuntime(t *testing.T, config runtimeTestConfig) *Runtime {
	t.Helper()
	return newLifecycleRuntimeWithState(t, config, nil)
}

func newLifecycleRuntimeWithState(t *testing.T, config runtimeTestConfig, store state.State) *Runtime {
	t.Helper()
	if config.Config.HistoryIngress.GetTarget() == "" {
		config.Config.HistoryIngress = &envconfig.Endpoint{Target: proto.String(startAcknowledgingHistory(t))}
	}
	var r *Runtime
	var err error
	if config.testBacking != nil {
		r, err = newRuntime(config.Config, store, config.deps)
		if err == nil {
			r.lifecycleStore = config.testBacking
		}
	} else {
		r, err = newTestRuntime(t, config.Config, store, config.deps)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := r.startSessions(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), lifecycleTestTimeout)
		defer closeCancel()
		closeErr := r.Close(closeCtx)
		if (closeErr != nil) != config.expectCloseError {
			t.Errorf("Runtime close error=%v, expected error=%v", closeErr, config.expectCloseError)
		}
		if config.expectCloseError && closeErr != nil {
			// An unproved fence deliberately retains the shared engine and owner.
			// This fixture owns only temporary state. Settle Session cleanup
			// before stopping the engine, even though production retains the owner.
			select {
			case <-r.lifecycleDone:
			default:
				_ = r.stopSessions(closeCtx)
				_ = r.waitSessionsClosed(closeCtx)
			}
			_ = r.stopIngress(closeCtx)
			r.lifecycleCancel()
			<-r.lifecycleDone
			_ = r.closeSessions(closeCtx)
			// The real outer container fence runs when a failed Runtime exits. This
			// suite shares PID 1 across cases, so perform that fence before the next case.
			if err := unix.Kill(-1, unix.SIGKILL); err != nil && !errors.Is(err, unix.ESRCH) {
				t.Errorf("kill test namespace: %v", err)
			}
			for {
				if err := r.supervisor.FenceNamespace(closeCtx); err == nil {
					break
				}
				select {
				case <-closeCtx.Done():
					t.Errorf("fence test namespace: %v", closeCtx.Err())
					return
				case <-time.After(10 * time.Millisecond):
				}
			}
			return
		}
		select {
		case <-r.sessionWorkerDone:
			if r.sessionWorkerErr != nil && !config.expectCloseError {
				t.Errorf("Session recovery: %v", r.sessionWorkerErr)
			}
		case <-closeCtx.Done():
			t.Error("Session recovery failed to join")
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), lifecycleTestTimeout)
	defer cancel()
	if err := r.waitForInitialSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.adoptIncarnation(context.Background(), "test-incarnation"); err != nil {
		t.Fatal(err)
	}
	return r
}

func waitRuntime(t *testing.T, r *Runtime, ready func() bool, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), lifecycleTestTimeout)
	defer cancel()
	for {
		changed := r.changesSince()
		if ready() {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", want)
		}
	}
}

func initialGuard() *harnesshostpb.DeliveryGuard {
	return &harnesshostpb.DeliveryGuard{EnvironmentUid: "sandbox-uid", PlacementGeneration: 1}
}

func openLifecycleSession(id, cwd string) *harnesshostpb.CreateSessionRequest {
	return &harnesshostpb.CreateSessionRequest{Guard: initialGuard(), SessionId: id, Spec: &sessionpb.SessionSpec{
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{
			Environment: &sessionpb.ExactEnvironment{Name: "sandbox", Uid: "sandbox-uid"}, Harness: sessionpb.Harness_HARNESS_CLAUDE,
		}}}, Cwd: cwd, Model: "test-model",
	}, ExecutionIdentity: &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"}}
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

func waitForFile(t *testing.T, path string) {
	t.Helper()
	eventually.PathExists(t, path, time.Millisecond, lifecycleTestTimeout)
}

// Buffer the result so a test can hold a lifecycle barrier and inspect the
// runtime without also blocking the caller when its operation returns.
func closeAsync(ctx context.Context, r *Runtime) <-chan error {
	done := make(chan error, 1)
	go func() { done <- r.Close(ctx) }()
	return done
}

func adoptAsync(ctx context.Context, r *Runtime, uid string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- r.adoptIncarnation(ctx, uid) }()
	return done
}

func waitSignal(t *testing.T, ch <-chan struct{}, failure string) {
	t.Helper()
	channeltest.ClosedWithin(t, lifecycleTestTimeout, ch, failure)
}

// Require an explicit result. A receive from a closed error channel would otherwise return nil.
func waitResult[T any](t *testing.T, ch <-chan T, operation string) T {
	return channeltest.ReceiveWithin(t, lifecycleTestTimeout, ch, operation)
}

func waitClose(t *testing.T, done <-chan error) error {
	t.Helper()
	return waitResult(t, done, "Runtime.Close")
}

// Injected controller states are ephemeral; hold a separate real COSI database
// lock so lifecycle tests still exercise the production Runtime ownership barrier.
func newTestRuntime(t *testing.T, config Config, injected state.State, deps runtimeDeps) (*Runtime, error) {
	t.Helper()
	if injected == nil {
		return newRuntime(config, nil, deps)
	}
	for _, dir := range []string{config.StateDir, config.RuntimeDir} {
		if err := retained.EnsureDirectory(dir); err != nil {
			return nil, err
		}
	}
	_, backing, err := cosistate.Open(lifecycle.Namespace, runtimeStore(config.RuntimeDir), sessionStore(config.StateDir))
	if err != nil {
		return nil, err
	}
	r, err := newRuntime(config, injected, deps)
	if err != nil {
		_ = backing.Close()
		return nil, err
	}
	r.lifecycleStore = backing
	t.Cleanup(func() { _ = backing.Close() })
	return r, nil
}

// openTestRuntimeStore takes the unscoped Session store in the state directory dir, whose lock
// the Runtime holds together with its own store's.
func openTestRuntimeStore(dir string) (interface{ Close() error }, error) {
	_, backing, err := cosistate.Open(lifecycle.Namespace, sessionStore(dir))
	return backing, err
}

// requireOwnerRetained fails with failure when the environment owner in dir can be taken, so Runtime released it.
func requireOwnerRetained(t *testing.T, dir, failure string) {
	t.Helper()
	if owner, err := openTestRuntimeStore(dir); err == nil {
		_ = owner.Close()
		t.Fatal(failure)
	}
}

// requireOwnerReleased fails with failure when the environment owner in dir cannot be taken, so Runtime still holds it.
func requireOwnerReleased(t *testing.T, dir, failure string) {
	t.Helper()
	owner, err := openTestRuntimeStore(dir)
	if err != nil {
		t.Fatalf("%s: %v", failure, err)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
}

func closeTestRuntimeStore(r *Runtime) error {
	if r.lifecycleStore == nil {
		return nil
	}
	return r.lifecycleStore.Close()
}
