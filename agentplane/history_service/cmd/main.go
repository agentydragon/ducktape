// Command history-service accepts Session journals through the ingress (agentplane/docs/runner_control.md § Event
// ingress), serves retained Session history, and folds it into Threads.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"

	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/sessionaccess"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"

	"github.com/agentydragon/ducktape/agentplane/journal/stats"
	statspb "github.com/agentydragon/ducktape/agentplane/journal/stats/journalstatspb"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus"
	"github.com/agentydragon/ducktape/agentplane/proto/migrationspb"

	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	session_ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/ingress"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/migrations"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/projection"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/reads"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy/workloadclient/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"
)

const (
	// Journal writers heartbeat on an idle call every 10 s (session_ingress.proto).
	ingressSilenceLimit = 30 * time.Second
)

// readOnly is the database URL with sessions that refuse writes, so the read API cannot write.
func readOnly(databaseURL string) (string, error) {
	target, err := url.Parse(databaseURL)
	if err != nil {
		return "", errors.New("database_url is not a URL")
	}
	query := target.Query()
	if query.Has("options") {
		return "", errors.New("database_url must not set options")
	}
	query.Set("options", "-c default_transaction_read_only=on")
	target.RawQuery = query.Encode()
	return target.String(), nil
}

func openDatabase(ctx context.Context, databaseURL string, connections int) (*sql.DB, error) {
	db, err := postgres.Open(ctx, databaseURL, connections, connections/2)
	if err != nil {
		return nil, fmt.Errorf("History Service PostgreSQL unavailable: %w", err)
	}
	return db, nil
}

// Inventory and settlement need only the database secret. Compaction also loads
// the deployed packing profile and identifies itself as history-repack.
func openMaintenanceDatabase(ctx context.Context) (*sql.DB, error) {
	databaseURL, err := requiredDatabaseURL()
	if err != nil {
		return nil, err
	}
	return openDatabase(ctx, databaseURL, 2)
}

func openDatabaseWithApplicationName(ctx context.Context, databaseURL string, connections int, applicationName string) (*sql.DB, error) {
	target, err := url.Parse(databaseURL)
	if err != nil {
		return nil, errors.New("database_url is not a URL")
	}
	query := target.Query()
	query.Set("application_name", applicationName)
	target.RawQuery = query.Encode()
	return openDatabase(ctx, target.String(), connections)
}

// run serves on the configured addresses, authenticating workload certificates through PolicyService.
func run(ctx context.Context, c config) error {
	if err := migrate.Run(ctx, c.databaseURL, migrations.Schema(background.OptionsFromConfig(c.settings.GetBackgroundMigrations())).Up, migrate.WithMigrationTimeout(c.migrationTimeout())); err != nil {
		return err
	}
	rpcListener, err := netlistener.Open(c.settings.GetRpc().GetListenAddress())
	if err != nil {
		return err
	}
	defer rpcListener.Close()
	policyClient, identities, stopIdentities, err := identitycache.Connect(ctx, c.policyService(), identitycache.StandardGrace)
	if err != nil {
		return err
	}
	defer stopIdentities()
	if c.settings.GetPolicyNamespace() == "" {
		return serve(ctx, c, rpcListener, policyClient, identities, nil)
	}
	health := watchhealth.New()
	watches := reader.NewWatches(health)
	policy, err := reader.WatchPolicy(watches, policyClient, c.settings.GetPolicyNamespace(), identities)
	if err != nil {
		return err
	}
	rules := sessionaccess.NewIndex()
	reader.WatchRules(policy, rules)
	go watches.Run(ctx)
	defer health.MarkDraining()
	return serve(ctx, c, rpcListener, policyClient, identities, func(caller reader.Identity) sessionaccess.Scope {
		if !health.Available() {
			return sessionaccess.Resolve(nil, caller)
		}
		return sessionaccess.Resolve(rules, caller)
	})
}

// identityView resolves Identity names for SVID resolution and delegation, and says when it first can.
type identityView interface {
	auth.IdentityUIDReader
	WaitCurrent(ctx context.Context) error
}

// serve answers the read API and journal ingress on one native gRPC listener until ctx ends. It reports SERVING only
// once identities can answer: a workload that connected earlier would be refused as UNAVAILABLE.
func serve(ctx context.Context, c config, rpcListener net.Listener, policyClient policypb.PolicyServiceClient, identities identityView, resolve func(reader.Identity) sessionaccess.Scope) error {
	ingressSettings := c.settings.GetIngress()
	svids, err := policyservice.SVIDResolver(policyClient, ingressSettings.GetWriterNamespaces())
	if err != nil {
		return err
	}
	// Schema initialization precedes the runtime pools; the read API's pool never writes.
	readURL, err := readOnly(c.databaseURL)
	if err != nil {
		return err
	}
	readDB, err := openDatabase(ctx, readURL, 6)
	if err != nil {
		return err
	}
	defer readDB.Close()
	foldDB, err := openDatabase(ctx, c.databaseURL, 4)
	if err != nil {
		return err
	}
	defer foldDB.Close()
	ingressDB, err := openDatabase(ctx, c.databaseURL, 12)
	if err != nil {
		return err
	}
	defer ingressDB.Close()
	migrationDB, err := openDatabase(ctx, c.databaseURL, 2)
	if err != nil {
		return err
	}
	defer migrationDB.Close()
	migrationRunner, err := migrations.Background.Runner(migrationDB, background.OptionsFromConfig(c.settings.GetBackgroundMigrations()))
	if err != nil {
		return fmt.Errorf("configure History background migrations: %w", err)
	}
	hub, err := wakeups.Listen(ctx, c.databaseURL, storage.ChannelHistory, projection.ChannelSummaries, storage.ChannelSessions)
	if err != nil {
		return fmt.Errorf("History Service PostgreSQL listener unavailable: %w", err)
	}
	defer hub.Close()

	meter := otel.Meter("agentplane/history-service")
	appendMetrics, err := storage.NewAppendMetrics(meter)
	if err != nil {
		return fmt.Errorf("configure History append metrics: %w", err)
	}
	ingressOptions := storage.Options{
		SettleDeltas:        ingressSettings.GetSettleDeltas(),
		SamplerServiceActor: ingressSettings.GetSamplerServiceActor(),
		AppendMetrics:       appendMetrics,
	}
	history := storage.NewStore(readDB, storage.Options{
		SamplerServiceActor: ingressSettings.GetSamplerServiceActor(),
		AppendMetrics:       appendMetrics,
	})
	if actor := ingressSettings.GetSamplerServiceActor(); actor != "" {
		backlog, err := projection.RegisterSamplerFoldBacklog(meter, readDB, actor, c.requestTimeout())
		if err != nil {
			return fmt.Errorf("configure Sampler fold backlog: %w", err)
		}
		defer backlog.Unregister()
	}
	service := rpc.NewService(rpc.Options{
		Access:         resolve,
		Reader:         &reads.Reader{DB: readDB, History: history, NativeFrameReadBatchSize: int(c.settings.GetNativeFrameReadBatchSize())},
		Wakeups:        hub,
		RequestTimeout: c.requestTimeout(), WatchLease: c.watchLease(),
	})
	methods := auth.HealthMethods()
	// A watch or follow carries no deadline of its own, so the request timeout bounds its admission.
	historyMethods := rpc.Methods(svids)
	if callers := c.settings.GetReaderServiceCallers(); len(callers) > 0 {
		historyMethods, err = historyMethods.WithServiceCallers(rpc.ReadMethods(), callers)
		if err != nil {
			return fmt.Errorf("configure History service readers: %w", err)
		}
	}
	if settings := c.settings.GetServiceDelegation(); settings != nil {
		delegation := auth.ServiceDelegationFromConfig(settings)
		historyMethods, err = historyMethods.WithServiceDelegation(delegation.Methods, delegation.Actors, identities)
		if err != nil {
			return fmt.Errorf("configure History service delegation: %w", err)
		}
	}
	maps.Copy(methods, historyMethods)
	appRule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		return err
	}
	methods[statspb.JournalStatsService_Measure_FullMethodName] = appRule
	methods[migrationspb.MigrationService_WatchMigrations_FullMethodName] = appRule
	placementRule, err := auth.Services([]string{peertls.SessionsURI})
	if err != nil {
		return err
	}
	methods[session_ingresspb.NativeJournalPlacement_TransferSealed_FullMethodName] = placementRule
	// Runner writes resolve a live workload SVID; central sampler writes use their exact service actor.
	pushRule := auth.AnySubject(svids)
	if sampler := ingressSettings.GetSamplerServiceActor(); sampler != "" {
		maintenance, err := auth.Services([]string{sampler})
		if err != nil {
			return fmt.Errorf("configure Sampler journal maintenance caller: %w", err)
		}
		methods[session_ingresspb.SamplerJournalRetention_GetProtection_FullMethodName] = maintenance
		methods[session_ingresspb.SamplerJournalRetention_ProtectPrefix_FullMethodName] = maintenance
		if pushRule, err = pushRule.AllowServiceCallers([]string{sampler}); err != nil {
			return fmt.Errorf("configure sampler service caller: %w", err)
		}
		if pushRule, err = pushRule.AllowServiceDelegationFrom(
			[]auth.ServiceDelegator{{SPIFFEID: sampler}}, identities,
		); err != nil {
			return fmt.Errorf("configure sampler service delegation: %w", err)
		}
	}
	methods[session_ingresspb.SessionJournalIngress_Push_FullMethodName] = pushRule
	options := append(methods.ServerOptions(c.requestTimeout()), observability.GRPCServerOption(),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime: 30 * time.Second, PermitWithoutStream: false,
		}))
	security, err := listener.ServerCredentialsWithServices(c.settings.GetRpc(), peertls.HistoryIngressURI)
	if err != nil {
		return err
	}
	options = append(options, grpc.Creds(security))
	server := grpc.NewServer(options...)
	statspb.RegisterJournalStatsServiceServer(server, stats.History(readDB))
	schemaVersions, err := migrations.Schema(background.OptionsFromConfig(c.settings.GetBackgroundMigrations())).Provider(readDB)
	if err != nil {
		return fmt.Errorf("configure History migration status: %w", err)
	}
	migrationspb.RegisterMigrationServiceServer(server, migrationstatus.New(readDB, schemaVersions, migrations.Background,
		c.settings.GetBackgroundMigrations(), ctx.Done()))
	historypb.RegisterHistoryServiceServer(server, service)
	healthServer := health.NewServer()
	stopGate := identitycache.GateHealth(ctx, healthServer, identities.WaitCurrent)
	defer stopGate()
	healthpb.RegisterHealthServer(server, healthServer)
	if ingressSettings.GetEventBlockWrites() {
		ingressOptions.EventPackers, err = eventPackers(ingressSettings)
		if err != nil {
			return fmt.Errorf("configure History event blocks: %w", err)
		}
	}
	ingressHistory := storage.NewStore(ingressDB, ingressOptions)
	session_ingresspb.RegisterNativeJournalPlacementServer(server, &ingress.NativeJournalPlacement{
		History: ingressHistory, RequestTimeout: c.requestTimeout(),
	})
	session_ingresspb.RegisterSamplerJournalRetentionServer(server, &ingress.SamplerJournalRetention{
		History: ingressHistory, RequestTimeout: c.requestTimeout(), AllowProtect: ingressSettings.GetAllowSamplerProtection(),
	})
	var placement dispatcherpb.JournalAuthorizationClient
	if cfg := c.settings.GetJournalPlacement(); cfg != nil {
		tls := peertls.ClientTLSFromConfig(cfg.GetTls())
		if tls == nil || tls.ServerURI != peertls.SessionDispatcherURI {
			return fmt.Errorf("journal placement requires Dispatcher TLS")
		}
		if err := tls.ValidateCaller(peertls.HistoryIngressURI); err != nil {
			return err
		}
		conn, err := svidclient.Dial(cfg.GetTarget(), c.requestTimeout(), tls)
		if err != nil {
			return err
		}
		defer conn.Close()
		placement = dispatcherpb.NewJournalAuthorizationClient(conn)
	}
	session_ingresspb.RegisterSessionJournalIngressServer(server, &ingress.Service{
		Placement:           placement,
		History:             ingressHistory,
		CommitEntryLimit:    int(ingressSettings.GetCommitEntryLimit()),
		CommitByteLimit:     int(ingressSettings.GetCommitByteLimit()),
		FrameQueueLimit:     int(ingressSettings.GetFrameQueueLimit()),
		SamplerServiceActor: ingressSettings.GetSamplerServiceActor(),
		SilenceLimit:        ingressSilenceLimit,
	})
	changes, unsubscribe, err := hub.Subscribe(storage.ChannelHistory)
	if err != nil {
		return err
	}
	defer unsubscribe()
	foldContext, stopFold := context.WithCancel(context.WithoutCancel(ctx))
	defer stopFold()
	folded := make(chan struct{})
	go func() {
		defer close(folded)
		projection.NewFoldRunner(foldDB, history, int(c.settings.GetFoldConcurrency()), int(c.settings.GetFoldPageSize())).
			Run(foldContext, c.foldInterval(), changes, healthServer)
	}()

	failed := make(chan error, 1)
	go func() { failed <- fmt.Errorf("gRPC listener: %w", server.Serve(rpcListener)) }()
	migrationContext, stopMigrations := context.WithCancel(ctx)
	defer stopMigrations()
	migrated := make(chan struct{})
	go func() {
		defer close(migrated)
		migrationRunner.Run(migrationContext)
	}()

	result := graceful.Wait(ctx, failed)
	stopGate() // first, so a late SERVING cannot overwrite the shutdown status
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_NOT_SERVING)
	// Open watches end with reconnect_required rather than holding the shutdown until their leases.
	service.Drain()
	// Let the fold hand back its leases while in-flight RPCs finish draining. Committed ingress history
	// remains available for the next fold even when it has not yet been projected.
	stopFold()
	// A background migration batch in flight rolls back; another replica resumes after the last committed one.
	stopMigrations()
	stopping, release := graceful.DrainContext(ctx)
	defer release()
	graceful.Stop(stopping, server)
	<-folded
	<-migrated
	return result
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "compact-history" {
		if err := runCompactHistory(ctx, os.Args[2:]); err != nil {
			slog.Error("History compaction stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "inventory-history" {
		if err := runInventoryHistory(ctx, os.Args[2:]); err != nil {
			slog.Error("History event block inventory failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "prune-code-mode-frames" {
		if err := runPruneCodeModeFrames(ctx, os.Args[2:]); err != nil {
			slog.Error("History Code Mode frame scan stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "settle-history" {
		if err := runSettleHistory(ctx, os.Args[2:]); err != nil {
			slog.Error("History settlement backfill stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	c, err := loadConfig()
	if err != nil {
		slog.Error("invalid History Service configuration", "error", err)
		os.Exit(2)
	}
	if slices.Contains(os.Args[1:], "--migrate-only") {
		_, err = migrate.RunOnly(ctx, os.Args[1:], databaseURLKey, migrations.Schema(background.OptionsFromConfig(c.settings.GetBackgroundMigrations())).Up,
			migrate.WithMigrationTimeout(c.migrationTimeout()))
		if err != nil {
			slog.Error("History Service migration failed", "error", err)
			os.Exit(1)
		}
		return
	}
	shutdownTracing, err := observability.Init(ctx, "history-service")
	if err != nil {
		slog.Error("History Service tracing setup failed", "error", err)
		os.Exit(1)
	}
	err = run(ctx, c)
	shutdownTracing()
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("History Service stopped", "error", err)
		os.Exit(1)
	}
}
