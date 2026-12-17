package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentydragon/ducktape/agentplane/environments/runtimegateway"
	"github.com/agentydragon/ducktape/agentplane/observability"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	c, err := loadConfig()
	if err == nil {
		var shutdown func()
		shutdown, err = observability.Init(context.Background(), "runtime-gateway")
		if err == nil {
			err = run(c)
			shutdown()
		}
	}
	if err != nil {
		slog.Error("Runtime gateway failed", "error", err)
		os.Exit(1)
	}
}

func run(c config) error {
	server, err := runtimegateway.New(c.settings)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return server.Start(ctx)
}
