package streaming

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/internal/contextwait"
	"github.com/sethvargo/go-retry"
)

// FollowSnapshots reconnects a watch until ctx ends, with jittered exponential
// backoff from 100ms up to 5s. Each follow call owns one stream and reports
// whether it installed a complete snapshot before returning. Only a complete
// snapshot resets the backoff. A server that repeatedly drops a partial
// snapshot should not keep every client retrying at the initial rate.
//
// The stream context is canceled before disconnected runs. Parent cancellation
// ends the watch without reporting a failure.
func FollowSnapshots(ctx context.Context, follow func(context.Context) (bool, error), disconnected func(error)) error {
	return FollowSnapshotsUpTo(ctx, 5*time.Second, follow, disconnected)
}

// FollowSnapshotsUpTo is [FollowSnapshots] with the maximum delay set by a caller whose settings bound it.
func FollowSnapshotsUpTo(ctx context.Context, maxDelay time.Duration, follow func(context.Context) (bool, error), disconnected func(error)) error {
	backoff := retry.WithFullJitter(retry.WithCappedDuration(maxDelay, retry.NewExponential(100*time.Millisecond)))
	return followSnapshots(ctx, backoff, follow, disconnected)
}

func followSnapshots(ctx context.Context, backoff retry.Backoff, follow func(context.Context) (bool, error), disconnected func(error)) error {
	var failures uint64
	for ctx.Err() == nil {
		streamCtx, cancel := context.WithCancel(ctx)
		synced, err := follow(streamCtx)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		disconnected(err)
		if synced {
			failures = 0
		}
		delay, _ := backoff(failures)
		failures++
		if err := contextwait.Wait(ctx, delay); err != nil {
			return err
		}
	}
	return ctx.Err()
}
