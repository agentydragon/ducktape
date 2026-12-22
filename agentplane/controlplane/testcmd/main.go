// This command serves only Dispatcher RPCs for process tests that inject a
// restartable EnvironmentService. Deployed control planes always host both APIs.
package main

import (
	"context"
	"database/sql"
	"net"

	"github.com/agentydragon/ducktape/agentplane/controlplane"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/component"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/migrations"
)

func main() {
	servicecmd.Command[component.Config]{
		Name: "Dispatcher fixture", TelemetryName: "dispatcher-fixture",
		DatabaseURLEnv: component.DatabaseURLEnv, Up: migrations.Up,
		Load: component.LoadConfig, Run: func(ctx context.Context, c component.Config) error {
			return controlplane.WithResources(ctx, c, func(db *sql.DB, listener net.Listener, policy *component.Policy) error {
				return c.Serve(ctx, listener, db, policy, nil)
			})
		},
	}.Main()
}
