package sandboxcontroller

import (
	"context"

	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
)

type runtimeStateWatchAttempt struct {
	ctx     context.Context
	target  RuntimeTarget
	publish func(*environmentruntimepb.WatchStateResponse) error
	finish  chan error
}

type controlledRuntimeWatcher struct {
	calls chan *runtimeStateWatchAttempt
}

func (w *controlledRuntimeWatcher) Watch(ctx context.Context, target RuntimeTarget, publish func(*environmentruntimepb.WatchStateResponse) error) error {
	attempt := &runtimeStateWatchAttempt{ctx: ctx, target: target, publish: publish, finish: make(chan error, 1)}
	select {
	case w.calls <- attempt:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-attempt.finish:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
