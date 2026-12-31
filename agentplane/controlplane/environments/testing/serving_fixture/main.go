// Run EnvironmentService on its production handlers, optionally with the Environment reconciler on envtest.
package main

import (
	"context"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/serving_fixture/environment_fixture"
	"github.com/go-logr/logr"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
)

func main() {
	ctrllog.SetLogger(logr.FromSlogHandler(slog.NewJSONHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := environmentfixture.Run(ctx, nil); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
