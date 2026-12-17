package serving

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"

	"github.com/agentydragon/ducktape/agentplane/environments/access"
	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/hostresources"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resourcemetrics"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyworkload "github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type Server struct {
	settings     *environmentsconfig.EnvironmentService
	server       *grpc.Server
	watches      *reader.Watches
	policyHealth *watchhealth.Health
	rpcHealth    *health.Server
	proxy        *runtimeProxy
	// rows answers Sandbox reads.
	rows    *recordstore.Store
	mu      sync.RWMutex
	address string
	serving bool
}

// New validates settings and local credentials before the manager starts. All API reads used by RPCs bypass
// the manager's leader-scoped caches, including watch streams and authorization conflict retries.
// Every Identity reader resolves Identities from the PolicyService view identities, which the caller runs.
// records holds the Sandbox records and the templates, and must be listening.
func New(
	settings *environmentsconfig.EnvironmentService, namespace string, apiConfig *rest.Config, scheme *runtime.Scheme,
	policy policypb.PolicyServiceClient, identities *identitycache.Cache, claims *sandboxclaims.Owner,
	inspector requester.Inspector, records *recordstore.Store, workloadPolicies ...workloadtype.Policy,
) (*Server, error) {
	if len(workloadPolicies) > 1 {
		return nil, errors.New("at most one workload placement policy may be supplied")
	}
	if identities == nil {
		return nil, errors.New("EnvironmentService needs a PolicyService Identity view")
	}
	if records == nil {
		return nil, errors.New("EnvironmentService needs the Sandbox record store")
	}
	if err := protosettings.Validate(settings); err != nil {
		return nil, err
	}
	if err := Validate(settings); err != nil {
		return nil, err
	}
	catalog, err := runtimeconfig.CatalogFromConfig(settings.GetRuntimeCatalog())
	if err != nil {
		return nil, err
	}
	credentials, err := listener.ServerCredentialsWithServices(settings.GetRpc(), peertls.SandboxControllerURI)
	if err != nil {
		return nil, fmt.Errorf("EnvironmentService listener TLS: %w", err)
	}
	objects, err := client.NewWithWatch(apiConfig, client.Options{Scheme: scheme})
	if err != nil {
		return nil, err
	}
	svids, err := policyworkload.SVIDResolver(policy, []string{namespace})
	if err != nil {
		return nil, err
	}
	policyHealth := watchhealth.New()
	watches := reader.NewWatches(policyHealth)
	policyWatches, err := reader.WatchPolicy(watches, policy, settings.GetPolicyNamespace(), identities)
	if err != nil {
		return nil, err
	}
	rules := access.NewIndex()
	reader.WatchRulesAndReport(policyWatches, rules, access.Ready)
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: namespace, Objects: objects, Identities: identities, EnvironmentRules: rules,
		PolicyReady: func() error {
			if !policyHealth.Available() {
				return errors.New("environment policy state is unavailable")
			}
			return nil
		},
		WakeServiceCallers:     settings.GetWakeServiceCallers(),
		OperatorServiceCallers: settings.GetServiceOperators(),
		Records:                recordstore.Records{Objects: objects, Store: records},
	})
	if err != nil {
		return nil, err
	}
	var proxy *runtimeProxy
	if settings.RuntimeProxy != nil {
		proxy, err = newRuntimeProxy(settings.GetRuntimeProxy(), namespace, apiConfig, scheme, identities, records)
		if err != nil {
			return nil, fmt.Errorf("Runtime proxy: %w", err)
		}
	}
	serviceOptions := environmentservice.Options{
		Claims: claims, Records: records, ReportTiming: reportTiming(settings.GetRuntimeProxy()), WorkloadInspector: inspector,
		ServiceReaders:            sets.New(settings.GetServiceReaders()...),
		ServiceManagers:           sets.New(settings.GetServiceManagers()...),
		ServiceLaunchers:          sets.New(settings.GetServiceLaunchers()...),
		WakeExecutors:             sets.New(settings.GetWakeExecutors()...),
		IndependentVolumeDefaults: settings.GetIndependentVolumeDefaults(),
		TemplateWriters:           sets.New(settings.GetTemplateWriters()...),
	}
	if len(workloadPolicies) == 1 {
		placement := workloadPolicies[0]
		if err := placement.Validate(); err != nil {
			return nil, fmt.Errorf("Kubernetes workload policy: %w", err)
		}
		serviceOptions.WorkloadPolicy = &placement
	}
	if proxy != nil {
		serviceOptions.RuntimeDiagnostics = proxy.server
		serviceOptions.GuestResources = proxy.server
	}
	if settings.ResourceMetrics != nil {
		serviceOptions.HostResources = hostresources.New(objects, resourcemetrics.New(settings.GetResourceMetrics()))
	}
	service, err := environmentservice.New(namespace, objects, identities, catalog, manager, serviceOptions)
	if err != nil {
		return nil, err
	}
	methods, err := environmentservice.Callers{
		Readers:         settings.GetServiceReaders(),
		Managers:        settings.GetServiceManagers(),
		Launchers:       settings.GetServiceLaunchers(),
		Operators:       settings.GetServiceOperators(),
		WakeExecutors:   settings.GetWakeExecutors(),
		TemplateWriters: settings.GetTemplateWriters(),
	}.Methods(svids)
	if err != nil {
		return nil, err
	}
	if d := settings.GetServiceDelegation(); d != nil {
		methods, err = methods.WithServiceDelegation(d.GetMethods(), auth.ServiceDelegationFromConfig(d).Actors, identities)
		if err != nil {
			return nil, err
		}
	}
	allMethods := auth.HealthMethods()
	maps.Copy(allMethods, methods)
	if proxy != nil {
		proxyMethods, err := proxy.server.Methods()
		if err != nil {
			return nil, err
		}
		maps.Copy(allMethods, proxyMethods)
		reporters, err := auth.Services([]string{peertls.RuntimeProxyURI})
		if err != nil {
			return nil, err
		}
		allMethods[environmentpb.RuntimeObservationService_ReportRuntimeObservations_FullMethodName] = reporters
	}
	options := append(allMethods.ServerOptions(0), grpc.Creds(credentials), observability.GRPCServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}))
	if proxy != nil {
		calls := proxyMetrics()
		options = append(options, grpc.ChainUnaryInterceptor(calls.unary), grpc.ChainStreamInterceptor(calls.stream))
	}
	server := grpc.NewServer(options...)
	environmentpb.RegisterEnvironmentServiceServer(server, service)
	if proxy != nil {
		service.RegisterReports(server)
		proxy.server.RegisterProxy(server)
		proxy.server.RegisterExecutor(server)
	}
	rpcHealth := health.NewServer()
	rpcHealth.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	healthpb.RegisterHealthServer(server, rpcHealth)
	return &Server{
		settings: settings, server: server, watches: watches, policyHealth: policyHealth, rpcHealth: rpcHealth, proxy: proxy, rows: records,
	}, nil
}

// NeedLeaderElection keeps RPCs and their independent policy watches running on standbys.
func (*Server) NeedLeaderElection() bool { return false }

func (s *Server) Address() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.address
}

func (s *Server) Check(*http.Request) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.serving || !s.policyHealth.Available() {
		return errors.New("EnvironmentService is not ready")
	}
	if s.proxy != nil && !s.proxy.health.Available() {
		return errors.New("Runtime proxy inventory is not ready")
	}
	return s.rows.Ready()
}

func (s *Server) Start(ctx context.Context) error {
	listener, err := netlistener.Open(s.settings.GetRpc().GetListenAddress())
	if err != nil {
		return fmt.Errorf("EnvironmentService listen: %w", err)
	}
	defer listener.Close()
	// Row changes and LISTEN connection changes re-evaluate gRPC health.
	rowsChanged, stop, err := s.rows.Subscribe()
	if err != nil {
		return err
	}
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	watchesDone := make(chan struct{})
	go func() { defer close(watchesDone); s.watches.Run(ctx) }()
	defer func() { <-watchesDone }()
	var proxyDone chan struct{}
	var proxyErr error
	if s.proxy != nil {
		proxyDone = make(chan struct{})
		go func() {
			defer close(proxyDone)
			proxyErr = s.proxy.run(ctx, listener.Addr().String())
		}()
		defer func() { <-proxyDone }()
	}
	served := make(chan error, 1)
	go func() { served <- s.server.Serve(listener) }()
	s.mu.Lock()
	s.address, s.serving = listener.Addr().String(), true
	s.mu.Unlock()
	defer s.server.Stop()
	for {
		changed := s.policyHealth.Changed()
		var proxyChanged <-chan struct{}
		if s.proxy != nil {
			proxyChanged = s.proxy.health.Changed()
		}
		status := healthpb.HealthCheckResponse_NOT_SERVING
		if s.Check(nil) == nil {
			status = healthpb.HealthCheckResponse_SERVING
		}
		s.rpcHealth.SetServingStatus("", status)
		select {
		case <-changed:
			continue
		case <-proxyChanged:
			continue
		case <-rowsChanged:
			continue
		case <-proxyDone:
			if ctx.Err() == nil {
				err = fmt.Errorf("Runtime proxy stopped unexpectedly: %w", proxyErr)
			}
		case err = <-served:
			if ctx.Err() == nil {
				err = fmt.Errorf("EnvironmentService listener stopped unexpectedly: %w", err)
			} else {
				err = nil
			}
		case <-ctx.Done():
			err = nil
		}
		break
	}
	s.mu.Lock()
	s.serving = false
	s.mu.Unlock()
	s.policyHealth.MarkDraining()
	s.rpcHealth.Shutdown()
	cancel()
	closing, release := graceful.DrainContext(context.Background())
	defer release()
	graceful.Stop(closing, s.server)
	return err
}
