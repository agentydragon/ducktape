package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codesupervisor"
	"github.com/agentydragon/ducktape/agentplane/sampler/supervisor/supervisorconfig"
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
	if err := protosettings.Validate(settings); err != nil {
		return nil, err
	}
	return settings, nil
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
	db, err := postgres.Open(startup, databaseURL, maxOpen, maxIdle)
	if err != nil {
		// Driver errors can carry the connection string.
		return fmt.Errorf("connect supervisor database: %T", err)
	}
	defer db.Close()
	hub, err := codesupervisor.Listen(startup, databaseURL)
	if err != nil {
		return fmt.Errorf("start supervisor database listener: %T", err)
	}
	defer hub.Close()
	cancel()
	supervisor, err := codesupervisor.New(codestore.New(db), hub, launcher, settings.GetLimits())
	if err != nil {
		return err
	}
	slog.Info("Code Mode supervisor is listening for cells")
	// Run drains the workers after ctx is cancelled. Keep the pool and listener
	// open until Run returns so live cells can still commit and finish.
	return supervisor.Run(ctx)
}

func main() {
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
	if err := run(ctx, settings, databaseURL); err != nil {
		slog.Error("Code Mode supervisor stopped", "error", err)
		os.Exit(1)
	}
}
