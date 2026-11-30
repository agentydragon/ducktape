package rpc

import (
	"context"
	"testing"
	"time"
)

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// startInformers runs service's Watch informers for the rest of the test.
func startInformers(t *testing.T, service *Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = service.Start(ctx); close(stopped) }()
	t.Cleanup(func() { cancel(); <-stopped })
}
