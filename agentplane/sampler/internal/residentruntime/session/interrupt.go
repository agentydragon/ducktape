package session

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

func (r *Driver) applyInterrupt(owner sessionstore.Owner, interruptIDs []string, currentPending *sessionstore.PendingIntent) (sessionstore.TurnResult, error) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), r.settings.InterruptCleanupTimeout())
	defer cancel()
	var processes map[string]*intentrecord.ProcessStop
	cleanupErr := r.store.CancelSessionCodeModeCells(cleanupCtx, owner)
	exec := r.pool.executor
	if exec != nil {
		exec.StopDispatch()
	}
	r.pool.stop()
	if exec != nil {
		var processErr error
		processes, processErr = exec.InterruptAll(cleanupCtx, r.settings.ExecutorCleanupTimeout())
		cleanupErr = errors.Join(cleanupErr, processErr)
	}
	state, stateErr := r.store.ExecutionState(cleanupCtx, owner)
	cleanupErr = errors.Join(cleanupErr, stateErr)
	complete := cleanupErr == nil && stateErr == nil && len(state.Cells) == 0
	if stateErr == nil {
		for _, process := range state.Processes {
			if process.Status != executionstate.ProcessExited && process.Status != executionstate.ProcessExitedUnread {
				complete = false
			}
		}
	}
	result := &intentrecord.InterruptResult{
		ProviderCancelled: currentPending != nil &&
			(currentPending.Kind == sessionstore.PendingIntentSampling || currentPending.Kind == sessionstore.PendingIntentCompaction),
		Processes: processes, CleanupComplete: complete,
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
	if complete {
		if exec != nil {
			exec.ResumeDispatch()
		}
		r.pool.start()
	}
	return status, nil
}
