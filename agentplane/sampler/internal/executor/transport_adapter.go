package executor

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
)

func operationValue[T any](operation transport.Operation[T], err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	if operation.Outcome != executorintent.Outcome_OUTCOME_COMPLETED {
		if operation.Failure != nil {
			return zero, operation.Failure
		}
		return zero, errors.New("executor returned an incomplete operation without failure facts")
	}
	return operation.Value, nil
}

func (e *Executor) close() error {
	var err error
	if e.targets != nil {
		err = e.targets.close()
	}
	if e.transport == nil {
		return err
	}
	return errors.Join(err, e.transport.Close())
}

func (e *Executor) ProcessChanges() <-chan struct{} {
	return e.processChanges.Changes()
}

func (e *Executor) signalProcessChange() {
	e.processChanges.SignalProcessChange()
}

func (e *Executor) retainedExecutorSession(ctx context.Context) string {
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	sessionID, found, err := e.store.ExecutorSession(ctx, e.owner)
	if err != nil || !found {
		return ""
	}
	return sessionID
}
