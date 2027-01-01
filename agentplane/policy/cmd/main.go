// The Policy Controller's entry point.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	// Aliased: agentplane/net/listener is also `listener`.
	authlistener "github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/observability/otelsetup"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	policycontroller "github.com/agentydragon/ducktape/agentplane/policy/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/workloadprovisioner"
	"github.com/agentydragon/ducktape/agentplane/policy/policycontrollerconfig"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctrl.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))
	log := ctrl.Log.WithName("policy-controller")
	handled, err := migrateOnly()
	if err != nil {
		log.Error(err, "migration failed")
		os.Exit(1)
	}
	if handled {
		return
	}
	c, err := loadConfig()
	if err == nil {
		var shutdown func()
		shutdown, err = otelsetup.Init(context.Background(), "policy-controller")
		if err == nil {
			err = run(c)
			shutdown()
		}
	}
	if err != nil {
		log.Error(err, "controller failed")
		os.Exit(1)
	}
}

// migrateOnly serves `--migrate-only`: it applies the database's migrations with the same code as startup, without
// the serving settings, and reports whether it handled the invocation.
func migrateOnly() (bool, error) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return migrate.RunOnly(ctx, os.Args[1:], databaseURLEnv, identitystore.Up)
}

func run(c config) error {
	// Migrations run before any worker, listener or the manager starts.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	s := c.settings
	store, err := identitystore.Open(ctx, c.databaseURL, int(s.GetDatabaseMaxConnections()))
	if err != nil {
		return err
	}
	defer store.Close()
	expiry := bindingExpiryCollector{store: store}
	if err := ctrlmetrics.Registry.Register(expiry); err != nil {
		return err
	}
	defer ctrlmetrics.Registry.Unregister(expiry)
	if err := store.Listen(ctx); err != nil {
		return err
	}
	registrationChanges, unsubscribe, err := store.SubscribeRegistrations()
	if err != nil {
		return err
	}
	defer unsubscribe()
	var environments policyrpc.EnvironmentReader
	if peer := c.environmentService(); peer != nil {
		connection, err := svidclient.Dial(peer.GetTarget(), environmentRequestTimeout(peer), peertls.ClientTLSFromConfig(peer.GetTls()))
		if err != nil {
			return fmt.Errorf("dial EnvironmentService: %w", err)
		}
		defer connection.Close()
		environments = environmentpb.NewEnvironmentServiceClient(connection)
	}
	var mgr manager.Manager
	if k := s.GetKubernetes(); k != nil {
		mgr, err = setupKubernetes(s, k, store, registrationChanges)
		if err != nil {
			return err
		}
	}
	api, err := policyrpc.New(s.GetPolicyNamespace(), c.workloadNamespaces(), environments, s.GetReaderServices(), s.GetWriterServices(), s.GetPolicyManagerServices(), c.claimOwners(), store)
	if err != nil {
		return err
	}
	api.DirectServiceMethods = c.directServiceMethods()
	api.WatchWriteTimeout = s.GetWatchWriteTimeout().AsDuration()
	if err := api.ConfigureWorkloadWriters(c.workloadWriterNamespaces()); err != nil {
		return err
	}
	if err := api.ConfigureWorkloadResolution(c.workloadReaderNamespaces()); err != nil {
		return err
	}
	methods, err := api.Methods()
	if err != nil {
		return err
	}
	if d := s.GetServiceDelegation(); d != nil {
		if methods, err = methods.WithConfiguredDelegation(d, api, &policypb.PolicyService_ServiceDesc); err != nil {
			return fmt.Errorf("configure PolicyService delegation: %w", err)
		}
	}
	if methods[discovery.Method], err = api.ServicesOrWorkloads(auth.ReflectionCallers(s.GetServiceDelegation(), peertls.ActionsURI)); err != nil {
		return err
	}
	serverOptions := methods.ServerOptions(0)
	credentials, err := authlistener.ServerCredentialsWithServices(s.GetRpc(), peertls.PolicyControllerURI)
	if err != nil {
		return err
	}
	server := grpc.NewServer(append(append(slices.Clone(serverOptions), grpc.Creds(credentials), grpctracing.ServerOption(), grpc.ChainUnaryInterceptor(actionstatus.Mark)), requestvalidation.ServerOptions()...)...)
	policypb.RegisterPolicyServiceServer(server, api)
	if err := discovery.Register(server, &policypb.PolicyService_ServiceDesc); err != nil {
		return err
	}
	rpcListener, err := listener.Open(s.GetRpc().GetListenAddress())
	if err != nil {
		server.Stop()
		return err
	}
	defer rpcListener.Close()
	defer server.Stop()
	rpc := policyListener{server: server, listener: rpcListener}
	healthListener, err := listener.Open(s.GetHealthProbeBindAddress())
	if err != nil {
		return err
	}
	defer healthListener.Close()
	health := healthProbeServer(healthListener, map[string]healthz.Checker{"ping": healthz.Ping, "policy-informers": api.Readyz})
	if mgr != nil {
		for _, runnable := range []manager.Runnable{rpc, health} {
			if err := mgr.Add(runnable); err != nil {
				return err
			}
		}
		return mgr.Start(ctx)
	}

	runnables := []manager.Runnable{rpc, health}
	if s.GetMetricsBindAddress() != "0" {
		metricsListener, err := listener.Open(s.GetMetricsBindAddress())
		if err != nil {
			return err
		}
		defer metricsListener.Close()
		mux := http.NewServeMux()
		mux.Handle("/metrics", promhttp.HandlerFor(ctrlmetrics.Registry, promhttp.HandlerOpts{}))
		runnables = append(runnables, httpEndpoint("metrics", metricsListener, mux))
	}
	group, ctx := errgroup.WithContext(ctx)
	for _, runnable := range runnables {
		group.Go(func() error { return runnable.Start(ctx) })
	}
	group.Go(func() error {
		return policycontroller.RunCatalogExpiry(ctx, store, bindingSweepInterval(s))
	})
	return group.Wait()
}

// setupKubernetes builds the manager and its controllers. registrationChanges wakes the registration provisioner.
func setupKubernetes(
	s *policycontrollerconfig.Settings, k *policycontrollerconfig.Kubernetes, store *identitystore.Store, registrationChanges <-chan struct{},
) (manager.Manager, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, err
	}
	only := func(namespaces ...string) map[string]cache.Config {
		out := map[string]cache.Config{}
		for _, ns := range namespaces {
			out[ns] = cache.Config{}
		}
		return out
	}
	byObject := map[client.Object]cache.ByObject{}
	issuance := k.GetWorkloadIssuance()
	if issuance != nil {
		// The Certificates it creates for registrations, in the namespaces it issues for.
		byObject[issuer.NewCertificate()] = cache.ByObject{Namespaces: only(issuance.GetNamespaces()...)}
	}
	config, err := ctrl.GetConfig()
	if err != nil {
		return nil, err
	}
	config.WrapTransport = observability.WrapHTTPTransport(config.WrapTransport)
	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: s.GetMetricsBindAddress()},
		// Served below on a listener that may be inherited ("fd:N"); the manager's own only binds an address.
		HealthProbeBindAddress: "0",
		// Replicas take turns: only the Lease holder reconciles.
		LeaderElection:          true,
		LeaderElectionID:        "agentplane-policy-controller",
		LeaderElectionNamespace: s.GetPolicyNamespace(),
		Cache:                   cache.Options{ByObject: byObject},
	})
	if err != nil {
		return nil, err
	}
	sweepInterval := bindingSweepInterval(s)
	if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
		return policycontroller.RunCatalogExpiry(ctx, store, sweepInterval)
	})); err != nil {
		return nil, err
	}
	if issuance != nil {
		certificateReady := make(chan struct{}, 1)
		certificateWatcher, err := workloadprovisioner.NewCertificateReadinessWatcher(mgr.GetCache(), certificateReady)
		if err != nil {
			return nil, err
		}
		if err := mgr.Add(certificateWatcher); err != nil {
			return nil, err
		}
		provisioner, err := workloadprovisioner.NewDriver(policyrpc.IssuerRecords(store), sweepInterval, registrationChanges, certificateReady, issuance.GetNamespaces(), mgr.GetClient(), mgr.GetAPIReader(), issuance.GetIssuer())
		if err != nil {
			return nil, err
		}
		if err := mgr.Add(provisioner); err != nil {
			return nil, err
		}
	}
	return mgr, nil
}

// healthProbeServer serves /healthz and /readyz, with per-check subpaths, the way the manager's own probe server does.
func healthProbeServer(l net.Listener, readiness map[string]healthz.Checker) *manager.Server {
	mux := http.NewServeMux()
	for path, handler := range map[string]http.Handler{
		"/healthz": &healthz.Handler{Checks: map[string]healthz.Checker{"ping": healthz.Ping}},
		"/readyz":  &healthz.Handler{Checks: readiness},
	} {
		mux.Handle(path, http.StripPrefix(path, handler))
		mux.Handle(path+"/", http.StripPrefix(path, handler))
	}
	return httpEndpoint("health probe", l, mux)
}

func httpEndpoint(name string, l net.Listener, mux *http.ServeMux) *manager.Server {
	// The header deadline matches controller-runtime's own probe server.
	return &manager.Server{
		Name:     name,
		Server:   &http.Server{Handler: mux, ReadHeaderTimeout: 32 * time.Second},
		Listener: l,
	}
}

// Read watches run on every replica; only the reconciler participates in leader election.
type policyListener struct {
	server   *grpc.Server
	listener net.Listener
}

func (policyListener) NeedLeaderElection() bool { return false }
func (p policyListener) Start(ctx context.Context) error {
	serveErrors := make(chan error, 1)
	go func() {
		if err := p.server.Serve(p.listener); err != nil && ctx.Err() == nil {
			serveErrors <- err
		}
	}()
	defer func() {
		// Calls in flight (including CreateIdentity mutations) get time to finish on a roll.
		stopping, cancel := graceful.DrainContext(ctx)
		defer cancel()
		graceful.Stop(stopping, p.server)
		_ = p.listener.Close()
	}()
	select {
	case <-ctx.Done():
		return nil
	case err := <-serveErrors:
		return err
	}
}
