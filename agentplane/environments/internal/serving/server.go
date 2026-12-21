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

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/environments/access"
	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/hostresources"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resourcemetrics"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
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
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
	coordinationv1 "k8s.io/api/coordination/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// API binds the same authenticated handlers on the legacy and combined listeners.
// Each listener owns its credentials and health service. The proxy follows the management listener until it is retired.
type API struct {
	proxy           *runtimeProxy
	sharedHealth    *health.Server
	dispatcherReady chan struct{}
	methods         auth.Methods
	management      *environmentservice.Service
	authority       environmentruntimepb.LifecycleAuthorityServer
	drain           watchDrain
}

func (a API) Sessions(timeout time.Duration) environmentservice.Sessions {
	return environmentservice.NewSessions(a.management, a.methods, timeout)
}

func (s *Server) API() API { return s.api }

// SharedHealth returns the aggregate probe and its one-shot Dispatcher gate.
// With two listeners the deployment probes each server separately.
func (a API) SharedHealth() (*health.Server, func()) {
	if a.sharedHealth == nil {
		return nil, nil
	}
	return a.sharedHealth, func() { close(a.dispatcherReady) }
}

func (a API) AddMethods(dst auth.Methods) error {
	return addMethods(dst, a.methods)
}

func addMethods(dst, src auth.Methods) error {
	for method := range src {
		if _, exists := dst[method]; exists {
			return fmt.Errorf("duplicate RPC authorization rule: %s", method)
		}
	}
	maps.Copy(dst, src)
	return nil
}

func (a API) WatchOption() grpc.ServerOption {
	return grpc.ChainStreamInterceptor(a.drain.StreamInterceptor)
}

func (a API) Register(server *grpc.Server) {
	environmentpb.RegisterEnvironmentServiceServer(server, a.management)
	environmentruntimepb.RegisterLifecycleAuthorityServer(server, a.authority)
	if a.proxy != nil {
		a.proxy.server.RegisterProxy(server)
	}
}

type Server struct {
	api          API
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

// PolicyView is the read-only policy state used by both roles of a combined server.
// Its owner starts the feeds before serving requests and drains them after both roles stop.
type PolicyView struct {
	Identities *identitycache.Cache
	Rules      *reader.Index[access.Rule]
	Health     *watchhealth.Health
}

// New validates settings and local credentials before the manager starts. All API reads used by RPCs bypass
// the manager's leader-scoped caches, including watch streams and authorization conflict retries.
// Every Identity reader resolves Identities from the PolicyService view identities, which the caller runs.
// records holds the Sandbox records and the templates, and must be listening.
func New(
	settings *environmentsconfig.EnvironmentService, namespace string, apiConfig *rest.Config, scheme *runtime.Scheme,
	policy policypb.PolicyServiceClient, identities *identitycache.Cache, claims *sandboxclaims.Owner,
	inspector requester.Inspector, records *recordstore.Store, shared *PolicyView,
) (*Server, error) {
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
	objects, err := client.NewWithWatch(apiConfig, client.Options{Scheme: scheme})
	if err != nil {
		return nil, err
	}
	svids, err := policyworkload.SVIDResolver(policy, []string{namespace})
	if err != nil {
		return nil, err
	}
	if shared != nil && (shared.Identities != identities || shared.Rules == nil || shared.Health == nil) {
		return nil, errors.New("inconsistent shared EnvironmentService policy view")
	}
	var watches *reader.Watches
	if shared == nil {
		health := watchhealth.New()
		watches = reader.NewWatches(health)
		feeds, err := reader.WatchPolicy(watches, policy, settings.GetPolicyNamespace(), identities)
		if err != nil {
			return nil, err
		}
		rules := access.NewIndex()
		reader.WatchRulesAndReport(feeds, rules, access.Ready)
		shared = &PolicyView{Identities: identities, Rules: rules, Health: health}
	}
	policyHealth, rules := shared.Health, shared.Rules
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
		Claims: claims, Records: records, WorkloadInspector: inspector,
		ServiceReaders:            sets.New(settings.GetServiceReaders()...),
		ServiceManagers:           sets.New(settings.GetServiceManagers()...),
		ServiceLaunchers:          sets.New(settings.GetServiceLaunchers()...),
		WakeExecutors:             sets.New(settings.GetWakeExecutors()...),
		IndependentVolumeDefaults: settings.GetIndependentVolumeDefaults(),
		TemplateWriters:           sets.New(settings.GetTemplateWriters()...),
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
	proxyRule, err := auth.Services([]string{peertls.RuntimeProxyURI})
	if err != nil {
		return nil, err
	}
	methods[environmentruntimepb.LifecycleAuthority_Check_FullMethodName] = proxyRule
	api := API{methods: methods, management: service, authority: &lifecycleAuthority{distributed: settings.GetSandboxOwnershipDuration() != nil, objects: objects, namespace: namespace, records: records}, drain: newWatchDrain()}
	rpcHealth := health.NewServer()
	rpcHealth.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	result := &Server{
		settings: settings, watches: watches, policyHealth: policyHealth, rpcHealth: rpcHealth, proxy: proxy,
		api: api, rows: records,
	}
	// Keep the proxy on its original listener during the compatibility window.
	if proxy != nil {
		proxyMethods, err := proxy.server.Methods()
		if err != nil {
			return nil, err
		}
		api.methods = maps.Clone(api.methods)
		if err := addMethods(api.methods, proxyMethods); err != nil {
			return nil, err
		}
		api.proxy = proxy
	}
	if settings.GetSharedListenerOnly() {
		result.api = api
		result.api.sharedHealth = rpcHealth
		result.api.dispatcherReady = make(chan struct{})
		return result, nil
	}
	credentials, err := listener.ServerCredentialsWithServices(settings.GetRpc(), peertls.SandboxControllerURI)
	if err != nil {
		return nil, fmt.Errorf("EnvironmentService listener TLS: %w", err)
	}
	allMethods := auth.HealthMethods()
	if err := api.AddMethods(allMethods); err != nil {
		return nil, err
	}
	options := append(allMethods.ServerOptions(0), api.WatchOption(),
		grpc.Creds(credentials), observability.GRPCServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}))
	server := grpc.NewServer(options...)
	api.Register(server)
	healthpb.RegisterHealthServer(server, rpcHealth)
	result.server = server
	return result, nil
}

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
	// Row changes and LISTEN connection changes re-evaluate gRPC health.
	rowsChanged, stop, err := s.rows.Subscribe()
	if err != nil {
		return err
	}
	defer stop()
	var served chan error
	var address string
	if s.server != nil {
		listener, err := netlistener.Open(s.settings.GetRpc().GetListenAddress())
		if err != nil {
			return fmt.Errorf("EnvironmentService listen: %w", err)
		}
		defer listener.Close()
		address = listener.Addr().String()
		served = make(chan error, 1)
		go func() { served <- s.server.Serve(listener) }()
		defer s.server.Stop()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if s.watches != nil {
		watchesDone := make(chan struct{})
		go func() { defer close(watchesDone); s.watches.Run(ctx) }()
		defer func() { <-watchesDone }()
	}
	var proxyDone chan struct{}
	var proxyErr error
	if s.proxy != nil {
		proxyDone = make(chan struct{})
		go func() {
			defer close(proxyDone)
			proxyErr = s.proxy.run(ctx)
		}()
		defer func() { <-proxyDone }()
	}
	s.mu.Lock()
	s.address, s.serving = address, true
	s.mu.Unlock()
	dispatcherReady := s.api.dispatcherReady
	for {
		changed := s.policyHealth.Changed()
		var proxyChanged <-chan struct{}
		if s.proxy != nil {
			proxyChanged = s.proxy.health.Changed()
		}
		status := healthpb.HealthCheckResponse_NOT_SERVING
		if dispatcherReady == nil && s.Check(nil) == nil {
			status = healthpb.HealthCheckResponse_SERVING
		}
		s.rpcHealth.SetServingStatus("", status)
		select {
		case <-dispatcherReady:
			dispatcherReady = nil
			continue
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
	s.api.drain.drain()
	if s.server != nil {
		closing, release := graceful.DrainContext(context.Background())
		defer release()
		graceful.Stop(closing, s.server)
	}
	return err
}

type lifecycleAuthority struct {
	environmentruntimepb.UnimplementedLifecycleAuthorityServer
	distributed bool
	objects     client.Reader
	namespace   string
	records     *recordstore.Store
}

func (a *lifecycleAuthority) Check(ctx context.Context, f *environmentruntimepb.LifecycleFence) (*environmentruntimepb.LifecycleAuthorityCheckResponse, error) {
	if f.GetHolder() == "" || f.EnvironmentName == "" || f.ResourceVersion == "" || f.EnvironmentUid == "" || f.AssignmentGeneration == 0 {
		return nil, status.Error(codes.InvalidArgument, "incomplete lifecycle fence")
	}
	key := client.ObjectKey{Namespace: a.namespace, Name: f.EnvironmentName}
	sb, err := a.records.Get(ctx, key)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "cannot read lifecycle attempt")
	}
	route := sb.Status.RuntimeAssignment
	if string(sb.UID) != f.EnvironmentUid || sb.ResourceVersion != f.ResourceVersion || route == nil ||
		route.Admission != sandboxapi.RuntimeDraining || route.AcceptedBootID == "" || uint64(route.Generation) != f.AssignmentGeneration {
		return nil, status.Error(codes.FailedPrecondition, "lifecycle assignment superseded")
	}
	if route.IncarnationUID != f.IncarnationUid || route.AcceptedBootID != f.AcceptedBootId {
		return nil, status.Error(codes.FailedPrecondition, "Runtime binding changed")
	}
	switch f.Operation {
	case environmentruntimepb.LifecycleFence_PREPARE, environmentruntimepb.LifecycleFence_RESUME:
		attempt := sb.Status.FirecrackerSuspension
		if attempt == nil || f.SuspensionGeneration <= 0 || attempt.Generation != f.SuspensionGeneration {
			return nil, status.Error(codes.FailedPrecondition, "checkpoint generation changed")
		}
		if f.Operation == environmentruntimepb.LifecycleFence_PREPARE {
			if attempt.Phase != sandboxapi.FirecrackerSuspendPreparing || !f.IfIdleSince.IsValid() || !attempt.IdleSince.Time.Equal(f.IfIdleSince.AsTime()) {
				return nil, status.Error(codes.FailedPrecondition, "checkpoint preparation changed")
			}
		} else if attempt.Phase != sandboxapi.FirecrackerSuspendResuming || f.IfIdleSince != nil {
			return nil, status.Error(codes.FailedPrecondition, "checkpoint not resuming")
		}
	case environmentruntimepb.LifecycleFence_QUIESCE:
		if attempt := sb.Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != route.IncarnationUID {
			return nil, status.Error(codes.FailedPrecondition, "no matching quiesce attempt")
		}
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown lifecycle operation")
	}
	owned, legacy, err := a.records.CheckController(ctx, sb, f.Holder)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "cannot verify Sandbox owner")
	}
	if owned {
		return &environmentruntimepb.LifecycleAuthorityCheckResponse{}, nil
	}
	if a.distributed || !legacy {
		return nil, status.Error(codes.FailedPrecondition, "Sandbox ownership changed or expired")
	}
	var lease coordinationv1.Lease
	key.Name = "agentplane-sandbox-controller"
	if err := a.objects.Get(ctx, key, &lease); err != nil {
		return nil, status.Error(codes.Unavailable, "cannot verify controller Lease")
	}
	spec := lease.Spec
	if spec.HolderIdentity == nil || *spec.HolderIdentity != f.Holder || spec.RenewTime == nil ||
		spec.LeaseDurationSeconds == nil || !time.Now().Before(spec.RenewTime.Add(time.Duration(*spec.LeaseDurationSeconds)*time.Second)) {
		return nil, status.Error(codes.FailedPrecondition, "controller Lease changed or expired")
	}
	return &environmentruntimepb.LifecycleAuthorityCheckResponse{}, nil
}
