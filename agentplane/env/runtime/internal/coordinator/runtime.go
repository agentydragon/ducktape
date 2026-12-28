// Package coordinator owns one Sandbox environment's identity and component lifecycles.
package coordinator

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/configuration"
	"github.com/agentydragon/ducktape/agentplane/env/envconfig"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/codexappserver"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/control"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/backend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/cosistate"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/scripts"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/session"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/api/modelconfigpb"
	environmentruntimetransport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	environmentruntimestatepb "github.com/agentydragon/ducktape/agentplane/proto/environmentruntimestatepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	cosiruntime "github.com/cosi-project/runtime/pkg/controller/runtime"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	RuntimeScopeID supervision.SystemdScopeID = supervision.SystemdEnvironmentRuntimeScopeID
	HarnessScopeID supervision.SystemdScopeID = "harness"
)

// A legacy launch without a managed UID still has template-owned state.
func (c Config) hasHarnessStore() bool {
	return c.Launch.GetWorkspace() == nil || c.Launch.HarnessStoreUid != nil
}

// Config contains the resolved environment configuration.
type Config struct {
	// ControlInterceptor is an in-process control transport interceptor.
	ControlInterceptor          grpc.UnaryServerInterceptor
	Control                     *envconfig.EnvironmentRuntimeControl
	StateDir                    string
	Launch                      *envconfig.Launch
	HarnessStoreUID             string
	PlatformInstructions        string
	Supervision                 string
	SystemdLauncher             *supervision.SystemdLauncher
	ExecutionBackend            *backend.Config
	HarnessEnvironment          map[string]string
	SessionStartupTimeout       time.Duration
	SessionWatchWriteTimeout    time.Duration
	SessionReconcileConcurrency int
	Claude, Codex               *harness.LaunchConfig
	CodexAppServerReadiness     codexappserver.Readiness
	CodexTurnDiffNotifications  bool
	CodexConfig                 map[string]any
	WorkspaceRoot               string
	DebugCheckpoint             *session.DebugCheckpointConfig
	ModelConfigTarget           *string
	ModelConfigClient           modelconfigpb.ModelConfigServiceClient
	HistoryIngress              *envconfig.Endpoint
}

type childExit struct {
	code int
	err  error
}

type runtimeDeps struct {
	prepareSupervisor         func(Config) (*supervision.Supervisor, error)
	startExecution            func(context.Context, Config, string) (executionHandle, error)
	beforeSessionConstruction func()
	afterInitialWaitSnapshot  func()
	stopSessions              func(context.Context) error
	waitSessionsClosed        func(context.Context) error
	closeSessions             func(context.Context) error
	runIngress                func(context.Context, *envconfig.Endpoint) error
}

type executionHandle interface {
	Executor() executorpb.ExecutorServer
	StopAndFence(context.Context) error
}

// Runtime owns environment lifecycle and its concrete components.
type Runtime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	config Config
	deps   runtimeDeps

	mu                     sync.Mutex
	transitionMu           sync.Mutex
	transitionUnsafe       error
	activeTransitionCancel context.CancelFunc

	state                  *EnvironmentState
	lifecycleState         state.State
	lifecycleStore         io.Closer
	lifecycleEngine        *cosiruntime.Runtime
	lifecycleCancel        context.CancelFunc
	lifecycleDone          chan struct{}
	lifecycleRunErr        error
	lifecycleStartOnce     sync.Once
	lifecycleStartMu       sync.Mutex
	lifecycleInitErr       error
	lifecycleContext       context.Context
	lifecycleWorkers       sync.WaitGroup
	operationCoordinator   *runtimeOperationCoordinator
	lifecycleControllerErr error
	processes              *supervision.Host
	executionLifecycle     *executionLifecycle
	desired                lifecycle.EnvironmentDesired
	bootID                 string
	supervisor             *supervision.Supervisor
	admissionOpen          bool
	executorProxy          executorpb.ExecutorServer
	executionOwner         *executionLifetime
	activeAdmissions       uint64
	execCalls              map[uint64]context.CancelFunc
	execCallID             uint64
	executionFence         *executionFence
	closing                bool
	changes                chan struct{}
	fatal                  chan error
	failureErr             error
	control                *control.Server
	sessions               *session.Manager
	store                  *retained.Store
	codexAppServer         *codexappserver.Host
	createMu               sync.Mutex
	// Taken only after waiting for Session load. A fence also holds createMu
	// so neither a reservation nor command admission can cross the barrier.
	deliveryMu          sync.RWMutex
	idleSince           *timestamppb.Timestamp
	startupComplete     bool
	harnessSupervisor   *supervision.Supervisor
	executionSupervisor *supervision.Supervisor
	commandSupervisor   *supervision.Supervisor
	harnessProcesses    *supervision.Host
	sessionWorkers      sync.WaitGroup
	sessionScripts      *scripts.Runner
	sessionWorkerDone   chan struct{}
	sessionWorkerErr    error
	ingress             *ingressWorker
	closeOnce           sync.Once
	closeDone           chan struct{}
	closeErr            error
	security            *environmentruntimetransport.OpenedSecurity
}

func New(config Config) (*Runtime, error) {
	return newRuntime(config, nil, runtimeDeps{})
}

// sessionStore holds what a successor on the same state volume needs to continue its Sessions:
// their admission records, History acknowledgements and the incarnation seal.
func sessionStore(dir string) cosistate.Store {
	return cosistate.Store{
		Path:          filepath.Join(dir, cosistate.SessionStoreFile),
		Registrations: []cosistate.Registration{retained.SessionRecordRegistration(), retained.IngressAckRegistration(), cosistate.EnvironmentSealRegistration()},
	}
}

// newRuntime is the deterministic test seam used by lifecycle/forwarding tests. A nil COSI state
// selects the production Runtime lifecycle store; a nonnil one lets focused tests inject controller
// state without changing the production process topology.
func newRuntime(config Config, injectedState state.State, deps runtimeDeps) (*Runtime, error) {
	if !config.hasHarnessStore() {
		if config.Supervision != "pid1" || config.ExecutionBackend == nil {
			return nil, errors.New("a workspace without a HarnessStore requires a Pod Executor")
		}
		if config.Launch.GetScopeRuntimeState() || config.Launch.HarnessStoreUid != nil || config.HarnessStoreUID != "" {
			return nil, errors.New("workspace launch has inconsistent HarnessStore settings")
		}
	} else if !filepath.IsAbs(config.StateDir) {
		return nil, errors.New("environment state directory must be absolute")
	}
	if config.Launch.GetSandbox().GetName() == "" || config.Launch.GetSandbox().GetUid() == "" {
		return nil, errors.New("environment Runtime requires Sandbox name and UID")
	}
	controlSecurity := environmentruntimetransport.SecurityFromConfig(config.Control.GetSecurity())
	if err := controlSecurity.Validate(); err != nil {
		return nil, fmt.Errorf("Environment Runtime control security: %w", err)
	}
	if config.Supervision != "pid1" && config.Supervision != "systemd" {
		return nil, errors.New("environment Runtime requires explicit pid1 or systemd supervision")
	}
	if config.Supervision == "pid1" && config.SystemdLauncher != nil {
		return nil, errors.New("PID 1 Runtime supervision cannot use a systemd launcher")
	}
	if config.Supervision == "systemd" && config.SystemdLauncher == nil {
		return nil, errors.New("systemd Runtime supervision requires a systemd launcher")
	}
	if config.Supervision == "pid1" && os.Getpid() != 1 && deps.prepareSupervisor == nil {
		return nil, errors.New("PID 1 supervision requires Environment Runtime to be PID 1")
	}
	if config.ExecutionBackend != nil && (config.HarnessEnvironment == nil) {
		return nil, errors.New("execution service requires a resolved harness environment")
	}

	security, err := controlSecurity.Open(context.Background())
	if err != nil {
		return nil, fmt.Errorf("open Environment Runtime control security: %w", err)
	}
	securityTransferred := false
	defer func() {
		if !securityTransferred {
			_ = security.Close()
		}
	}()
	if controlSecurity.Mode != environmentruntimetransport.Insecure {
		identity, err := security.LocalIdentity(x509.ExtKeyUsageServerAuth)
		if err != nil {
			return nil, fmt.Errorf("Environment Runtime control certificate: %w", err)
		}
		if err := configuration.ValidateControlURI(config.Launch.GetSandbox(), identity); err != nil {
			return nil, err
		}
	}
	// Acquire the Session store before preparing any native supervision. The
	// BoltDB lock excludes another Runtime for the lifetime of this state.
	lifecycleState := injectedState
	var lifecycleStore io.Closer
	if !config.hasHarnessStore() {
		lifecycleState = state.WrapCore(inmem.NewState())
	} else if lifecycleState == nil {
		if err := retained.EnsureDirectory(config.StateDir); err != nil {
			return nil, err
		}
		// A retained state volume can move between Environments. Each needs its
		// own Session records and quiescence seal there.
		sessionDir := config.StateDir
		if config.Launch.GetScopeRuntimeState() {
			id, err := uuid.Parse(config.Launch.GetSandbox().GetUid())
			if err != nil || id == uuid.Nil {
				return nil, errors.New("scoped Session records require a Sandbox UUID")
			}
			sessionDir = filepath.Join(sessionDir, "environments", id.String())
			if err := retained.EnsureDirectory(sessionDir); err != nil {
				return nil, err
			}
		}
		lifecycleState, lifecycleStore, err = cosistate.Open(lifecycle.Namespace, sessionStore(sessionDir))
		if err != nil {
			return nil, fmt.Errorf("open Runtime COSI state: %w", err)
		}
	}
	supervisor := (*supervision.Supervisor)(nil)
	if deps.prepareSupervisor != nil {
		supervisor, err = deps.prepareSupervisor(config)
	} else if config.Supervision == "pid1" {
		supervisor, err = supervision.NewPID1Supervisor()
	}
	if err != nil {
		if lifecycleStore != nil {
			err = errors.Join(err, lifecycleStore.Close())
		}
		return nil, err
	}
	environmentState, err := NewEnvironmentState(lifecycleState)
	if err != nil {
		if lifecycleStore != nil {
			_ = lifecycleStore.Close()
		}
		return nil, err
	}
	runtimeCtx, cancelRuntime := context.WithCancel(context.Background())
	r := &Runtime{
		config: config, deps: deps, state: environmentState, supervisor: supervisor,
		security:       security,
		lifecycleState: lifecycleState, lifecycleStore: lifecycleStore, lifecycleCancel: cancelRuntime, lifecycleDone: make(chan struct{}), lifecycleContext: runtimeCtx,
		bootID: uuid.NewString(), changes: make(chan struct{}), fatal: make(chan error, 1),
		desired: lifecycle.EnvironmentDesired{Mode: lifecycle.Inactive, Generation: 1}, closeDone: make(chan struct{}),
		execCalls: make(map[uint64]context.CancelFunc),
	}
	if r.deps.startExecution == nil {
		r.deps.startExecution = r.startExecutionService
	}
	if err := r.initializeLifecycle(runtimeCtx); err != nil {
		cancelRuntime()
		if lifecycleStore != nil {
			_ = lifecycleStore.Close()
		}
		return nil, err
	}
	var host harnesshostpb.HarnessHostServer
	if config.hasHarnessStore() {
		host = &harnessHost{runtime: r}
	}
	r.control = control.New(control.Config{
		EnvironmentUID: config.Launch.GetSandbox().GetUid(), BootID: r.bootID,
		ListenAddress: config.Control.GetListenAddress(), Security: security,
		IsClosing: r.isClosing, AdoptIncarnation: r.adoptIncarnation,
		Facts: r.facts, Changes: r.changesSince,
		Interceptor: config.ControlInterceptor,
	}, r, host)
	r.executorProxy = newExecutionProxy(r)
	securityTransferred = true
	return r, nil
}

func (r *Runtime) initializeLifecycle(ctx context.Context) error {
	engine, err := cosiruntime.NewRuntime(r.lifecycleState, zap.L().Named("environment-runtime-lifecycle"))
	if err != nil {
		return err
	}
	r.lifecycleEngine = engine
	r.processes = supervision.NewHost(ctx, r.lifecycleState, lifecycle.Namespace, supervision.RuntimeDomain, &r.lifecycleWorkers, r.fail)
	if r.config.Supervision == "systemd" {
		r.supervisor, err = r.processes.DeclareSystemdScope(ctx, r.config.SystemdLauncher, r.config.StateDir, r.config.Launch.GetSandbox().GetUid(), supervision.RuntimeOwner(RuntimeScopeID))
		if err != nil {
			return err
		}
		r.harnessSupervisor, err = r.processes.DeclareSystemdScope(ctx, r.config.SystemdLauncher, r.config.StateDir, r.config.Launch.GetSandbox().GetUid(), supervision.RuntimeOwner(HarnessScopeID))
		if err != nil {
			return err
		}
	} else {
		r.harnessSupervisor = r.supervisor
	}
	if r.config.ExecutionBackend != nil && r.config.ExecutionBackend.Owner == backend.OwnerSystemd {
		r.executionSupervisor, err = r.processes.DeclareSystemdScope(ctx, r.config.ExecutionBackend.Launcher, filepath.Join(r.config.StateDir, "execution"), r.config.Launch.GetSandbox().GetUid(), supervision.RuntimeOwner("execution-service"))
		if err != nil {
			return err
		}
		if r.config.ExecutionBackend.Placement == backend.PlacementSystemd {
			r.commandSupervisor, err = r.processes.DeclareSystemdScope(ctx, r.config.ExecutionBackend.WorkloadLauncher, filepath.Join(r.config.StateDir, "commands"), r.config.Launch.GetSandbox().GetUid(), supervision.RuntimeOwner("execution-commands"))
			if err != nil {
				return err
			}
		}
	}
	if err := engine.RegisterQController(r.processes.SystemdScopeController()); err != nil {
		return err
	}

	if r.config.ExecutionBackend != nil {
		r.executionLifecycle = &executionLifecycle{parent: r, ctx: ctx, state: r.lifecycleState}
		if err := r.executionLifecycle.initialize(ctx); err != nil {
			return err
		}
	}
	if err := lifecycle.PublishEnvironmentDesired(ctx, r.lifecycleState, r.desired); err != nil {
		return err
	}
	if err := engine.RegisterQController(r.processes.Controller()); err != nil {
		return err
	}
	r.operationCoordinator = &runtimeOperationCoordinator{r: r, requests: make(chan *runtimeTransitionRequest), stopped: make(chan struct{}), done: make(chan struct{})}
	if err := engine.RegisterController(&lifecycleGuard{runtime: r}); err != nil {
		return err
	}
	if r.executionLifecycle != nil {
		if err := engine.RegisterQController(&executionController{host: r.executionLifecycle}); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) startLifecycleEngine() {
	r.lifecycleStartMu.Lock()
	defer r.lifecycleStartMu.Unlock()
	r.startLifecycleEngineLocked()
}

// Caller holds lifecycleStartMu, which excludes Session controller registration from Close.
func (r *Runtime) startLifecycleEngineLocked() {
	r.lifecycleStartOnce.Do(func() {
		// The Go operation owner starts with the engine even for Close-before-Run.
		// The engine goroutine cancels and joins it on every exit, including an
		// unexpected COSI failure, before reporting lifecycleDone.
		go r.operationCoordinator.run(r.lifecycleContext)
		go func() {
			defer close(r.lifecycleDone)
			defer func() {
				// A dead engine cannot advance process finalizers. Cancel its
				// host and operation owner, then join that owner before leaving.
				// The outer Runtime retains ownership if cleanup is unproven.
				r.lifecycleCancel()
				<-r.operationCoordinator.done
			}()
			if err := r.lifecycleEngine.Run(r.lifecycleContext); r.lifecycleContext.Err() == nil || err != nil && !errors.Is(err, context.Canceled) {
				if err == nil {
					err = errors.New("engine returned without shutdown")
				}
				runErr := fmt.Errorf("environment Runtime lifecycle engine stopped: %w", err)
				r.mu.Lock()
				r.lifecycleRunErr = runErr
				r.mu.Unlock()
				r.fail(runErr)
			}
		}()
	})
}

func (r *Runtime) changed() {
	r.mu.Lock()
	r.changedLocked()
	r.mu.Unlock()
}

func (r *Runtime) startExecutionForUID(ctx context.Context, uid string) error {
	if r.config.ExecutionBackend == nil {
		return nil
	}
	demand, err := r.executionLifecycle.request(ctx, uid)
	if err != nil {
		return err
	}
	return r.executionLifecycle.wait(ctx, uid, demand)
}

func (r *Runtime) stopExecution(ctx context.Context) error {
	if r.executionLifecycle == nil {
		r.mu.Lock()
		unmanaged := r.executionOwner != nil || r.config.ExecutionBackend != nil
		r.mu.Unlock()
		if unmanaged {
			return errors.New("embedded Execution owner has no lifecycle controller or fence proof")
		}
		return nil
	}
	demand, err := r.executionLifecycle.request(context.Background(), "")
	if err != nil {
		return err
	}
	return r.executionLifecycle.wait(ctx, "", demand)
}

func (r *Runtime) facts() (*environmentruntimestatepb.EnvironmentRuntimeFacts, error) {
	facts, err := r.sessionFacts(context.Background())
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	desired, closing := r.desired, r.closing
	activeAdmissions := r.activeAdmissions
	activeExecution := len(r.execCalls)
	executionRecovering := r.executionOwner.recovering()
	ready := r.startupComplete && r.failureErr == nil
	r.mu.Unlock()
	if facts == nil {
		facts = &environmentruntimestatepb.EnvironmentRuntimeFacts{}
	}
	if (closing || desired.Mode == lifecycle.Closing || desired.Mode == lifecycle.Quiescing) && !ready {
		facts.QuiesceStage = sessionpb.QuiesceStage_QUIESCE_STAGE_DRAINING
	}
	if activeAdmissions > 0 && !hasAutosuspendReason(facts.AutosuspendBlockers, "Admission") {
		facts.AutosuspendBlockers = append(facts.AutosuspendBlockers, &environmentlifecyclepb.AutosuspendBlocker{Reason: "Admission"})
	}
	// Keep the stable EnvironmentRuntimeFacts enum value while execution is carried over typed gRPC.
	if activeExecution > 0 && !hasAutosuspendReason(facts.AutosuspendBlockers, "ExecutorRelay") {
		facts.AutosuspendBlockers = append(facts.AutosuspendBlockers, &environmentlifecyclepb.AutosuspendBlocker{Reason: "ExecutorRelay"})
	}
	if executionRecovering && !hasAutosuspendReason(facts.AutosuspendBlockers, "ExecutorRelay") {
		facts.AutosuspendBlockers = append(facts.AutosuspendBlockers, &environmentlifecyclepb.AutosuspendBlocker{Reason: "ExecutorRelay"})
	}
	if activeAdmissions > 0 || activeExecution > 0 || executionRecovering || r.state.Lameduck() || desired.Mode != lifecycle.Running {
		facts.IdleSince = nil
	} else if desired.Mode == lifecycle.Running {
		// Idle observations are valid only after Session recovery.
		if !ready {
			facts.IdleSince = nil
		}
	}
	sort.Slice(facts.AutosuspendBlockers, func(i, j int) bool {
		return facts.AutosuspendBlockers[i].GetReason() < facts.AutosuspendBlockers[j].GetReason()
	})
	return facts, nil
}

func hasAutosuspendReason(blockers []*environmentlifecyclepb.AutosuspendBlocker, reason string) bool {
	return slices.ContainsFunc(blockers, func(blocker *environmentlifecyclepb.AutosuspendBlocker) bool {
		return blocker.GetReason() == reason
	})
}

func (r *Runtime) isClosing() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closing
}

func (r *Runtime) changesSince() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changes
}

func (r *Runtime) changedLocked() {
	close(r.changes)
	r.changes = make(chan struct{})
}

func (r *Runtime) fail(err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	r.failLocked(err)
	r.mu.Unlock()
}

// failLocked revokes admission before reporting failure. Callers that already hold
// the admission lock use it to fence uncertain durable writes atomically.
func (r *Runtime) failLocked(err error) {
	if r.failureErr == nil {
		r.failureErr = err
	}
	r.admissionOpen = false
	r.changedLocked()
	select {
	case r.fatal <- err:
	default:
	}
}

var _ environmentruntimepb.EnvironmentRuntimeServer = (*Runtime)(nil)
