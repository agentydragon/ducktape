package executor

import (
	"errors"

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
	if e.transport == nil {
		return nil
	}
	return e.transport.Close()
}

func (e *Executor) ProcessChanges() <-chan struct{} {
	return e.processChanges.Changes()
}

func (e *Executor) signalProcessChange() {
	e.processChanges.SignalProcessChange()
}
