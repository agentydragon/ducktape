package streaming

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestOnlyACompleteSnapshotResetsReconnectDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		var starts []time.Duration
		var stream context.Context
		var failures int
		follow := func(attempt context.Context) (bool, error) {
			stream = attempt
			starts = append(starts, time.Since(start))
			switch len(starts) {
			case 1, 2, 4:
				return false, io.ErrUnexpectedEOF
			case 3:
				return true, io.EOF
			default:
				cancel()
				return false, attempt.Err()
			}
		}
		disconnected := func(err error) {
			failures++
			if stream.Err() == nil {
				t.Error("a failed stream is still live when reporting its failure")
			}
			if err != io.ErrUnexpectedEOF && err != io.EOF {
				t.Errorf("unexpected failure: %v", err)
			}
		}
		backoff := func(n uint64) (time.Duration, bool) { return time.Second << n, false }
		err := followSnapshots(ctx, backoff, follow, disconnected)
		if !errors.Is(err, context.Canceled) || failures != 4 {
			t.Errorf("got %v and %d failures, want cancellation after four failures", err, failures)
		}
		// The two partial snapshots cost 1s and 2s. After a full snapshot the sequence starts again.
		if want := []time.Duration{0, time.Second, 3 * time.Second, 4 * time.Second, 6 * time.Second}; !slices.Equal(starts, want) {
			t.Errorf("watch starts = %v, want %v", starts, want)
		}
	})
}

func TestShutdownInterruptsSnapshotBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		time.AfterFunc(time.Second, cancel)
		backoff := func(uint64) (time.Duration, bool) { return time.Hour, false }
		err := followSnapshots(ctx, backoff, func(context.Context) (bool, error) {
			return false, io.EOF
		}, func(error) {})
		if !errors.Is(err, context.Canceled) || time.Since(start) != time.Second {
			t.Errorf("shutdown returned %v after %v, want cancellation after 1s", err, time.Since(start))
		}
	})
}
