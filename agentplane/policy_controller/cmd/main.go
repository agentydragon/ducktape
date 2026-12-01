// The Policy Controller's entry point.
package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/go-logr/logr"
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
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	egressapi "github.com/agentydragon/ducktape/agentplane/egress/api/v1alpha1"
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
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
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
	ctx := ctrl.SetupSignalHandler()
	store, err := identitystore.Open(ctx, c.DatabaseURL, c.DatabaseMaxConnections)
	if err != nil {
		return err
	}
	defer store.Close()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return err
	}
	if err := policyapi.AddToScheme(scheme); err != nil {
		return err
	}
	if err := sandboxapi.AddToScheme(scheme); err != nil {
		return err
	}
	if err := egressapi.AddToScheme(scheme); err != nil {
		return err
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
	// The cache holds only what the controller reads: its own namespace's policy objects and
	// EgressCredentials, the subject and accounts namespaces' ServiceAccounts, and the native bindings
	// carrying its label.
	byObject := map[client.Object]cache.ByObject{
		&policyapi.PolicySet{}:             {Namespaces: only(c.PolicyNamespace)},
		&policyapi.PolicyBinding{}:         {Namespaces: only(c.PolicyNamespace)},
		&policyapi.KubernetesRoleSet{}:     {Namespaces: only(c.PolicyNamespace)},
		&policyapi.ServiceAccountGrant{}:   {Namespaces: only(c.PolicyNamespace)},
		&policyapi.ManagedServiceAccount{}: {Namespaces: only(c.PolicyNamespace)},
		&egressapi.EgressCredential{}:      {Namespaces: only(c.PolicyNamespace)},
		&corev1.ServiceAccount{}:           {Namespaces: only(append(slices.Clone(c.SubjectNamespaces), c.AccountsNamespace)...)},
		&rbacv1.RoleBinding{}:              {Label: ours},
		&rbacv1.ClusterRoleBinding{}:       {Label: ours},
	}
	issuesWorkloadCredentials := c.WorkloadIssuer != ""
	if issuesWorkloadCredentials {
		if err := workloadapi.AddToScheme(scheme); err != nil {
			return err
		}
		// Its records and the Certificates it creates for them, in the namespaces it issues for.
		byObject[&workloadapi.WorkloadCredential{}] = cache.ByObject{Namespaces: only(c.WorkloadNamespaces...)}
		byObject[issuer.NewCertificate()] = cache.ByObject{Namespaces: only(c.WorkloadNamespaces...)}
	}
	config := ctrl.GetConfigOrDie()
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
		return err
	}
	objects, err := client.NewWithWatch(config, client.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	// The database serves the Identity record only in `identity_store: database`; then its change listener must be up.
	var records *identitystore.Store
	if c.IdentityStore == identityStoreDatabase {
		if err := store.Listen(ctx); err != nil {
			return err
		}
		records = store
	}
	api, err := policyrpc.New(c.PolicyNamespace, c.WorkloadNamespaces, objects, c.ReaderServices, c.WriterServices, c.PolicyManagerServices, c.ClaimOwners, records)
	if err != nil {
		return err
	}
	// Its Watch informers; the gRPC listener's streams wait for their first sync.
	if err := mgr.Add(api); err != nil {
		return err
	}
	// Repairs what DeleteIdentity's cascade missed; the replica holding the database lease runs it. Every mode has
	// the database: Open above runs before anything else, whatever identity_store says.
	sweepInterval := time.Duration(c.BindingSweepIntervalSeconds) * time.Second
	if err := mgr.Add(policyrpc.BindingSweeper{Service: api, Singleton: store.Singleton("binding-sweeper", sweepInterval)}); err != nil {
		return err
	}
	methods, err := api.Methods()
	if err != nil {
		return err
	}
	serverOptions := methods.ServerOptions(0)
	register := func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, api)
	}
	credentials, err := c.GRPCTLS.Credentials(peertls.PolicyControllerURI)
	if err != nil {
		return err
	}
	server := grpc.NewServer(append(slices.Clone(serverOptions), grpc.Creds(credentials), observability.GRPCServerOption())...)
	register(server)
	rpcListener, err := listener.Open(c.GRPCTLS.Listen)
	if err != nil {
		server.Stop()
		return err
	}
	if err := mgr.Add(policyListener{server: server, listener: rpcListener}); err != nil {
		server.Stop()
		_ = rpcListener.Close()
		return err
	}
	reconciler := &policycontroller.Reconciler{
		Client:            mgr.GetClient(),
		APIReader:         mgr.GetAPIReader(),
		PolicyNamespace:   c.PolicyNamespace,
		SubjectNamespaces: c.SubjectNamespaces,
		AccountsNamespace: c.AccountsNamespace,
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		return err
	}
	if issuesWorkloadCredentials {
		workloadCredentials := &issuer.Reconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Issuer: c.WorkloadIssuer}
		if err := workloadCredentials.SetupWithManager(mgr); err != nil {
			return err
		}
	}
	healthListener, err := listener.Open(c.HealthProbeBindAddress)
	if err != nil {
		return err
	}
	readiness := map[string]healthz.Checker{"ping": healthz.Ping, "policy-informers": api.Readyz}
	if err := mgr.Add(healthProbeServer(healthListener, readiness)); err != nil {
		_ = healthListener.Close()
		return err
	}
	return mgr.Start(ctx)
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
	// The header deadline matches controller-runtime's own probe server.
	return &manager.Server{
		Name:     "health probe",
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
