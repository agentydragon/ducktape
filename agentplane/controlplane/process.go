// Package controlplane owns process startup and coordinated shutdown.
package controlplane

import (
	"context"
	"database/sql"
	"fmt"
	"net"

	environments "github.com/agentydragon/ducktape/agentplane/controlplane/environments/controlplane"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/component"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"golang.org/x/sync/errgroup"
)

type config struct {
	sessions     component.Config
	environments environments.Config
}

func loadConfig() (config, error) {
	sessions, err := component.LoadConfig()
	if err != nil {
		return config{}, err
	}
	env, err := environments.LoadControlPlaneConfig(sessions.DatabaseURL())
	if err != nil {
		return config{}, fmt.Errorf("Environments: %w", err)
	}
	if err := env.ValidateControlPlane(sessions.LegacyNamespace()); err != nil {
		return config{}, err
	}
	return config{sessions: sessions, environments: env}, nil
}

func run(ctx context.Context, c config) error {
	return Serve(ctx, c.sessions, func(ctx context.Context, db *sql.DB, policy *component.Policy, ready chan<- environments.EnvironmentAPI) error {
		c.sessions.SharePolicy(policy, &c.environments)
		return c.environments.Run(ctx, db, ready)
	})
}

// EnvironmentRunner publishes the API and owns its lifetime.
type EnvironmentRunner func(context.Context, *sql.DB, *component.Policy, chan<- environments.EnvironmentAPI) error

// Serve runs both APIs on one listener and joins them before releasing resources.
func Serve(ctx context.Context, sessions component.Config, runEnvironment EnvironmentRunner) error {
	return withResources(ctx, sessions, func(db *sql.DB, listener net.Listener, policy *component.Policy) error {
		ready := make(chan environments.EnvironmentAPI, 1)
		return runTogether(ctx, func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case api := <-ready:
				return sessions.Serve(ctx, listener, db, policy, api)
			}
		}, func(ctx context.Context) error {
			return runEnvironment(ctx, db, policy, ready)
		})
	})
}

// withResources owns the database, policy feeds and listener for the lifetime of serve.
func withResources(ctx context.Context, c component.Config, serve func(*sql.DB, net.Listener, *component.Policy) error) error {
	if err := migrate.Run(ctx, c.DatabaseURL(), migrations.Up); err != nil {
		return err
	}

	maxOpen, maxIdle := c.DatabasePoolLimits()
	db, err := postgres.Open(ctx, c.DatabaseURL(), maxOpen, maxIdle)
	if err != nil {
		return fmt.Errorf("Dispatcher PostgreSQL unavailable: %w", err)
	}
	defer db.Close()
	state, stop, err := c.StartPolicy(ctx)
	if err != nil {
		return err
	}
	defer stop()
	listener, err := netlistener.Open(c.ListenAddress())
	if err != nil {
		return fmt.Errorf("control plane listener: %w", err)
	}
	defer listener.Close()
	return serve(db, listener, state)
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
	return servicecmd.Command[config]{
		Name: "Control Plane", TelemetryName: "runner-gateway",
		DatabaseURLEnv: component.DatabaseURLEnv, Up: migrations.Up,
		Load: loadConfig, Run: run,
	}.Execute(ctx, args)
}
