package main

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codesupervisor"
)

func TestWaitSnapshotHandlerCapturesFirstCallbackFailure(t *testing.T) {
	captures := 0
	logger := slog.New(&waitSnapshotHandler{
		Handler: slog.NewJSONHandler(io.Discard, nil),
		snapshot: func(context.Context) error {
			captures++
			return nil
		},
	})
	logger.Warn("fixture unrelated warning")
	if captures != 0 {
		t.Fatal("captured PostgreSQL waits before a callback failed")
	}
	logger.Warn(codesupervisor.CallbackFailureMessage)
	if captures != 1 {
		t.Fatalf("first callback warning returned with %d wait snapshots; want 1", captures)
	}
	logger.Warn(codesupervisor.CallbackFailureMessage)
	if captures != 1 {
		t.Fatalf("second callback warning returned with %d wait snapshots; want 1", captures)
	}
}
