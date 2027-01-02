package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/requestvalidation"
	"github.com/agentydragon/ducktape/agentplane/journal/maintenance"
	"github.com/agentydragon/ducktape/agentplane/journal/stats"
	statspb "github.com/agentydragon/ducktape/agentplane/journal/stats/journalstatspb"
	migrationspb "github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"

	"github.com/agentydragon/ducktape/agentplane/grpc/environmentroute"
	"github.com/agentydragon/ducktape/agentplane/grpc/graceful"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/observability/otelsetup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/coderetention"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/exportmetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/session"
	samplerrpc "github.com/agentydragon/ducktape/agentplane/sampler/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"go.opentelemetry.io/otel"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	samplerConfigEnv = "AGENTPLANE_CENTRAL_SAMPLER_CONFIG"
)

type startupFailure struct {
	stage string
	err   error
}

func (e *startupFailure) Error() string { return e.err.Error() }
func (e *startupFailure) Unwrap() error { return e.err }

func atStartupStage(stage string, err error) error {
	if err == nil {
		return nil
	}
	return &startupFailure{stage: stage, err: err}
}

func newHealthOnlyServer(healthServer *health.Server) *grpc.Server {
	server := grpc.NewServer()
	healthpb.RegisterHealthServer(server, healthServer)
	return server
}

func startupLogAttrs(err error) []any {
	stage := "startup"
	var failure *startupFailure
	if errors.As(err, &failure) {
		stage = failure.stage
	}
	attrs := []any{"stage", stage, "error_type", safeErrorType(err)}
	var validation *samplersettings.ValidationError
	if errors.As(err, &validation) {
		attrs = append(attrs, "field", validation.Field(), "rule", validation.Rule())
	}
	return attrs
}

func safeErrorType(err error) string {
	var validation *samplersettings.ValidationError
	if errors.As(err, &validation) {
		return fmt.Sprintf("%T", validation)
	}
	for {
		unwrapped := errors.Unwrap(err)
		if unwrapped == nil {
			return fmt.Sprintf("%T", err)
		}
		err = unwrapped
	}
}

func run(ctx context.Context, settings samplersettings.Settings, databaseURL string) error {
	if settings.PlatformInstructions == nil {
		slog.Warn("Agentplane platform guidance is not configured; new Sessions retain caller-only instructions")
	}
	backgroundOptions := background.OptionsFromConfig(settings.GetBackgroundMigrations())
	up := migrations.UpWithOptions(backgroundOptions, settings.GetCodeModeSupervisorDatabaseRole())
	if err := migrate.Run(ctx, databaseURL, up); err != nil {
		return atStartupStage("database_migrations", err)
	}
	// Allow session state writes and lease renewals, eight exporter workers, and sixteen RPCs.
	maxOpen, maxIdle := postgres.PoolLimits(settings.GetDatabasePool())
	db, err := postgres.Open(ctx, databaseURL, maxOpen, maxIdle)
	if err != nil {
		return atStartupStage("service_database", err)
	}
	defer db.Close()
	poolMetrics, err := observability.RegisterDatabasePoolMetrics(otel.Meter("agentplane/sampler/database"), "sampler", db.Stats)
	if err != nil {
		return atStartupStage("database_pool_metrics", err)
	}
	defer poolMetrics.Unregister()
	migrationDB, err := postgres.Open(ctx, databaseURL, 2, 2)
	if err != nil {
		return atStartupStage("background_migration_database", err)
	}
	defer migrationDB.Close()
	migrationRunner, err := migrations.Background.Runner(migrationDB, backgroundOptions)
	if err != nil {
		return atStartupStage("background_migrations", err)
	}
	schemaVersions, err := migrations.Provider(db)
	if err != nil {
		return atStartupStage("migration_status", err)
	}
	if err := os.MkdirAll(settings.GetLogs(), 0700); err != nil {
		return atStartupStage("logs_directory", err)
	}
	store := sessionstore.New(db, settings.DatabaseOperationTimeout(), &settings)
	recoveryMetrics, err := samplermetrics.RegisterRecovery(otel.Meter("agentplane/sampler/recovery"), store.RecoveryStats)
	if err != nil {
		return atStartupStage("recovery_metrics", err)
	}
	defer recoveryMetrics.Unregister()
	if settings.HistoryTarget != nil {
		registration, err := exportmetrics.Register(otel.Meter("agentplane/sampler/export"), func(ctx context.Context) (exportmetrics.Backlog, error) {
			backlog, err := store.HistoryExportBacklog(ctx, settings.GetHistoryTarget())
			return exportmetrics.Backlog{PendingSessions: backlog.PendingSessions, PendingEntries: backlog.PendingEntries}, err
		})
		if err != nil {
			return atStartupStage("history_export_metrics", err)
		}
		defer registration.Unregister()
	}
	channels := []string{sessionstore.OutboxChannel, sessionstore.WorkChannel, sessionstore.TurnChannel, sessionstore.ActivityChannel}
	if settings.GetCodeModePoolReader() != nil {
		channels = append(channels, codemodepool.ActivityChannel)
	}
	hub, err := wakeups.Listen(ctx, databaseURL, channels...)
	if err != nil {
		return atStartupStage("database_wakeups", err)
	}
	defer hub.Close()
	var actionClient *actions.Client
	if settings.Actions != nil {
		actionClient, err = actions.Dial(ctx, settings.GetActions().GetTarget(), samplersettings.ActionsTLS(settings.GetActions()), settings.RPCTimeout(), settings.GetActions().GetToolPeers()...)
		if err != nil {
			return atStartupStage("actions_client", err)
		}
		defer actionClient.Close()
	}
	// CLEANUP(added 2027-01-02): recovery of stdio-era intents still needs a host instance identity.
	// Keep the inert manager until that recovery is removed; it cannot launch a legacy executable.
	manager := codemode.NewManager(context.Background(), "", settings.GetLogs(),
		settings.RPCTimeout(), settings.CodeModeMaxYieldTime(), settings.Buffers().JournalQueueEvents)
	runtime := residentruntime.New(store, settings, session.NewCodeModeHost(manager, store, actionClient, settings.GetJournalCodeModeFrames(), settings.Tools()))
	// The health-only listener stays untraced: probes would each start a root span.
	// The sampler serves no Environment, so it refuses HarnessHost calls routed to one.
	serverOptions := []grpc.ServerOption{
		grpc.MaxRecvMsgSize(64 * 1024 * 1024), grpc.MaxSendMsgSize(64 * 1024 * 1024), grpctracing.ServerOption(),
		grpc.ChainUnaryInterceptor(environmentroute.UnaryServerInterceptor("")),
		grpc.ChainStreamInterceptor(environmentroute.StreamServerInterceptor("")),
	}
	watchStop := make(chan struct{})
	register := func(server *grpc.Server) {
		sampler := samplerrpc.Sampler{Store: store, Runtime: runtime, Settings: settings, Wakeups: hub}
		statspb.RegisterJournalStatsServiceServer(server, stats.Sampler(db))
		migrationspb.RegisterMigrationServiceServer(server, samplerrpc.Migrations{
			Service:          migrationstatus.New(db, schemaVersions, migrations.Background, settings.GetBackgroundMigrations(), ctx.Done()),
			AdmissionTimeout: settings.RPCTimeout(),
		})
		sampleradminpb.RegisterSamplerAdminServiceServer(server, &samplerrpc.SamplerAdmin{Sampler: sampler})
		harnesshostpb.RegisterHarnessHostServer(server, &samplerrpc.HarnessHost{Sampler: sampler, WatchStop: watchStop})
	}
	healthServer := health.NewServer()
	healthOnlyServer := newHealthOnlyServer(healthServer)
	healthListener, err := netlistener.Open(settings.GetHealthListen())
	if err != nil {
		healthOnlyServer.Stop()
		return atStartupStage("grpc_health_listener", err)
	}
	defer healthListener.Close()
	credentials, err := listener.ServerCredentialsWithServices(settings.GetRpc(), peertls.CentralSamplerURI)
	if err != nil {
		return atStartupStage("grpc_tls_credentials", err)
	}
	tlsOptions := append(append(append([]grpc.ServerOption(nil), serverOptions...), grpc.Creds(credentials)), requestvalidation.ServerOptions()...)
	tlsServer := grpc.NewServer(tlsOptions...)
	register(tlsServer)
	healthpb.RegisterHealthServer(tlsServer, healthServer)
	tlsListener, err := netlistener.Open(settings.GetRpc().GetListenAddress())
	if err != nil {
		tlsServer.Stop()
		return atStartupStage("grpc_tls_listener", err)
	}
	defer tlsListener.Close()
	running, runningCtx := errgroup.WithContext(ctx)
	running.Go(func() error { return runtime.Run(runningCtx, hub) })
	if retention := settings.GetCodeModePoolReader().GetResultRetention(); retention != nil {
		running.Go(func() error {
			coderetention.Run(runningCtx, db, retention.GetSweepInterval().AsDuration(), settings.DatabaseOperationTimeout(),
				retention.GetSessionsPerSweep(), coderetention.Limits{
					Age: retention.GetMaxUncollectedAge().AsDuration(), Bytes: retention.GetUncollectedBytesPerSession(),
					BatchCells: retention.GetCellsPerSession(),
				})
			return nil
		})
	}
	// A batch in flight at shutdown rolls back; another replica resumes after the last committed one.
	running.Go(func() error {
		migrationRunner.Run(runningCtx)
		return nil
	})
	if settings.HistoryTarget != nil {
		running.Go(func() error {
			return historyexport.Run(runningCtx, store, settings.GetHistoryTarget(), sessionstore.OutboxChannel, hub, peertls.ClientTLSFromConfig(settings.GetHistoryTls()), historyexport.Paging{
				PageEntries: settings.ExportPageEntries(), PagesPerTurn: settings.ExportPagesPerTurn(), Timeout: settings.HistoryExportTimeout(),
				CoalesceWindow:  settings.ExportCoalesceWindow(),
				CoalesceEntries: settings.ExportCoalesceEntries(),
			})
		})
	}
	running.Go(func() error {
		err := healthOnlyServer.Serve(healthListener)
		if errors.Is(err, grpc.ErrServerStopped) {
			return nil
		}
		return err
	})
	running.Go(func() error {
		err := tlsServer.Serve(tlsListener)
		if errors.Is(err, grpc.ErrServerStopped) {
			return nil
		}
		return err
	})
	running.Go(func() error {
		<-runningCtx.Done()
		close(watchStop)
		healthServer.Shutdown()
		for _, server := range []*grpc.Server{healthOnlyServer, tlsServer} {
			stopping, release := graceful.DrainContext(context.Background())
			graceful.Stop(stopping, server)
			release()
		}
		return nil
	})
	healthServer.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	err = running.Wait()
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return atStartupStage("service_runtime", err)
}

// Journal commands use one connection and must not log credentials from a driver error.
func openJournalDatabase(ctx context.Context) (*sql.DB, error) {
	databaseURL, err := samplersettings.DatabaseURL()
	if err != nil {
		return nil, err
	}
	connectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := postgres.Open(connectCtx, databaseURL, 1, 1)
	if err != nil {
		return nil, fmt.Errorf("open sampler database: %v", safeErrorType(err))
	}
	return db, nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if handled, err := migrate.RunOnly(ctx, os.Args[1:], samplersettings.DatabaseURLEnv, migrations.Up); handled {
		if err != nil {
			slog.Error("central sampler migration stopped", startupLogAttrs(atStartupStage("migration_only", err))...)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "verify-journal" {
		if err := runVerifyJournal(ctx, os.Args[2:]); err != nil {
			slog.Error("central sampler journal verification stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "bulk-reclaim-journal" {
		if err := runBulkReclaimJournal(ctx, os.Args[2:]); err != nil {
			slog.Error("central sampler bulk journal scan stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "audit-journal" {
		if err := runAuditJournal(ctx, os.Args[2:]); err != nil {
			slog.Error("central sampler journal audit stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "monitor-journal-maintenance" {
		if err := maintenance.RunMonitor(ctx, os.Args[2:]); err != nil {
			slog.Error("journal maintenance monitor stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "protect-journal" || os.Args[1] == "reclaim-journal") {
		if err := runJournalMaintenance(ctx, os.Args[1], os.Args[2:]); err != nil {
			slog.Error("central sampler journal maintenance stopped", "error", err)
			os.Exit(1)
		}
		return
	}
	configuration := flag.String("config", os.Getenv(samplerConfigEnv), "JSON settings path")
	flag.Parse()
	if flag.NArg() != 0 {
		slog.Error("unexpected positional arguments to central sampler")
		os.Exit(2)
	}
	settings, err := samplersettings.LoadServiceSettings(*configuration)
	var databaseURL string
	if err == nil {
		databaseURL, err = samplersettings.DatabaseURL()
	}
	if err == nil {
		var shutdownTracing func()
		shutdownTracing, err = otelsetup.Init(ctx, "central-sampler")
		if err == nil {
			err = run(ctx, settings, databaseURL)
			shutdownTracing()
		} else {
			err = atStartupStage("tracing", err)
		}
	} else {
		var validation *samplersettings.ValidationError
		stage := "load_settings"
		if errors.As(err, &validation) {
			stage = "validate_settings"
		}
		err = atStartupStage(stage, err)
	}
	if err != nil {
		slog.Error("central sampler stopped", startupLogAttrs(err)...)
		os.Exit(1)
	}
}
