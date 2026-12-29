// Package servicecmd runs Agentplane services with a database-only maintenance mode.
package servicecmd

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/observability/otelsetup"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

type Command[C any] struct {
	Name           string
	TelemetryName  string
	DatabaseURLEnv string
	Up             func(context.Context, *sql.DB) error
	Load           func() (C, error)
	// Run owns normal startup, including migration before opening listeners.
	Run func(context.Context, C) error
}

// Main installs JSON logging and cancels the service on SIGINT or SIGTERM.
func (cmd Command[C]) Main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if code := cmd.Execute(ctx, os.Args[1:]); code != 0 {
		os.Exit(code)
	}
}

// Execute returns the process exit code for callers that set up their own logging and signals.
func (cmd Command[C]) Execute(ctx context.Context, args []string) int {
	if handled, err := migrate.RunOnly(ctx, args, cmd.DatabaseURLEnv, cmd.Up); handled {
		if err != nil {
			slog.Error(cmd.Name+" migration failed", "error", err)
			return 1
		}
		return 0
	}
	c, err := cmd.Load()
	if err != nil {
		slog.Error("invalid "+cmd.Name+" configuration", "error", err)
		return 2
	}
	shutdown, err := otelsetup.Init(ctx, cmd.TelemetryName)
	if err != nil {
		slog.Error(cmd.Name+" tracing setup failed", "error", err)
		return 1
	}
	err = cmd.Run(ctx, c)
	shutdown()
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error(cmd.Name+" stopped", "error", err)
		return 1
	}
	return 0
}
