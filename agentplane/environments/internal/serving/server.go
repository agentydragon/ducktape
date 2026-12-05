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
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	environmentservice "github.com/agentydragon/ducktape/agentplane/environments/internal/service"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyworkload "github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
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
	config       Config
	server       *grpc.Server
	watches      *reader.Watches
	policyHealth *watchhealth.Health
	rpcHealth    *health.Server
	proxy        *runtimeProxy
	// rows answers Sandbox reads when set.
	rows    *recordstore.Store
	mu      sync.RWMutex
	address string
	serving bool
}

// New validates local credentials before the manager starts. All API reads used by RPCs bypass
// the manager's leader-scoped caches, including watch streams and authorization conflict retries.
// Every Identity reader resolves Identities from the PolicyService view identities, which the caller runs.
// records receives each Sandbox the service writes; nil while the record store is off. With serveRecords, a
// listening records also answers Get, List and Watch, and with authoritative it holds the Sandbox records, which
// mutations and resume write.
func New(
	c Config, namespace string, apiConfig *rest.Config, scheme *runtime.Scheme, policy policypb.PolicyServiceClient,
	identities *identitycache.Cache, claims *sandboxclaims.Owner, records *recordstore.Store,
	serveRecords, authoritative bool,
) (*Server, error) {
	if identities == nil {
		return nil, errors.New("EnvironmentService needs a PolicyService Identity view")
	}
	if err := c.Validate(); err != nil {
		return nil, err
	}
	credentials, err := c.RPC.ServerCredentialsWithServices(peertls.SandboxControllerURI)
	if err != nil {
		return nil, fmt.Errorf("EnvironmentService listener TLS: %w", err)
	}
	objects, err := client.NewWithWatch(apiConfig, client.Options{Scheme: scheme})
	if err != nil {
		return nil, err
	}
	inspector, err := requester.NewPolicyService(policy)
	if err != nil {
		return nil, err
	}
	svids, err := policyworkload.SVIDResolver(policy, []string{namespace})
	if err != nil {
		return nil, err
	}
	policyHealth := watchhealth.New()
	watches := reader.NewWatches(policyHealth)
	policyWatches, err := reader.WatchPolicy(watches, policy, c.PolicyNamespace, identities)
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
		WakeServiceCallers:     c.WakeServiceCallers,
		OperatorServiceCallers: c.ServiceOperators,
		Records:                records,
		AuthoritativeRecords:   authoritative,
	})
	if err != nil {
		return nil, err
	}
	var rows *recordstore.Store
	if serveRecords {
		rows = records
	}
	var proxy *runtimeProxy
	if c.RuntimeProxy != nil {
		proxy, err = newRuntimeProxy(*c.RuntimeProxy, namespace, apiConfig, scheme, identities, rows)
		if err != nil {
			return nil, fmt.Errorf("Runtime proxy: %w", err)
		}
	}
	serviceOptions := environmentservice.Options{
		Claims: claims, Records: records, ServeRecords: serveRecords, AuthoritativeRecords: authoritative, WorkloadInspector: inspector,
		ServiceReaders: sets.New(c.ServiceReaders...), ServiceManagers: sets.New(c.ServiceManagers...),
		ServiceLaunchers: sets.New(c.ServiceLaunchers...), WakeExecutors: sets.New(c.WakeExecutors...),
		TemplateWriters: sets.New(c.TemplateWriters...),
	}
	if proxy != nil {
		serviceOptions.RuntimeDiagnostics = proxy.server
	}
	service, err := environmentservice.New(namespace, objects, identities, c.RuntimeCatalog, manager, serviceOptions)
	if err != nil {
		return nil, err
	}
	methods, err := environmentservice.WithServiceCallers(environmentservice.Methods(svids), c.ServiceReaders, c.ServiceManagers, c.ServiceLaunchers, c.ServiceOperators, c.WakeExecutors)
	if err != nil {
		return nil, err
	}
	methods, err = environmentservice.WithTemplateWriters(methods, c.TemplateWriters)
	if err != nil {
		return nil, err
	}
	if d := c.ServiceDelegation; d != nil {
		methods, err = methods.WithServiceDelegation(d.Methods, d.Actors, identities)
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
	}
	options := append(allMethods.ServerOptions(0), grpc.Creds(credentials), observability.GRPCServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}))
	server := grpc.NewServer(options...)
	environmentpb.RegisterEnvironmentServiceServer(server, service)
	if proxy != nil {
		proxy.server.RegisterProxy(server)
		proxy.server.RegisterExecutor(server)
	}
	rpcHealth := health.NewServer()
	rpcHealth.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	healthpb.RegisterHealthServer(server, rpcHealth)
	return &Server{
		config: c, server: server, watches: watches, policyHealth: policyHealth, rpcHealth: rpcHealth, proxy: proxy, rows: rows,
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
	if s.rows != nil {
		return s.rows.Ready()
	}
	return nil
}

func (s *Server) Start(ctx context.Context) error {
	listener, err := netlistener.Open(s.config.RPC.ListenAddress)
	if err != nil {
		return fmt.Errorf("EnvironmentService listen: %w", err)
	}
	defer listener.Close()
	// Row changes and LISTEN connection changes re-evaluate gRPC health.
	var rowsChanged <-chan struct{}
	if s.rows != nil {
		signal, stop, err := s.rows.Subscribe()
		if err != nil {
			return err
		}
		defer stop()
		rowsChanged = signal
	}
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
			proxyErr = s.proxy.run(ctx)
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
	closing, release := context.WithTimeout(context.Background(), 5*time.Second)
	defer release()
	graceful.Stop(closing, s.server)
	return err
}
