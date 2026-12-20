// Package controlplane owns process startup and coordinated shutdown.
package controlplane

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/component"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/migrations"
	"golang.org/x/sync/errgroup"
)

func run(ctx context.Context, c component.Config) error {
	if err := migrate.Run(ctx, c.DatabaseURL(), migrations.Up); err != nil {
		return err
	}

	db, err := postgres.Open(ctx, c.DatabaseURL(), 8, 4)
	if err != nil {
		return fmt.Errorf("Dispatcher PostgreSQL unavailable: %w", err)
	}
	defer db.Close()
	state, stop, err := c.StartPolicy(ctx)
	if err != nil {
		return err
	}
	defer stop()
	sessions := func(ctx context.Context) error { return c.ListenAndServe(ctx, db, state) }
	if c.Environments() == nil {
		return sessions(ctx)
	}
	serve := func(ctx context.Context) error { return c.Environments().RunEmbedded(ctx, db, c.DatabaseURL()) }
	return runTogether(ctx, sessions, serve)
}

// Neither service can outlive its sibling. Join both before closing telemetry.
func runTogether(ctx context.Context, sessions, environments func(context.Context) error) error {
	group, ctx := errgroup.WithContext(ctx)
	start := func(name string, run func(context.Context) error) {
		group.Go(func() error {
			if err := run(ctx); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if ctx.Err() == nil {
				return fmt.Errorf("%s stopped unexpectedly", name)
			}
			return nil
		})
	}
	start("Sessions", sessions)
	start("Environments", environments)
	return group.Wait()
}

func Main(ctx context.Context, args []string) int {
	return servicecmd.Command[component.Config]{
		Name: "Control Plane", TelemetryName: "runner-gateway",
		DatabaseURLEnv: component.DatabaseURLEnv, Up: migrations.Up,
		Load: component.LoadConfig, Run: run,
	}.Execute(ctx, args)
}
