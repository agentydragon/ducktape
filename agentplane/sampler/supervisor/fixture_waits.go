package main

import (
	"context"
	"log/slog"
	"os"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codesupervisor"
	fixturepostgres "github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

// This source is linked only into the outage test's supervisor.
func init() {
	base := newLogHandler
	newLogHandler = func() slog.Handler {
		dsn := os.Getenv("TEST_PG_WAIT_SNAPSHOT_DSN")
		path := os.Getenv("TEST_PG_WAIT_SNAPSHOT_PATH")
		return &waitSnapshotHandler{Handler: base(), snapshot: func(ctx context.Context) error {
			return fixturepostgres.WriteWaitSnapshot(ctx, dsn, path)
		}}
	}
}

type waitSnapshotHandler struct {
	slog.Handler
	once     sync.Once
	snapshot func(context.Context) error
}

func (h *waitSnapshotHandler) Handle(ctx context.Context, record slog.Record) error {
	err := h.Handler.Handle(ctx, record)
	if record.Message == codesupervisor.CallbackFailureMessage {
		h.once.Do(func() {
			// Run on the failure record, before the worker's cancellation and the test's teardown.
			// A query whose own context already timed out may have left pg_stat_activity.
			if err := h.snapshot(context.WithoutCancel(ctx)); err != nil {
				slog.New(h.Handler).WarnContext(ctx, "Could not capture PostgreSQL wait snapshot", "error", err)
			}
		})
	}
	return err
}
