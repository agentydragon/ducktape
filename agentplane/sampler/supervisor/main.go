package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"

	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/observability/otelsetup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codesupervisor"
	"github.com/agentydragon/ducktape/agentplane/sampler/supervisor/supervisorconfig"
	"go.opentelemetry.io/otel"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

const (
	configEnv      = "AGENTPLANE_CODE_MODE_SUPERVISOR_CONFIG"
	databaseURLenv = "AGENTPLANE_CODE_MODE_SUPERVISOR_DATABASE_URL"
)

func loadSettings(path string) (*supervisorconfig.Settings, error) {
	settings := &supervisorconfig.Settings{}
	if err := protosettings.Decode(path, settings, settings.ProtoReflect().Descriptor().FullName()); err != nil {
		return nil, err
	}
	// CLEANUP(added 2027-01-02): Remove once every deployed supervisor config supplies max_timers
	// and the approved rollback image also accepts it. Old images reject the new field.
	if limits := settings.GetLimits(); limits != nil && limits.MaxTimers == nil {
		limits.MaxTimers = new(int32(1024))
	}
	if err := protosettings.Validate(settings); err != nil {
		return nil, err
	}
	return settings, nil
}

func openDatabase(ctx context.Context, databaseURL string, maxOpen, maxIdle int) (*sql.DB, error) {
	normalized := postgres.DriverURL(databaseURL)
	_, err := url.Parse(normalized)
	if err != nil || (!strings.HasPrefix(normalized, "postgres://") && !strings.HasPrefix(normalized, "postgresql://")) {
		// URL parse errors can include the password. Connection errors are still useful.
		return nil, errors.New("invalid supervisor database URL: expected a PostgreSQL URL")
	}
	db, err := postgres.Open(ctx, normalized, maxOpen, maxIdle)
	if err != nil {
		return nil, fmt.Errorf("connect supervisor database: %w", err)
	}
	return db, nil
}

// serve exposes the standard gRPC health service while the supervisor runs.
// Cancel the supervisor on a listener failure so it can still drain its workers.
func serve(ctx context.Context, listener net.Listener, supervise func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	server := grpc.NewServer()
	status := health.NewServer()
	healthpb.RegisterHealthServer(server, status)
	group, running := errgroup.WithContext(ctx)
	group.Go(func() error {
		if err := server.Serve(listener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return fmt.Errorf("serve supervisor health: %w", err)
		}
		return nil
	})
	drained := make(chan struct{})
	group.Go(func() error {
		defer close(drained)
		defer cancel()
		return supervise(running)
	})
	group.Go(func() error {
		<-running.Done()
		status.Shutdown()
		<-drained
		server.Stop()
		return nil
	})
	return group.Wait()
}

func run(ctx context.Context, settings *supervisorconfig.Settings, databaseURL string) error {
	launcher, err := codesupervisor.NewProcessLauncher(settings.GetWorkerPath())
	if err != nil {
		return err
	}
	// Validate and connect before claiming any work. Sampler deploys the schema;
	// the supervisor must not need DDL privileges.
	worker, err := os.Stat(settings.GetWorkerPath())
	if err != nil || !worker.Mode().IsRegular() || worker.Mode().Perm()&0o111 == 0 {
		return errors.New("Code Mode worker path does not name an executable file")
	}
	startup, cancel := context.WithTimeout(ctx, settings.GetStartupTimeout().AsDuration())
	defer cancel()
	maxOpen, maxIdle := postgres.PoolLimits(settings.GetDatabasePool())
	db, err := openDatabase(startup, databaseURL, maxOpen, maxIdle)
	if err != nil {
		return err
	}
	defer db.Close()
	hub, err := codesupervisor.Listen(startup, databaseURL)
	if err != nil {
		return fmt.Errorf("start supervisor database listener: %w", err)
	}
	defer hub.Close()
	cancel()
	store := codestore.New(db)
	supervisor, err := codesupervisor.New(store, hub, launcher, settings.GetLimits())
	if err != nil {
		return err
	}
	queue, err := supervisor.ObserveQueue(otel.Meter("agentplane/code-mode/supervisor"), store.QueueSnapshot)
	if err != nil {
		return fmt.Errorf("observe supervisor queue: %w", err)
	}
	defer queue.Unregister()
	healthListener, err := netlistener.Open(settings.GetHealthListen())
	if err != nil {
		return fmt.Errorf("open supervisor health listener: %w", err)
	}
	defer healthListener.Close()
	slog.Info("Code Mode supervisor is listening for cells", "health_address", healthListener.Addr())
	// Keep the database pool and notification listener open until the workers
	// finish draining so live cells can still commit and finish.
	return serve(ctx, healthListener, supervisor.Run)
}

var newLogHandler = func() slog.Handler { return slog.NewJSONHandler(os.Stderr, nil) }

func main() {
	slog.SetDefault(slog.New(newLogHandler()))
	path := flag.String("config", os.Getenv(configEnv), "Code Mode supervisor settings path")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		slog.Error("provide --config and no positional arguments")
		os.Exit(2)
	}
	settings, err := loadSettings(*path)
	if err != nil {
		slog.Error("invalid Code Mode supervisor settings", "error", err)
		os.Exit(1)
	}
	databaseURL := os.Getenv(databaseURLenv)
	if databaseURL == "" {
		slog.Error("Code Mode supervisor database URL is required", "environment_variable", databaseURLenv)
		os.Exit(1)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if err := runWithTelemetry(ctx, settings, databaseURL); err != nil {
		slog.Error("Code Mode supervisor stopped", "error", err)
		os.Exit(1)
	}
}

func runWithTelemetry(ctx context.Context, settings *supervisorconfig.Settings, databaseURL string) error {
	shutdown, err := otelsetup.Init(ctx, "code-mode-supervisor")
	if err != nil {
		return fmt.Errorf("initialize supervisor telemetry: %w", err)
	}
	defer shutdown()
	return run(ctx, settings, databaseURL)
}
