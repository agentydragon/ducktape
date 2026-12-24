package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/wake"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
)

// ReserveWakeAttempt counts distinct guarded wake generations per authenticated
// caller across replicas. A retry of the same generation spends no new budget.
func (s *Store) ReserveWakeAttempt(ctx context.Context, caller wake.WakeBudgetKey, sandboxUID string, generation int64) (time.Duration, error) {
	return s.reserveWakeAttempt(ctx, caller, sandboxUID, generation, false)
}

// SharedWakeBudget also participates in a guarded Environment record write.
type SharedWakeBudget struct{ Store *Store }

func (b SharedWakeBudget) ReserveWakeAttempt(ctx context.Context, caller wake.WakeBudgetKey, sandboxUID string, generation int64) (time.Duration, error) {
	return b.Store.reserveWakeAttempt(ctx, caller, sandboxUID, generation, true)
}

func (s *Store) reserveWakeAttempt(ctx context.Context, caller wake.WakeBudgetKey, sandboxUID string, generation int64, shared bool) (time.Duration, error) {
	var delay time.Duration
	err := s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		var err error
		delay, err = reserveInTx(ctx, q, caller, sandboxUID, generation, shared)
		return err
	})
	return delay, err
}

func (b SharedWakeBudget) Debit(ctx context.Context, tx *sql.Tx, caller wake.WakeBudgetKey, uid string, generation int64) (time.Duration, error) {
	return reserveInTx(ctx, b.Store.q.WithTx(tx), caller, uid, generation, true)
}

// wakeBudget is a caller's attempts in the window and whether one already spent this generation.
type wakeBudget struct {
	attempts  int64
	oldest    time.Time
	duplicate bool
}

func reserveInTx(ctx context.Context, q *sqlcdb.Queries, caller wake.WakeBudgetKey, sandboxUID string, generation int64, shared bool) (time.Duration, error) {
	var lockKey string
	if caller.ServiceSPIFFEID != "" {
		if caller.Namespace != "" || caller.Name != "" || caller.UID != "" {
			return 0, errors.New("service wake budget cannot contain account fields")
		}
		if err := auth.ValidateServiceCallers([]string{caller.ServiceSPIFFEID}); err != nil {
			return 0, err
		}
		lockKey = "dispatcher-service-wake:" + caller.ServiceSPIFFEID
	} else {
		if caller.Namespace == "" || caller.Name == "" || caller.UID == "" {
			return 0, errors.New("wake caller namespace, name and UID are required")
		}
		// Keep sharing a lock with older writers that stored attempts without a UID.
		lockKey = "dispatcher-wake:" + caller.Namespace + ":" + caller.Name
	}
	if err := q.AdvisoryXactLock(ctx, lockKey); err != nil {
		return 0, err
	}
	if shared {
		if err := lockLiveSandbox(ctx, q, sandboxUID, true); err != nil {
			if errors.Is(err, ErrSandboxDeleted) {
				return 0, wake.ErrTargetGone
			}
			return 0, err
		}
	}
	now, err := q.ClockTimestamp(ctx)
	if err != nil {
		return 0, err
	}
	windowStart := now.Add(-WakeWindow)
	var budget wakeBudget
	if caller.ServiceSPIFFEID != "" {
		if err := q.DeleteExpiredServiceWakeAttempts(ctx, windowStart); err != nil {
			return 0, err
		}
		row, err := q.ServiceWakeBudget(ctx, sqlcdb.ServiceWakeBudgetParams{
			WindowStart: windowStart, SandboxUID: sandboxUID, WakeGeneration: generation, ServiceSpiffeID: caller.ServiceSPIFFEID,
		})
		if err != nil {
			return 0, err
		}
		budget = wakeBudget{attempts: row.Attempts, oldest: row.Oldest, duplicate: row.Duplicate}
	} else {
		if err := q.DeleteExpiredWakeAttempts(ctx, windowStart); err != nil {
			return 0, err
		}
		row, err := q.AccountWakeBudget(ctx, sqlcdb.AccountWakeBudgetParams{
			WindowStart: windowStart, SandboxUID: sandboxUID, WakeGeneration: generation,
			CallerNamespace: caller.Namespace, CallerName: caller.Name, CallerUID: caller.UID,
		})
		if err != nil {
			return 0, err
		}
		budget = wakeBudget{attempts: row.Attempts, oldest: row.Oldest, duplicate: row.Duplicate}
	}
	if budget.duplicate {
		return 0, nil
	}
	if budget.attempts >= WakeLimit {
		return max(budget.oldest.Add(WakeWindow).Sub(now), time.Millisecond), nil
	}
	if caller.ServiceSPIFFEID != "" {
		return 0, q.InsertServiceWakeAttempt(ctx, sqlcdb.InsertServiceWakeAttemptParams{
			SandboxUID: sandboxUID, WakeGeneration: generation, AttemptedAt: now, ServiceSpiffeID: caller.ServiceSPIFFEID,
		})
	}
	return 0, q.InsertWakeAttempt(ctx, sqlcdb.InsertWakeAttemptParams{
		SandboxUID: sandboxUID, WakeGeneration: generation, AttemptedAt: now,
		CallerNamespace: caller.Namespace, CallerName: caller.Name, CallerUID: caller.UID,
	})
}

// A null incarnation means no wake cycle; the empty string means a wake before
// any incarnation existed. The distinction is retained from the Python schema.
func (s *Store) NoteWaking(ctx context.Context, id string, owner SessionOwner, incarnation *string, isSession bool, assessment *environmentpb.WakeAssessment) (bool, error) {
	value := ""
	if incarnation != nil {
		value = *incarnation
	}
	assessmentBytes, err := Wire(assessment)
	if err != nil {
		return false, err
	}
	var stillQueued bool
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		// Persist uncertainty before the external wake call; cancellation must retain it.
		var n int64
		if isSession {
			n, err = q.NoteSessionWaking(ctx, sqlcdb.NoteSessionWakingParams{
				Incarnation: value, WakeAssessment: assessmentBytes, TargetID: id, SessionID: owner.SessionID,
				WaitingState: int32(SessionWaitingState),
			})
		} else {
			n, err = q.NoteDispatchWaking(ctx, sqlcdb.NoteDispatchWakingParams{
				Incarnation: value, WakeAssessment: assessmentBytes, CommandID: id, SessionID: owner.SessionID,
				WaitingState: int32(QueueState),
			})
		}
		if err != nil || n == 0 {
			return err
		}
		stillQueued = true
		return notify(ctx, tx, owner.SessionID)
	})
	return stillQueued, err
}

func (s *Store) NoteWakeRequestedAt(ctx context.Context, id string, owner SessionOwner, isSession bool, requestedAt time.Time) (*time.Time, error) {
	var result *time.Time
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		var requested time.Time
		if isSession {
			requested, err = q.NoteSessionWakeRequestedAt(ctx, sqlcdb.NoteSessionWakeRequestedAtParams{
				RequestedAt: requestedAt, TargetID: id, SessionID: owner.SessionID, WaitingState: int32(SessionWaitingState),
			})
		} else {
			requested, err = q.NoteDispatchWakeRequestedAt(ctx, sqlcdb.NoteDispatchWakeRequestedAtParams{
				RequestedAt: requestedAt, CommandID: id, SessionID: owner.SessionID, WaitingState: int32(QueueState),
			})
		}
		if err == nil {
			result = &requested
			return notify(ctx, tx, owner.SessionID)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var old sql.NullTime
		if isSession {
			old, err = q.SessionWakeRequestedAt(ctx, id, owner.SessionID, int32(SessionWaitingState))
		} else {
			old, err = q.DispatchWakeRequestedAt(ctx, id, owner.SessionID, int32(QueueState))
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		result = optionalTime(old)
		return nil
	})
	return result, err
}

func (s *Store) ClearWakeState(ctx context.Context, id string, owner SessionOwner, isSession bool) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		var n int64
		if isSession {
			n, err = q.ClearSessionWakeState(ctx, id, owner.SessionID, int32(SessionWaitingState))
		} else {
			n, err = q.ClearDispatchWakeState(ctx, id, owner.SessionID, int32(QueueState))
		}
		if err != nil || n == 0 {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
}

// FailExpiredWake returns a positive remaining duration if the PostgreSQL
// deadline has not arrived. A nil row and zero duration means no live request.
func (s *Store) FailExpiredWake(
	ctx context.Context,
	id string,
	owner SessionOwner,
	isSession bool,
	reason string,
	blocker *environmentpb.DeliveryBlocker,
	assessment *environmentpb.WakeAssessment,
) (*Dispatch, *Session, time.Duration, error) {
	if assessment == nil {
		return nil, nil, 0, errors.New("wake assessment is required")
	}
	blockerBytes, err := wireOptional(blocker)
	if err != nil {
		return nil, nil, 0, err
	}
	assessmentBytes, err := Wire(assessment)
	if err != nil {
		return nil, nil, 0, err
	}
	var dispatch *Dispatch
	var session *Session
	var remaining time.Duration
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		var requested time.Time
		if isSession {
			requested, err = q.LockSessionWakeRequest(ctx, id, owner.SessionID, int32(SessionWaitingState))
		} else {
			requested, err = q.LockDispatchWakeRequest(ctx, id, owner.SessionID, int32(QueueState))
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		now, err := q.ClockTimestamp(ctx)
		if err != nil {
			return err
		}
		remaining = requested.Add(WakeDeadline).Sub(now)
		if remaining > 0 {
			return nil
		}
		remaining = 0
		if isSession {
			var row sqlcdb.FailExpiredSessionWakeRow
			row, err = q.FailExpiredSessionWake(ctx, sqlcdb.FailExpiredSessionWakeParams{
				FailedState: int32(SessionFailedState), Reason: reason, Now: now, Blocker: blockerBytes,
				WakeAssessment: assessmentBytes, TargetID: id, SessionID: owner.SessionID, WaitingState: int32(SessionWaitingState),
			})
			if err == nil {
				session, err = sessionFrom(sqlcdb.GetSessionRow(row))
			}
		} else {
			var row sqlcdb.Dispatch
			row, err = q.FailExpiredDispatchWake(ctx, sqlcdb.FailExpiredDispatchWakeParams{
				UnknownState: int32(UnknownState), FailedState: int32(FailedState), Reason: reason, Now: now,
				Blocker: blockerBytes, WakeAssessment: assessmentBytes, CommandID: id, SessionID: owner.SessionID,
				QueuedState: int32(QueueState),
			})
			if err == nil {
				dispatch, err = dispatchFrom(row)
			}
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
	return dispatch, session, remaining, err
}
