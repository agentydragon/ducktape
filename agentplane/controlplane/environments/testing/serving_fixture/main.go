// Run EnvironmentService on its production handlers, optionally with the Environment reconciler on envtest.
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/serving_fixture/environment_fixture"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := environmentfixture.Run(ctx, nil); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
