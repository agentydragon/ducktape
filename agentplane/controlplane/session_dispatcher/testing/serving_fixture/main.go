// Run Dispatcher and EnvironmentService on the production control-plane listener.
package main

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/controlplane"
	envcontrolplane "github.com/agentydragon/ducktape/agentplane/controlplane/environments/controlplane"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/serving_fixture/environment_fixture"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/component"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/servicecmd"
)

func main() {
	servicecmd.Command[component.Config]{
		Name: "Control plane fixture", TelemetryName: "control-plane-fixture",
		DatabaseURLEnv: component.DatabaseURLEnv, Up: migrations.Up,
		Load: component.LoadConfig, Run: func(ctx context.Context, c component.Config) error {
			return controlplane.Serve(ctx, c, func(ctx context.Context, _ *sql.DB, _ *component.Policy, ready chan<- envcontrolplane.EnvironmentAPI) error {
				return environmentfixture.Run(ctx, ready)
			})
		},
	}.Main()
}
