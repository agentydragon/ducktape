package runtimeproxy

import (
	"fmt"
	"time"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Config contains the per-replica Environments proxy wiring. Callers use exact service SVID grants;
// runtime connections use explicitly configured transport security and incarnation-fenced metadata.
type Config struct {
	RuntimeReaders     []string
	ControllerServices []string
	RunnerSecurity     peertls.Security
	Namespace          string
	ControlTiming      ControlTiming
}

// ControlTiming bounds Runtime observation liveness.
type ControlTiming struct {
	LivenessTimeout time.Duration
}

func defaultControlTiming(timing ControlTiming) ControlTiming {
	if timing.LivenessTimeout == 0 {
		timing.LivenessTimeout = 30 * time.Second
	}
	return timing
}

func validateControlTiming(timing ControlTiming) error {
	if timing.LivenessTimeout <= 0 {
		return fmt.Errorf("Runtime observation liveness timeout must be positive")
	}
	return nil
}

// Server serves the per-Sandbox Runtime proxy and dials authenticated Runtimes.
// Environments owns the receiver and its independent Runtime observation.
type Server struct {
	config      Config
	sandboxes   *sandboxResolver
	connections *connections
	objects     client.Reader
	// observerQueue holds the names of Sandboxes whose observer RunRuntimeObservers must reconcile.
	observerQueue workqueue.TypedRateLimitingInterface[string]
}

// New builds a Server reading Sandboxes, Pods and KubeVirt objects through objects, which in production is
// an informer cache whose health is objectsHealth (Sandboxes come from their rows when those serve reads),
// environment names through names, and Sandbox execution Identities through identities.
func New(
	config Config,
	objects client.Reader,
	names EnvironmentNames,
	objectsHealth *watchhealth.Health,
	identities auth.IdentityUIDReader,
) (*Server, error) {
	if err := config.RunnerSecurity.Validate(); err != nil {
		return nil, fmt.Errorf("Runtime transport security: %w", err)
	}
	if config.Namespace == "" {
		return nil, fmt.Errorf("Runtime proxy namespace is required")
	}
	config.ControlTiming = defaultControlTiming(config.ControlTiming)
	if err := validateControlTiming(config.ControlTiming); err != nil {
		return nil, err
	}
	sandboxes, err := newSandboxResolver(config.Namespace, objects, names, objectsHealth, identities)
	if err != nil {
		return nil, err
	}
	server := &Server{
		config: config, objects: objects,
		sandboxes: sandboxes, connections: newConnections(),
		observerQueue: workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]()),
	}
	return server, nil
}

func (g *Server) Methods() (auth.Methods, error) {
	callers, err := auth.Services(g.config.RuntimeReaders)
	if err != nil {
		return nil, err
	}
	controllerRule, err := auth.Services(g.config.ControllerServices)
	if err != nil {
		return nil, err
	}
	return auth.Methods{
		environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName:       callers,
		environmentruntimepb.EnvironmentRuntime_Quiesce_FullMethodName:         controllerRule,
		environmentruntimepb.EnvironmentRuntime_PrepareSuspend_FullMethodName:  controllerRule,
		environmentruntimepb.EnvironmentRuntime_ResumeAdmission_FullMethodName: controllerRule,
	}, nil
}

// Gateway forwards calls only over connections admitted by the controller's assignments.
type Gateway struct {
	Authority environmentruntimepb.LifecycleAuthorityClient
	observer  *AssignmentObserver
	timeout   time.Duration
}

func NewGatewayProxy(observer *AssignmentObserver) *Gateway {
	return &Gateway{observer: observer, timeout: observer.config.LivenessTimeout}
}

func (g *Gateway) Methods() (auth.Methods, error) {
	controller, err := auth.Services([]string{peertls.SandboxControllerURI})
	if err != nil {
		return nil, err
	}
	dispatcher, err := auth.Services([]string{peertls.SessionsURI})
	if err != nil {
		return nil, err
	}
	executors, err := auth.Services([]string{peertls.CentralSamplerURI})
	if err != nil {
		return nil, err
	}
	return auth.Methods{
		environmentruntimepb.GatewayLifecycle_Quiesce_FullMethodName:         controller,
		environmentruntimepb.GatewayLifecycle_Observe_FullMethodName:         controller,
		environmentruntimepb.GatewayLifecycle_PrepareSuspend_FullMethodName:  controller,
		environmentruntimepb.GatewayLifecycle_ResumeAdmission_FullMethodName: controller,
		harnesshostpb.HarnessHost_ListSessions_FullMethodName:                dispatcher,
		harnesshostpb.HarnessHost_RestoreHandoff_FullMethodName:              dispatcher,
		harnesshostpb.HarnessHost_InspectHandoff_FullMethodName:              dispatcher,
		harnesshostpb.HarnessHost_FenceSession_FullMethodName:                dispatcher,
		harnesshostpb.HarnessHost_CreateSession_FullMethodName:               dispatcher,
		harnesshostpb.HarnessHost_SubmitInput_FullMethodName:                 dispatcher,
		harnesshostpb.HarnessHost_ChangeModel_FullMethodName:                 dispatcher,
		harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName:       dispatcher,
		harnesshostpb.HarnessHost_InterruptTurn_FullMethodName:               dispatcher,
		harnesshostpb.HarnessHost_WatchSessions_FullMethodName:               dispatcher,
		executorpb.Executor_OpenSession_FullMethodName:                       executors,
		executorpb.Executor_StartProcess_FullMethodName:                      executors,
		executorpb.Executor_ReadProcess_FullMethodName:                       executors,
		executorpb.Executor_WriteProcess_FullMethodName:                      executors,
		executorpb.Executor_SignalProcess_FullMethodName:                     executors,
		executorpb.Executor_TerminateProcess_FullMethodName:                  executors,
		executorpb.Executor_GetFileMetadata_FullMethodName:                   executors,
		executorpb.Executor_OpenFile_FullMethodName:                          executors,
		executorpb.Executor_ReadFile_FullMethodName:                          executors,
		executorpb.Executor_CloseFile_FullMethodName:                         executors,
	}, nil
}

// RegisterGateway installs assignment-backed forwarding. Environments owns binding.
func (g *Gateway) RegisterGateway(server *grpc.Server) {
	environmentruntimepb.RegisterGatewayLifecycleServer(server, &gatewayLifecycle{gateway: g})
	harnesshostpb.RegisterHarnessHostServer(server, &harnessHostProxy{server: g})
	executorpb.RegisterExecutorServer(server, &executorServer{server: g})
}

// RegisterProxy installs the per-Sandbox Environment Runtime proxy.
func (g *Server) RegisterProxy(server *grpc.Server) {
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, &environmentRuntimeProxy{server: g})
}
