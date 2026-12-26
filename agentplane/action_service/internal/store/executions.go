package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"

	"github.com/google/uuid"
)

// Every writer that touches a request and its Execution locks the request first. A writer that took the Execution
// first could deadlock with one that holds the request and waits for the Execution.

// executionLock is an Execution's row, locked for update.
type executionLock struct {
	ID    uuid.UUID
	State ExecutionState
	// Lease is nil until the Execution is claimed.
	Lease *Lease
}

// lockExecution locks the Execution of the request, or returns ErrNotFound.
func lockExecution(ctx context.Context, q *sql.Tx, id uuid.UUID) (executionLock, error) {
	row, err := sqlcdb.New(q).LockExecution(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return executionLock{}, ErrNotFound
	}
	if err != nil {
		return executionLock{}, err
	}
	lock := executionLock{ID: row.ID, State: ExecutionState(row.State)}
	if !lock.State.valid() {
		return executionLock{}, fmt.Errorf("execution of request %s has unknown state %q", id, row.State)
	}
	if row.ExecutorID != nil && row.LeaseToken != nil {
		lock.Lease = &Lease{ExecutorID: *row.ExecutorID, Token: *row.LeaseToken}
	}
	return lock, nil
}

func (l executionLock) ownedBy(lease Lease) bool { return l.Lease != nil && *l.Lease == lease }

// PendingDispatches returns the requests whose Execution awaits dispatch, oldest first.
func (s *Store) PendingDispatches(ctx context.Context) ([]uuid.UUID, error) {
	return sqlcdb.New(s.db).PendingExecutions(ctx, string(ExecutionPendingDispatch))
}

// ClaimExecution reserves the one dispatch of an allowed request for the executor and grants its first lease
// window. The claim is nil, and nothing is claimed, when the Execution no longer awaits dispatch (another claimer
// won, or the request was cancelled) or when canDispatch refuses its Action.
//
// canDispatch runs in the claiming transaction: it must not block or use the database.
func (s *Store) ClaimExecution(ctx context.Context, id uuid.UUID, executorID string, leaseDuration time.Duration, canDispatch func(ActionIdentity) bool) (*ExecutionClaim, error) {
	if executorID == "" || canDispatch == nil {
		return nil, invalid("a claim needs an executor and a dispatch filter")
	}
	var claim *ExecutionClaim
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		row, err := getRequest(ctx, tx, id, true)
		if err != nil {
			return err
		}
		execution, err := lockExecution(ctx, tx, id)
		if err != nil {
			return err
		}
		if execution.State != ExecutionPendingDispatch {
			return nil
		}
		if row.State != action_servicepb.ActionState_ACTION_STATE_ALLOWED {
			return &ConflictError{Reason: ConflictNotDispatchable, Message: fmt.Sprintf("cannot dispatch request in %s", storedState(row.State))}
		}
		if !canDispatch(row.Action) {
			return nil
		}
		at := now()
		started := &ExecutionClaim{RequestID: id, Lease: Lease{ExecutorID: executorID, Token: uuid.New()}}
		expires := at.Add(leaseDuration).Truncate(time.Microsecond)
		if err := sqlcdb.New(tx).ClaimExecution(ctx, sqlcdb.ClaimExecutionParams{
			RequestID:      id,
			State:          string(ExecutionDispatching),
			ExecutorID:     &executorID,
			LeaseToken:     &started.Token,
			LeaseExpiresAt: &expires,
		}); err != nil {
			return err
		}
		if err := advance(ctx, tx, &row, action_servicepb.ActionState_ACTION_STATE_DISPATCHING, at, nil); err != nil {
			return err
		}
		claim = started
		return nil
	})
	return claim, err
}

// HeartbeatExecution renews the lease. False means the caller is not, or is no longer, the lease's owner of an
// Execution in flight.
func (s *Store) HeartbeatExecution(ctx context.Context, id uuid.UUID, lease Lease, leaseDuration time.Duration) (bool, error) {
	var renewed bool
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		execution, err := lockExecution(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !execution.ownedBy(lease) || execution.State != ExecutionDispatching && execution.State != ExecutionRunning {
			return nil
		}
		expires := now().Add(leaseDuration).Truncate(time.Microsecond)
		if err := sqlcdb.New(tx).RenewLease(ctx, id, &expires); err != nil {
			return err
		}
		renewed = true
		return nil
	})
	return renewed, err
}

// MarkRunning crosses the no-replay boundary immediately before the executor is invoked, and returns what to
// invoke it with. From here on an Execution whose lease lapses is unknown, never retried.
func (s *Store) MarkRunning(ctx context.Context, id uuid.UUID) (ExecutionRequest, error) {
	var payload ExecutionRequest
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		row, err := getRequest(ctx, tx, id, true)
		if err != nil {
			return err
		}
		execution, err := lockExecution(ctx, tx, id)
		if err != nil {
			return err
		}
		if row.State != action_servicepb.ActionState_ACTION_STATE_DISPATCHING || execution.State != ExecutionDispatching {
			return &ConflictError{
				Reason:  ConflictNotStartable,
				Message: fmt.Sprintf("cannot start execution in %s/%s", storedState(row.State), execution.State),
			}
		}
		at := now()
		if err := sqlcdb.New(tx).StartExecution(ctx, id, string(ExecutionRunning), &at); err != nil {
			return err
		}
		if err := advance(ctx, tx, &row, action_servicepb.ActionState_ACTION_STATE_RUNNING, at, nil); err != nil {
			return err
		}
		payload = ExecutionRequest{
			RequestID: row.ID, ExecutionID: execution.ID, Action: row.Action, Arguments: row.Arguments,
			Caller: row.Caller, ExecutionProfile: row.ExecutionProfile,
		}
		return nil
	})
	return payload, err
}

// FinishExecution records the terminal outcome of the attempt that holds the lease.
//
// An outcome that arrives after the lease lapsed and the sweep ended the Execution as unknown is accepted as a
// reconciliation, still gated on the same lease: it never starts a second effect, it records the truth about the
// one attempt made.
func (s *Store) FinishExecution(ctx context.Context, id uuid.UUID, lease Lease, outcome ExecutionOutcome) error {
	if err := outcome.Validate(); err != nil {
		return err
	}
	document := jsonParam(jsonValue(outcome.Result))
	var encoded []byte
	var field *string
	if typed := outcome.RPCResult; typed != nil {
		data, err := typed.Binary()
		if err != nil {
			return err
		}
		encoded = data
		if typed.Field != "" {
			field = &typed.Field
		}
		document = nil
	}
	failure, err := encodeExecutionError(outcome.Error)
	if err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		row, err := getRequest(ctx, tx, id, true)
		if err != nil {
			return err
		}
		execution, err := lockExecution(ctx, tx, id)
		if err != nil {
			return err
		}
		if !execution.ownedBy(lease) {
			return &ConflictError{
				Reason:  ConflictLeaseNotOwned,
				Message: "caller is not the recognized owner of this execution's lease",
			}
		}
		at := now()
		var completedAt, reconciledAt *time.Time
		switch execution.State {
		case ExecutionDispatching, ExecutionRunning:
			completedAt = &at
		case ExecutionUnknown:
			reconciledAt = &at
		default:
			return &ConflictError{Reason: ConflictNotFinishable, Message: fmt.Sprintf("cannot finish execution in %s", execution.State)}
		}
		if err := sqlcdb.New(tx).FinishExecution(ctx, sqlcdb.FinishExecutionParams{
			RequestID:   id,
			State:       string(outcome.State),
			ResultJson:  document,
			ResultProto: encoded, ResultField: field,
			Failure:      failure,
			CompletedAt:  completedAt,
			ReconciledAt: reconciledAt,
		}); err != nil {
			return err
		}
		return advance(ctx, tx, &row, terminalActionStates[outcome.State], at, nil)
	})
}

// ExpireStaleLeases ends the Executions in flight whose lease lapsed as unknown, and returns their requests in ID
// order. It never replays them: the effect may have happened.
//
// The recorded reason tells an operator whether the executor is gone (EXECUTOR_LOST: its own health heartbeat
// is also older than executorHealthTimeout) or only this attempt stopped renewing (LEASE_EXPIRED). Both are
// equally final.
func (s *Store) ExpireStaleLeases(ctx context.Context, executorHealthTimeout time.Duration) ([]uuid.UUID, error) {
	var expired []uuid.UUID
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		at := now()
		q := sqlcdb.New(tx)
		candidates, err := q.ExpiredCandidates(ctx, &at)
		if err != nil {
			return err
		}
		for _, id := range candidates {
			row, err := getRequest(ctx, tx, id, true)
			if err != nil {
				return err
			}
			// The Execution may have finished or renewed while this waited for the request.
			executorID, err := q.LockExpired(ctx, id, &at)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			silent, err := executorSilentSince(ctx, tx, executorID, at.Add(-executorHealthTimeout))
			if err != nil {
				return err
			}
			reason := action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_LEASE_EXPIRED
			if silent {
				reason = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_EXECUTOR_LOST
			}
			if err := sqlcdb.New(tx).ExpireExecution(ctx, sqlcdb.ExpireExecutionParams{
				RequestID:   id,
				State:       string(ExecutionUnknown),
				Failure:     unknownOutcomeError(reason),
				CompletedAt: &at,
			}); err != nil {
				return err
			}
			if err := advance(ctx, tx, &row, action_servicepb.ActionState_ACTION_STATE_EXECUTION_UNKNOWN, at, nil); err != nil {
				return err
			}
			expired = append(expired, id)
		}
		return nil
	})
	return expired, err
}

// executorSilentSince reports whether the executor has not recorded a heartbeat since the time, or ever.
func executorSilentSince(ctx context.Context, q *sql.Tx, executorID *string, since time.Time) (bool, error) {
	if executorID == nil {
		return true, nil
	}
	heartbeatAt, err := sqlcdb.New(q).Heartbeat(ctx, *executorID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return heartbeatAt.Before(since), nil
}

// RecordExecutorHeartbeat notes that the executor is alive, apart from any one attempt's lease.
func (s *Store) RecordExecutorHeartbeat(ctx context.Context, executorID string) error {
	if executorID == "" {
		return invalid("an executor heartbeat needs an executor")
	}
	return sqlcdb.New(s.db).RecordHeartbeat(ctx, executorID, now())
}

// NamedStart keys LastExecutionStarts: an Action group, the Identity incarnation that submitted the request, and the
// value of its `name` argument.
type NamedStart struct {
	Group       string
	IdentityUID string
	Name        string
}

// LastExecutionStarts is when an Execution of the Action named action, in each of groups, last started, for each
// Identity caller and value of the request's `name` argument. Requests without one, and those of ServiceAccount
// callers, are left out.
func (s *Store) LastExecutionStarts(ctx context.Context, groups []string, action string) (map[NamedStart]time.Time, error) {
	rows, err := sqlcdb.New(s.db).LastExecutionStarts(ctx, groups, action)
	if err != nil {
		return nil, err
	}
	starts := make(map[NamedStart]time.Time, len(rows))
	for _, row := range rows {
		starts[NamedStart{Group: row.ActionGroup, IdentityUID: row.CallerIdentityUID, Name: row.Name}] = row.StartedAt
	}
	return starts, nil
}
