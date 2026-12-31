package runtimeproxy

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeproxy/forwarding"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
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
	ProcessDelegation  *delegationconfig.ServiceDelegation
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
	// observerQueue holds row names or Pod owner UIDs for Environments whose observer RunRuntimeObservers must reconcile.
	observerQueue workqueue.TypedRateLimitingInterface[observerKey]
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
	if identities == nil {
		return nil, fmt.Errorf("Identity reader is required")
	}
	if config.Namespace == "" {
		return nil, fmt.Errorf("Runtime proxy namespace is required")
	}
	config.ControlTiming = defaultControlTiming(config.ControlTiming)
	if err := validateControlTiming(config.ControlTiming); err != nil {
		return nil, err
	}
	environments, err := newEnvironmentResolver(config.Namespace, objects, rows, objectsHealth)
	if err != nil {
		return nil, err
	}
	var executorMethods auth.Methods
	if config.ExecutorWorkloads != nil {
		caller := auth.AnySubject(config.ExecutorWorkloads)
		executorMethods = forwarding.ExecutorRules(caller)
		maps.Copy(executorMethods, forwarding.ProcessRules(caller))
	}
	if grant := config.ExecutorDelegation; grant != nil {
		if err := grant.Validate(); err != nil {
			return nil, err
		}
		if slices.Contains(grant.Methods, processpb.ProcessService_StartProcess_FullMethodName) != slices.Contains(grant.Methods, processpb.ProcessService_WriteProcess_FullMethodName) {
			return nil, fmt.Errorf("Executor delegation requires StartProcess and WriteProcess together")
		}
		executorMethods, err = executorMethods.WithServiceDelegation(grant.Methods, grant.Actors, identities)
		if err != nil {
			return nil, fmt.Errorf("Executor delegation: %w", err)
		}
	}
	if grant := config.ProcessDelegation; grant != nil {
		if len(grant.GetMethods()) != 0 {
			return nil, fmt.Errorf("ProcessService delegation grants annotated methods only")
		}
		executorMethods, err = executorMethods.WithConfiguredDelegation(grant, identities, &processpb.ProcessService_ServiceDesc)
		if err != nil {
			return nil, fmt.Errorf("ProcessService delegation: %w", err)
		}
	}
	server := &Server{
		executorMethods: executorMethods,
		config:          config, objects: objects,
		environments: environments, connections: newConnections(),
		observerQueue: workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[observerKey]()),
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

// RegisterProxy installs the per-Environment Runtime proxy.
func (g *Server) RegisterProxy(server *grpc.Server) {
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, &environmentRuntimeProxy{server: g})
	if g.executorMethods != nil {
		forwarding.RegisterIdentityExecutor(server, g.identityExecutionRoute, g.config.ControlTiming.LivenessTimeout)
	}
}
