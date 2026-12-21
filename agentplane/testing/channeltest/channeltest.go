// Package channeltest provides channel assertions for Agentplane tests.
package channeltest

import (
	"context"
	"testing"
	"time"
)

// Receive waits for a value and fails if the channel closes or ctx ends first.
// Keeping the receive's ok result explicit avoids treating a closed result
// channel as a successful zero-value result.
func Receive[T any](t testing.TB, ctx context.Context, values <-chan T, what string) T {
	t.Helper()
	value, open := receive(t, ctx, values, what)
	if !open {
		t.Fatalf("%s: channel closed before a value arrived", what)
	}
	return value
}

// ReceiveWithin waits up to bound for a value, including during cleanup after the test context ends.
func ReceiveWithin[T any](t testing.TB, bound time.Duration, values <-chan T, what string) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	return Receive(t, ctx, values, what)
}

// Closed waits for values to close and fails if the channel sends first or ctx ends first.
func Closed[T any](t testing.TB, ctx context.Context, values <-chan T, what string) {
	t.Helper()
	value, open := receive(t, ctx, values, what)
	if open {
		t.Fatalf("%s: channel sent unexpected value %#v before closing", what, value)
	}
}

// ClosedWithin waits up to bound for values to close, including during cleanup after the test context ends.
func ClosedWithin[T any](t testing.TB, bound time.Duration, values <-chan T, what string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	Closed(t, ctx, values, what)
}

func receive[T any](t testing.TB, ctx context.Context, values <-chan T, what string) (value T, open bool) {
	t.Helper()
	select {
	case value, open = <-values:
		return value, open
	case <-ctx.Done():
		t.Fatalf("waiting for %s: %v", what, ctx.Err())
		return value, false
	}
}
