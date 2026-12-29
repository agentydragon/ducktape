package runtimeproxy

import (
	"fmt"
	"maps"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Config contains the per-replica Environments proxy wiring.
type Config struct {
	RuntimeReaders     []string
	ControllerServices []string
	RunnerSecurity     peertls.Security
	Namespace          string
	ControlTiming      ControlTiming
	// ExecutorWorkloads opts in to Identity-scoped execution. No service gets direct access.
	ExecutorWorkloads  *auth.SVIDResolver
	ExecutorDelegation *auth.ServiceDelegationConfig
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

// Server serves the per-Environment Runtime proxy and dials authenticated Runtimes.
// Environments owns the receiver and its independent Runtime observation.
type Server struct {
	config          Config
	executorMethods auth.Methods
	environments    *environmentResolver
	connections     *connections
	objects         client.Reader
	// observerQueue holds the names of Environments whose observer RunRuntimeObservers must reconcile.
	observerQueue workqueue.TypedRateLimitingInterface[string]
}

// New reads Environment records from rows, Identities from policy and Pods and KubeVirt
// objects from the informer cache guarded by objectsHealth.
func New(
	config Config,
	objects client.Reader,
	rows *recordstore.Store,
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
	environments, err := newEnvironmentResolver(config.Namespace, objects, rows, objectsHealth, identities)
	if err != nil {
		return nil, err
	}
	var executorMethods auth.Methods
	if config.ExecutorWorkloads != nil {
		executorMethods = executorRules(auth.AnySubject(config.ExecutorWorkloads))
	}
	if grant := config.ExecutorDelegation; grant != nil {
		if err := grant.Validate(); err != nil {
			return nil, err
		}
		executorMethods, err = executorMethods.WithServiceDelegation(grant.Methods, grant.Actors, identities)
		if err != nil {
			return nil, fmt.Errorf("Executor delegation: %w", err)
		}
	}
	server := &Server{
		executorMethods: executorMethods,
		config:          config, objects: objects,
		environments: environments, connections: newConnections(),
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
	methods := auth.Methods{
		environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName: callers,
		environmentruntimepb.EnvironmentRuntime_Quiesce_FullMethodName:   controllerRule,
	}
	maps.Copy(methods, g.executorMethods)
	return methods, nil
}

// Gateway forwards calls only over connections admitted by the controller's assignments.
type Gateway struct {
	Authority environmentruntimepb.LifecycleAuthorityServiceClient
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
	methods := auth.Methods{
		environmentruntimepb.GatewayLifecycleService_Quiesce_FullMethodName: controller,
		environmentruntimepb.GatewayLifecycleService_Observe_FullMethodName: controller,
		harnesshostpb.HarnessHost_ListSessions_FullMethodName:               dispatcher,
		harnesshostpb.HarnessHost_RestoreHandoff_FullMethodName:             dispatcher,
		harnesshostpb.HarnessHost_InspectHandoff_FullMethodName:             dispatcher,
		harnesshostpb.HarnessHost_FenceSession_FullMethodName:               dispatcher,
		harnesshostpb.HarnessHost_CreateSession_FullMethodName:              dispatcher,
		harnesshostpb.HarnessHost_SubmitInput_FullMethodName:                dispatcher,
		harnesshostpb.HarnessHost_ChangeModel_FullMethodName:                dispatcher,
		harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName:      dispatcher,
		harnesshostpb.HarnessHost_InterruptTurn_FullMethodName:              dispatcher,
		harnesshostpb.HarnessHost_WatchSessions_FullMethodName:              dispatcher,
	}
	maps.Copy(methods, executorRules(executors))
	return methods, nil
}

func executorRules(executors auth.Rule) auth.Methods {
	return auth.Methods{
		executorpb.Executor_OpenSession_FullMethodName:      executors,
		executorpb.Executor_StartProcess_FullMethodName:     executors,
		executorpb.Executor_ReadProcess_FullMethodName:      executors,
		executorpb.Executor_WriteProcess_FullMethodName:     executors,
		executorpb.Executor_SignalProcess_FullMethodName:    executors,
		executorpb.Executor_TerminateProcess_FullMethodName: executors,
		executorpb.Executor_GetFileMetadata_FullMethodName:  executors,
		executorpb.Executor_OpenFile_FullMethodName:         executors,
		executorpb.Executor_ReadFile_FullMethodName:         executors,
		executorpb.Executor_CloseFile_FullMethodName:        executors,
	}
}

// RegisterGateway installs assignment-backed forwarding. Environments owns binding.
func (g *Gateway) RegisterGateway(server *grpc.Server) {
	environmentruntimepb.RegisterGatewayLifecycleServiceServer(server, &gatewayLifecycle{gateway: g})
	harnesshostpb.RegisterHarnessHostServer(server, &harnessHostProxy{server: g})
	executorpb.RegisterExecutorServer(server, &executorServer{route: g.executionRoute, timeout: g.timeout})
}

// RegisterProxy installs the per-Environment Runtime proxy.
func (g *Server) RegisterProxy(server *grpc.Server) {
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, &environmentRuntimeProxy{server: g})
	if g.executorMethods != nil {
		executorpb.RegisterExecutorServer(server, &executorServer{route: g.identityExecutionRoute, timeout: g.config.ControlTiming.LivenessTimeout, identityScoped: true})
	}
}
