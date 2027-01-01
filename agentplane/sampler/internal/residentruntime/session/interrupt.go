package session

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

func (r *Driver) applyInterrupt(owner sessionstore.Owner, live *liveHost, interruptIDs []string, currentPending *sessionstore.PendingIntent) (sessionstore.TurnResult, error) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), r.settings.InterruptCleanupTimeout())
	defer cancel()
	var cells map[string]*intentrecord.CellStop
	var processes map[string]*intentrecord.ProcessStop
	var cleanupErr error
	if r.poolRead != nil && r.settings.GetCodeModeCellLimits() != nil {
		cleanupErr = r.store.CancelSessionCodeModeCells(cleanupCtx, owner)
	}
	delegatesPending := false
	exec := r.sessionExecutor(live)
	if exec != nil {
		exec.StopDispatch()
	}
	if r.pool != nil {
		r.pool.stop()
	}
	if live != nil {
		delegatesPending = live.code.HasDelegates()
		var codeErr error
		cells, codeErr = live.code.Interrupt(cleanupCtx, r.settings.ExecutorCleanupTimeout())
		cleanupErr = errors.Join(cleanupErr, codeErr)
	}
	if exec != nil {
		var processErr error
		processes, processErr = exec.InterruptAll(cleanupCtx, r.settings.ExecutorCleanupTimeout())
		cleanupErr = errors.Join(cleanupErr, processErr)
	}
	if live != nil {
		cleanupErr = errors.Join(cleanupErr, live.code.Detach(cleanupCtx))
	}
	state, stateErr := r.store.ExecutionState(cleanupCtx, owner)
	cleanupErr = errors.Join(cleanupErr, stateErr)
	complete := cleanupErr == nil && stateErr == nil && len(state.Cells) == 0
	if delegatesPending {
		complete = false
	}
	if stateErr == nil {
		for _, process := range state.Processes {
			if process.Status != executionstate.ProcessExited && process.Status != executionstate.ProcessExitedUnread {
				complete = false
			}
		}
	}
	if live != nil {
		if closeErr := live.CloseTransport(); closeErr != nil {
			cleanupErr = errors.Join(cleanupErr, closeErr)
			complete = false
		}
	}
	result := &intentrecord.InterruptResult{
		ProviderCancelled: currentPending != nil &&
			(currentPending.Kind == sessionstore.PendingIntentSampling || currentPending.Kind == sessionstore.PendingIntentCompaction),
		Cells: cells, Processes: processes, CleanupComplete: complete,
	}
	if cleanupErr != nil {
		result.CleanupError = cleanupErr.Error()
	}
	status := sessionstore.TurnEffectsUnknown
	if complete {
		status = sessionstore.TurnInterrupted
	}
	if err := r.store.AcknowledgeInterrupt(cleanupCtx, owner, interruptIDs, result); err != nil {
		return "", err
	}
	if complete && r.pool != nil {
		if exec != nil {
			exec.ResumeDispatch()
		}
		r.pool.start()
	}
	return status, nil
}
