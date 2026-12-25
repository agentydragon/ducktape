package controlplane

import (
	"context"
	"errors"
	"testing"
)

func TestCombinedFailureDrainsSibling(t *testing.T) {
	failure := errors.New("listener failed")
	drained := make(chan struct{})
	err := runTogether(t.Context(), func(ctx context.Context) error {
		<-ctx.Done()
		close(drained)
		return ctx.Err()
	}, func(context.Context) error { return failure })
	if !errors.Is(err, failure) {
		t.Fatalf("lost startup error: %v", err)
	}
	select {
	case <-drained:
	default:
		t.Fatal("returned before Dispatcher drained")
	}
}
