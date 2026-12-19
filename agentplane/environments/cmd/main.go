// The Sandbox Controller's entry point.
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/agentydragon/ducktape/agentplane/environments/controlplane"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/go-logr/logr"
	ctrl "sigs.k8s.io/controller-runtime"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	ctrl.SetLogger(logr.FromSlogHandler(slog.Default().Handler()))
	log := ctrl.Log.WithName("sandbox-controller")
	c, err := controlplane.LoadConfig()
	if err == nil {
		var shutdown func()
		shutdown, err = observability.Init(context.Background(), "sandbox-controller")
		if err == nil {
			err = c.Run(ctrl.SetupSignalHandler())
			shutdown()
		}
	}
	if err != nil {
		log.Error(err, "controller failed")
		os.Exit(1)
	}
}
