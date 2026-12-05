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
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/issuer"
	"github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policycontroller "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/workloadprovisioner"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctrl.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))
	log := ctrl.Log.WithName("policy-controller")
	handled, err := runHandoffFixtureCommand(os.Args[1:])
	if err != nil {
		log.Error(err, "fixture handoff failed")
		os.Exit(1)
	}
	if handled {
		return
	}
	handled, err = migrateOnly()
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
		shutdown, err = observability.Init(context.Background(), "policy-controller")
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
	store, err := identitystore.Open(ctx, c.DatabaseURL, c.DatabaseMaxConnections)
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
	var registrationChanges <-chan struct{}
	if c.WorkloadRegistrations == databaseWorkloadRegistrations {
		if err := store.StartPostgresWorkloadRegistrations(ctx); err != nil {
			return fmt.Errorf("start PostgreSQL workload registrations: %w", err)
		}
		changes, unsubscribe, err := store.SubscribeRegistrations()
		if err != nil {
			return err
		}
		defer unsubscribe()
		registrationChanges = changes
	}
	var environments policyrpc.EnvironmentReader
	if peer := c.EnvironmentService; peer != nil {
		connection, err := bearer.Dial(peer.Target, "", time.Duration(peer.RequestTimeoutSeconds*float64(time.Second)), &peer.TLS)
		if err != nil {
			return fmt.Errorf("dial EnvironmentService: %w", err)
		}
		defer connection.Close()
		environments = environmentpb.NewEnvironmentServiceClient(connection)
	}
	var mgr manager.Manager
	var objects client.WithWatch
	if c.KubernetesEnabled {
		mgr, objects, environments, err = setupKubernetes(c, store, environments, registrationChanges)
		if err != nil {
			return err
		}
	}
	api, err := policyrpc.New(c.PolicyNamespace, c.WorkloadNamespaces, objects, environments, c.ReaderServices, c.WriterServices, c.PolicyManagerServices, c.ClaimOwners, store)
	if err != nil {
		return err
	}
	if c.WorkloadRegistrations == databaseWorkloadRegistrations {
		api.EnableWorkloadAuthoritySelection()
	}
	enableHandoffFixture(api)
	if err := api.ConfigureWorkloadWriters(c.WorkloadWriterNamespaces); err != nil {
		return err
	}
	if err := api.ConfigureWorkloadResolution(c.WorkloadReaderNamespaces); err != nil {
		return err
	}
	methods, err := api.Methods()
	if err != nil {
		return err
	}
	serverOptions := methods.ServerOptions(0)
	credentials, err := c.GRPCTLS.Credentials(peertls.PolicyControllerURI)
	if err != nil {
		return err
	}
	server := grpc.NewServer(append(slices.Clone(serverOptions), grpc.Creds(credentials), observability.GRPCServerOption())...)
	policypb.RegisterPolicyServiceServer(server, api)
	rpcListener, err := listener.Open(c.GRPCTLS.Listen)
	if err != nil {
		server.Stop()
		return err
	}
	defer rpcListener.Close()
	defer server.Stop()
	rpc := policyListener{server: server, listener: rpcListener}
	healthListener, err := listener.Open(c.HealthProbeBindAddress)
	if err != nil {
		return err
	}
	defer healthListener.Close()
	health := healthProbeServer(healthListener, map[string]healthz.Checker{"ping": healthz.Ping, "policy-informers": api.Readyz})
	if mgr != nil {
		for _, runnable := range []manager.Runnable{api, rpc, health} {
			if err := mgr.Add(runnable); err != nil {
				return err
			}
		}
		return mgr.Start(ctx)
	}

	runnables := []manager.Runnable{rpc, health}
	if c.MetricsBindAddress != "0" {
		metricsListener, err := listener.Open(c.MetricsBindAddress)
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
		return policycontroller.RunCatalogExpiry(ctx, store, time.Duration(c.BindingSweepIntervalSeconds)*time.Second)
	})
	return group.Wait()
}

// setupKubernetes builds the manager and its controllers. It returns environments, or without it, the reader of
// Sandbox custom resources that stands in for EnvironmentService. registrationChanges wakes the PostgreSQL
// registration provisioner; it is nil for native registrations.
func setupKubernetes(
	c config, store *identitystore.Store, environments policyrpc.EnvironmentReader, registrationChanges <-chan struct{},
) (manager.Manager, client.WithWatch, policyrpc.EnvironmentReader, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, nil, nil, err
	}
	if err := policyapi.AddToScheme(scheme); err != nil {
		return nil, nil, nil, err
	}
	if err := sandboxapi.AddToScheme(scheme); err != nil {
		return nil, nil, nil, err
	}
	ours := labels.SelectorFromSet(labels.Set{
		policycontroller.ManagedByLabel:     policycontroller.FieldManager,
		policycontroller.PolicyNamespaceLbl: c.PolicyNamespace,
	})
	only := func(namespaces ...string) map[string]cache.Config {
		out := map[string]cache.Config{}
		for _, ns := range namespaces {
			out[ns] = cache.Config{}
		}
		return out
	}
	// The cache holds the Kubernetes account and credential inputs and the native bindings
	// carrying this controller's label. PolicyService reads its policy records from PostgreSQL.
	byObject := map[client.Object]cache.ByObject{
		&corev1.ServiceAccount{}:     {Namespaces: only(append(slices.Clone(c.SubjectNamespaces), c.AccountsNamespace)...)},
		&rbacv1.RoleBinding{}:        {Label: ours},
		&rbacv1.ClusterRoleBinding{}: {Label: ours},
	}
	if len(c.WorkloadNamespaces) != 0 {
		if err := workloadapi.AddToScheme(scheme); err != nil {
			return nil, nil, nil, err
		}
	}
	issuesWorkloadCredentials := c.WorkloadIssuer != ""
	databaseRegistrations := c.WorkloadRegistrations == databaseWorkloadRegistrations
	if issuesWorkloadCredentials {
		// Its records and the Certificates it creates for them, in the namespaces it issues for.
		byObject[issuer.NewCertificate()] = cache.ByObject{Namespaces: only(c.WorkloadNamespaces...)}
		if !databaseRegistrations {
			byObject[&workloadapi.WorkloadCredential{}] = cache.ByObject{Namespaces: only(c.WorkloadNamespaces...)}
		}
	}
	config, err := ctrl.GetConfig()
	if err != nil {
		return nil, nil, nil, err
	}
	config.WrapTransport = observability.WrapHTTPTransport(config.WrapTransport)
	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: c.MetricsBindAddress},
		// Served below on a listener that may be inherited ("fd:N"); the manager's own only binds an address.
		HealthProbeBindAddress: "0",
		// Replicas take turns: only the Lease holder reconciles.
		LeaderElection:          true,
		LeaderElectionID:        "agentplane-policy-controller",
		LeaderElectionNamespace: c.PolicyNamespace,
		Cache:                   cache.Options{ByObject: byObject},
	})
	if err != nil {
		return nil, nil, nil, err
	}
	objects, err := client.NewWithWatch(config, client.Options{Scheme: scheme})
	if err != nil {
		return nil, nil, nil, err
	}
	if environments == nil {
		environments = policyrpc.KubernetesEnvironments(objects)
	}
	sweepInterval := time.Duration(c.BindingSweepIntervalSeconds) * time.Second
	reconciler := &policycontroller.Reconciler{
		Client:              mgr.GetClient(),
		APIReader:           mgr.GetAPIReader(),
		PolicyNamespace:     c.PolicyNamespace,
		SubjectNamespaces:   c.SubjectNamespaces,
		AccountsNamespace:   c.AccountsNamespace,
		Policies:            store,
		PolicySweepInterval: sweepInterval,
		Environments:        environments,
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		return nil, nil, nil, err
	}
	if issuesWorkloadCredentials && databaseRegistrations {
		open := func(ctx context.Context) (workloadprovisioner.AuthorityRecords, error) {
			return policyrpc.OpenPostgresIssuerRecords(ctx, store)
		}
		provisioner, err := workloadprovisioner.NewDriver(open, sweepInterval, registrationChanges, c.WorkloadNamespaces, mgr.GetClient(), mgr.GetAPIReader(), c.WorkloadIssuer)
		if err != nil {
			return nil, nil, nil, err
		}
		if err := mgr.Add(provisioner); err != nil {
			return nil, nil, nil, err
		}
	} else if issuesWorkloadCredentials {
		workloadCredentials := &issuer.Reconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Issuer: c.WorkloadIssuer}
		if err := configureHandoffFixtureIssuer(c, mgr, workloadCredentials, store, sweepInterval); err != nil {
			return nil, nil, nil, err
		}
		if err := workloadCredentials.SetupWithManager(mgr); err != nil {
			return nil, nil, nil, err
		}
	}
	return mgr, objects, environments, nil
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

// shutdownGrace bounds how long open calls may finish once the process is told to stop.
const shutdownGrace = 5 * time.Second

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
		// Calls in flight (including CreateIdentity mutations) get shutdownGrace to finish on a roll.
		stopping, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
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
