// Package controlplane owns process startup and coordinated shutdown.
package controlplane

import (
	"context"
	"database/sql"
	"fmt"
	"net"

	environments "github.com/agentydragon/ducktape/agentplane/environments/controlplane"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/component"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/migrations"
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
	if err := env.ValidateControlPlane(sessions.Namespace()); err != nil {
		return config{}, err
	}
	return config{sessions: sessions, environments: env}, nil
}

func run(ctx context.Context, c config) error {
	return WithResources(ctx, c.sessions, func(db *sql.DB, listener net.Listener, policy *component.Policy) error {
		c.sessions.SharePolicy(policy, &c.environments)
		// Either component can fail before the other starts. Publishing the API
		// must not block shutdown if the listener has already stopped.
		ready := make(chan environments.EnvironmentAPI, 1)
		return runTogether(ctx, func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case api := <-ready:
				return c.sessions.Serve(ctx, listener, db, policy, &api)
			}
		}, func(ctx context.Context) error {
			return c.environments.Run(ctx, db, ready)
		})
	})
}

// WithResources owns the database, policy feeds and listener for the lifetime of serve.
func WithResources(ctx context.Context, c component.Config, serve func(*sql.DB, net.Listener, *component.Policy) error) error {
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
