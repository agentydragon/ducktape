// Command thread-service serves the authored Thread log.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/notificationprovider"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/delivery"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/thread_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/thread_service/threadconfig"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const databaseEnv = "AGENTPLANE_THREAD_SERVICE_DATABASE_URL"

func main() {
	servicecmd.Command[*threadconfig.Settings]{Name: "thread-service", TelemetryName: "thread-service", DatabaseURLEnv: databaseEnv, Up: migrations.Up, Load: load, Run: run}.Main()
}

func load() (*threadconfig.Settings, error) {
	c := new(threadconfig.Settings)
	if err := protosettings.Load(os.Getenv("AGENTPLANE_THREAD_SERVICE_CONFIG_FILE"), c); err != nil {
		return nil, protosettings.Redact("Threads", err)
	}
	if err := identitycache.PeerFromConfig(c.GetPolicyService()).Validate(peertls.ThreadsURI); err != nil {
		return nil, err
	}
	if os.Getenv(databaseEnv) == "" {
		return nil, errors.New("missing Threads database URL")
	}
	return c, nil
}

func run(ctx context.Context, c *threadconfig.Settings) error {
	url := os.Getenv(databaseEnv)
	if err := migrate.Run(ctx, url, migrations.Up); err != nil {
		return err
	}
	db, err := postgres.Open(ctx, url, int(c.GetConnections()), int(c.GetConnections())/2)
	if err != nil {
		return err
	}
	defer db.Close()
	policy, ids, stop, err := identitycache.Connect(ctx, identitycache.PeerFromConfig(c.GetPolicyService()), identitycache.StandardGrace)
	if err != nil {
		return err
	}
	defer stop()
	var actionAdmin func(auth.Identity) bool
	if namespace := c.GetPolicyNamespace(); namespace != "" {
		health := watchhealth.New()
		watches := reader.NewWatches(health)
		feeds, err := reader.WatchIdentityPolicy(watches, policy, namespace, ids)
		if err != nil {
			return err
		}
		admins := adminaccess.NewIndex()
		reader.WatchRules(feeds, admins)
		watchCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); watches.Run(watchCtx) }()
		defer func() { health.MarkDraining(); cancel(); <-done }()
		actionAdmin = func(id auth.Identity) bool {
			return health.Available() && adminaccess.Granted(admins, reader.Identity{UID: id.UID}, resourcepb.AdminAccess_SERVICE_THREADS)
		}
	}
	subjects, err := policyservice.SVIDResolver(policy, c.GetNamespaces(), ids)
	if err != nil {
		return err
	}
	methods, err := rpc.Methods(subjects, ids, c.GetServiceDelegation())
	if err != nil {
		return err
	}
	security, err := listener.ServerCredentialsWithServices(c.GetRpc(), peertls.ThreadsURI)
	if err != nil {
		return err
	}
	timeout := c.GetRequestTimeout().AsDuration()
	reflectionRule, err := auth.AnySubject(subjects).AllowServiceCallers(auth.ReflectionCallers(c.GetServiceDelegation(), peertls.AppURI, peertls.ActionsURI))
	if err != nil {
		return err
	}
	methods[discovery.Method] = reflectionRule
	opts := append(methods.ServerOptions(timeout), grpctracing.ServerOption(), grpc.Creds(security))
	server := grpc.NewServer(append(append(opts, grpc.ChainUnaryInterceptor(actionstatus.Mark)), requestvalidation.ServerOptions()...)...)
	changes, err := wakeups.Listen(ctx, url, store.ChangesChannel)
	if err != nil {
		return fmt.Errorf("Threads PostgreSQL listener unavailable: %w", err)
	}
	defer changes.Close()
	pb.RegisterThreadServiceServer(server, &rpc.Service{Store: store.New(db, ids.LookupUID), ActionAdmin: actionAdmin, Changes: changes, Timeout: timeout, Lease: c.GetWatchLease().AsDuration()})
	if err := discovery.Register(server, &pb.ThreadService_ServiceDesc); err != nil {
		return err
	}
	h := health.NewServer()
	healthpb.RegisterHealthServer(server, h)
	stopGate := identitycache.GateHealth(ctx, h, ids.WaitCurrent)
	defer stopGate()
	l, err := netlistener.Open(c.GetRpc().GetListenAddress())
	if err != nil {
		return err
	}
	failed := make(chan error, 2)
	if d := c.GetDispatcher(); d != nil {
		if d.GetTls().GetClientUri() != peertls.ThreadsURI || d.GetTls().GetServerUri() != peertls.SessionDispatcherURI {
			return errors.New("dispatcher requires Threads client and Dispatcher server SVIDs")
		}
		conn, err := svidclient.Dial(d.GetTarget(), timeout, peertls.ClientTLSFromConfig(d.GetTls()))
		if err != nil {
			return err
		}
		defer conn.Close()
		provider := delivery.Provider{DB: db, Client: notificationprovider.Client{Dispatcher: dispatcherpb.NewSessionDispatcherServiceClient(conn)}}
		work, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		defer func() { cancel(); <-done }()
		go func() { defer close(done); failed <- provider.Run(work, d.GetReconcileTimeout().AsDuration()) }()
	}
	go func() { failed <- server.Serve(l) }()
	err = graceful.Wait(ctx, failed)
	h.Shutdown()
	drain, release := graceful.DrainContext(ctx)
	defer release()
	graceful.Stop(drain, server)
	return err
}
