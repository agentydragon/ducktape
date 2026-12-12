package dispatchtest

import (
	"context"
	"testing"
	"time"
)

// Running lets a test start draining a worker or executor and observe when it exits.
type Running struct {
	Stop context.CancelFunc
	Done <-chan struct{}
}

// Start keeps run alive until the test stops it or its cleanup runs.
func Start(t *testing.T, name string, run func(context.Context)) Running {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx)
	}()
	t.Cleanup(func() {
		stop()
		select {
		case <-done:
		case <-time.After(AwaitBound):
			t.Errorf("the %s did not stop", name)
		}
	})
	return Running{Stop: stop, Done: done}
}
