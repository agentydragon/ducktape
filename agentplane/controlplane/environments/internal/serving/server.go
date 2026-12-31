package serving

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/hostresources"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resourcemetrics"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	policyworkload "github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// API is the authenticated EnvironmentService, lifecycle and Runtime proxy handlers that the Sessions listener serves.
type API struct {
	proxy           *runtimeProxy
	sharedHealth    *health.Server
	dispatcherReady chan struct{}
	methods         auth.Methods
	management      *environmentservice.Service
	authority       environmentruntimepb.LifecycleAuthorityServiceServer
	drain           watchDrain
}

func (a API) Sessions(timeout time.Duration) environmentservice.Sessions {
	return environmentservice.NewSessions(a.management, a.methods, timeout)
}

func (s *Server) API() API { return s.api }

// SharedHealth returns the aggregate probe and its one-shot Dispatcher gate.
func (a API) SharedHealth() (*health.Server, func()) {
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
	environmentruntimepb.RegisterLifecycleAuthorityServiceServer(server, a.authority)
	if a.proxy != nil {
		a.proxy.server.RegisterProxy(server)
	}
}

type Server struct {
	api          API
	watches      *reader.Watches
	policyHealth *watchhealth.Health
	rpcHealth    *health.Server
	proxy        *runtimeProxy
	// rows answers Environment reads.
	rows    *recordstore.Store
	mu      sync.RWMutex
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
// the manager's reconciliation caches, including watch streams and authorization conflict retries.
// Every Identity reader resolves Identities from the PolicyService view identities, which the caller runs.
// records holds the Environment records and must be listening.
func New(
	settings *environmentsconfig.EnvironmentService, namespace string, apiConfig *rest.Config, scheme *runtime.Scheme,
	policy policypb.PolicyServiceClient, identities *identitycache.Cache, claims *environmentclaims.Owner,
	inspector requester.Inspector, records *recordstore.Store, shared *PolicyView,
) (*Server, error) {
	if identities == nil {
		return nil, errors.New("EnvironmentService needs a PolicyService Identity view")
	}
	if records == nil {
		return nil, errors.New("EnvironmentService needs the Environment record store")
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
	svids, err := policyworkload.SVIDResolver(policy, []string{namespace}, identities)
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
		Records:                recordstore.Records{Store: records},
	})
	if err != nil {
		return nil, err
	}
	var proxy *runtimeProxy
	if settings.RuntimeProxy != nil {
		proxy, err = newRuntimeProxy(settings.GetRuntimeProxy(), namespace, apiConfig, scheme, identities, svids, records)
		if err != nil {
			return nil, fmt.Errorf("Runtime proxy: %w", err)
		}
	}
	methodGrants := settings.GetServiceCallerMethods()
	serviceOptions := environmentservice.Options{
		WatchWriteTimeout: settings.GetWatchWriteTimeout().AsDuration(),
		Claims:            claims, Records: records, WorkloadInspector: inspector, RegistrationWatch: policy,
		ServiceReaders:          sets.New(settings.GetServiceReaders()...),
		ServiceManagers:         sets.New(settings.GetServiceManagers()...),
		VolumeManagers:          sets.New(settings.GetVolumeManagers()...),
		DirectCreators:          sets.New(settings.GetDirectCreators()...),
		Deleters:                sets.New(settings.GetServiceDeleters()...),
		Operators:               sets.New(settings.GetServiceOperators()...),
		WakeExecutors:           sets.New(settings.GetWakeExecutors()...),
		StoragePoolWriters:      sets.New(settings.GetStoragePoolWriters()...),
		IdentityBinders:         sets.New(settings.GetIdentityBinders()...),
		MinimumIdleSuspendAfter: settings.GetMinimumIdleSuspendAfter().AsDuration(),
		UseMethodGrants:         methodGrants != nil,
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
	var methods auth.Methods
	if methodGrants != nil {
		methods, err = directServiceMethods(methodGrants).Methods(svids)
	} else {
		methods, err = environmentservice.Callers{
			Readers:            settings.GetServiceReaders(),
			Managers:           settings.GetServiceManagers(),
			VolumeManagers:     settings.GetVolumeManagers(),
			DirectCreators:     settings.GetDirectCreators(),
			Deleters:           settings.GetServiceDeleters(),
			Operators:          settings.GetServiceOperators(),
			WakeExecutors:      settings.GetWakeExecutors(),
			StoragePoolWriters: settings.GetStoragePoolWriters(),
			IdentityBinders:    settings.GetIdentityBinders(),
		}.Methods(svids)
	}
	if err != nil {
		return nil, err
	}
	if d := settings.GetServiceDelegation(); d != nil {
		methods, err = methods.WithConfiguredDelegation(d, identities, &environmentpb.EnvironmentService_ServiceDesc)
		if err != nil {
			return nil, err
		}
	}
	proxyRule, err := auth.Services([]string{peertls.RuntimeProxyURI})
	if err != nil {
		return nil, err
	}
	methods[environmentruntimepb.LifecycleAuthorityService_Check_FullMethodName] = proxyRule
	rpcHealth := health.NewServer()
	rpcHealth.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	api := API{
		methods: methods, management: service, authority: &lifecycleAuthority{namespace: namespace, records: records}, drain: newWatchDrain(),
		sharedHealth: rpcHealth, dispatcherReady: make(chan struct{}),
	}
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
	return &Server{watches: watches, policyHealth: policyHealth, rpcHealth: rpcHealth, proxy: proxy, api: api, rows: records}, nil
}

func (*Server) NeedLeaderElection() bool { return false }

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
	s.serving = true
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
	return err
}

type lifecycleAuthority struct {
	environmentruntimepb.UnimplementedLifecycleAuthorityServiceServer
	namespace string
	records   *recordstore.Store
}

func (a *lifecycleAuthority) Check(ctx context.Context, request *environmentruntimepb.LifecycleAuthorityServiceCheckRequest) (*environmentruntimepb.LifecycleAuthorityServiceCheckResponse, error) {
	f := request.GetFence()
	if f.GetHolder() == "" || f.ResourceVersion == "" || f.EnvironmentUid == "" || f.AssignmentGeneration == 0 {
		return nil, status.Error(codes.InvalidArgument, "incomplete lifecycle fence")
	}
	environment, err := a.records.GetByUID(ctx, a.namespace, f.EnvironmentUid)
	if errors.Is(err, recordstore.ErrNotFound) {
		return nil, status.Error(codes.FailedPrecondition, "lifecycle assignment superseded")
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "cannot read lifecycle attempt", err)
	}
	route := environment.Status.RuntimeAssignment
	if (f.EnvironmentName != "" && f.EnvironmentName != environment.Name) || string(environment.UID) != f.EnvironmentUid || environment.Revision != f.ResourceVersion || route == nil ||
		route.Admission != environmentapi.RuntimeDraining || route.AcceptedBootID == "" || uint64(route.Generation) != f.AssignmentGeneration {
		return nil, status.Error(codes.FailedPrecondition, "lifecycle assignment superseded")
	}
	if route.IncarnationUID != f.IncarnationUid || route.AcceptedBootID != f.AcceptedBootId {
		return nil, status.Error(codes.FailedPrecondition, "Runtime binding changed")
	}
	switch f.Operation {
	case environmentruntimepb.LifecycleFence_OPERATION_QUIESCE:
		if attempt := environment.Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != route.IncarnationUID {
			return nil, status.Error(codes.FailedPrecondition, "no matching quiesce attempt")
		}
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown lifecycle operation")
	}
	owned, err := a.records.CheckController(ctx, environment, f.Holder)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "cannot verify Environment owner", err)
	}
	if !owned {
		return nil, status.Error(codes.FailedPrecondition, "Environment ownership changed or expired")
	}
	return &environmentruntimepb.LifecycleAuthorityServiceCheckResponse{}, nil
}
