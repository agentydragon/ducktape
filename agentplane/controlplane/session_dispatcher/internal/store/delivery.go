package store

import (
	"context"
	"database/sql"
	"errors"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
)

// SessionHead reads the durable head after a queue key becomes runnable. The
// in-process queue never decides ordering or whether a Session is complete.
func (s *Store) SessionHead(ctx context.Context, sessionID string) (*Session, *Dispatch, error) {
	row, err := s.q.SessionHead(ctx, sessionID, int32(SessionWaitingState))
	if err == nil {
		session, err := sessionFrom(sqlcdb.GetSessionRow(row))
		return session, nil, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	head, err := s.q.SessionHeadDispatch(ctx, sqlcdb.SessionHeadDispatchParams{
		SessionID: sessionID, QueuedState: int32(QueueState), DeliveringState: int32(DeliveringState),
		SessionWaitingState: int32(SessionWaitingState), SessionInProgressState: int32(SessionInProgressState),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	dispatch, err := dispatchFrom(head)
	return nil, dispatch, err
}

// WakeCommands includes cancelled work that can still have an external wake in flight.
func (s *Store) WakeCommands(ctx context.Context, sessionID, environmentName, environmentUID string) ([]*Dispatch, error) {
	rows, err := s.q.WakeCommands(ctx, sqlcdb.WakeCommandsParams{
		SessionID: sessionID, EnvironmentName: environmentName, EnvironmentUID: environmentUID, QueuedState: int32(QueueState),
	})
	if err != nil {
		return nil, err
	}
	return dispatchesFrom(rows)
}

// SessionsWithPendingWork includes stranded in-flight work even when no lease row exists.
func (s *Store) SessionsWithPendingWork(ctx context.Context) ([]*Session, error) {
	rows, err := s.q.SessionsWithPendingWork(ctx,
		[]int32{int32(SessionWaitingState), int32(SessionInProgressState)}, []int32{int32(QueueState), int32(DeliveringState)})
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows)
}

// MarkDeliveryAttempt authorizes forwarding under the same Session lock as CloseSession.
// If close wins, return the claimed command to the held queue in this transaction.
// Once committed, the RPC may reach the host even after a close. Requeue, restart and
// lease handoff preserve that possibility.
func (s *Store) MarkDeliveryAttempt(ctx context.Context, id string, owner SessionOwner) (bool, error) {
	marked := false
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		blocker, err := sessionClosedBlocker()
		if err != nil {
			return err
		}
		marked, err = q.MarkDeliveryAttempt(ctx, sqlcdb.MarkDeliveryAttemptParams{
			QueuedState: int32(QueueState), ClosedBlocker: blocker, CommandID: id, SessionID: owner.SessionID,
			DeliveringState: int32(DeliveringState),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil || marked {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
	return marked, err
}

func (s *Store) Settle(ctx context.Context, id string, owner SessionOwner, from []dispatcherpb.DeliveryState, to dispatcherpb.DeliveryState, reason string, admission *eventlogpb.EventEntry) (*Dispatch, error) {
	var result *Dispatch
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		payload, err := wireOptional(admission)
		if err != nil {
			return err
		}
		blocker, err := sessionClosedBlocker()
		if err != nil {
			return err
		}
		fromStates := make([]int32, len(from))
		for i, state := range from {
			fromStates[i] = int32(state)
		}
		row, err := q.SettleDispatch(ctx, sqlcdb.SettleDispatchParams{
			ToState: int32(to), FailedState: int32(FailedState), QueuedState: int32(QueueState), UnknownState: int32(UnknownState),
			Reason: nullIfEmpty(reason), Admission: payload, ClosedBlocker: blocker, CommandID: id, SessionID: owner.SessionID,
			FromStates: fromStates,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if result, err = dispatchFrom(row); err != nil {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
	return result, err
}

func (s *Store) SettleSession(ctx context.Context, id string, owner SessionOwner, from []dispatcherpb.SessionStatus_Materialization, to dispatcherpb.SessionStatus_Materialization, reason string) (*Session, error) {
	return s.settleSession(ctx, id, owner, from, to, reason, false)
}

// RejectSession records a proven placement-owner rejection and fails only commands that have
// not left the queue. An older FAILED row alone cannot supply this evidence.
func (s *Store) RejectSession(ctx context.Context, id string, owner SessionOwner, from []dispatcherpb.SessionStatus_Materialization, reason string) (*Session, error) {
	return s.settleSession(ctx, id, owner, from, SessionFailedState, reason, true)
}

func (s *Store) settleSession(ctx context.Context, id string, owner SessionOwner, from []dispatcherpb.SessionStatus_Materialization, to dispatcherpb.SessionStatus_Materialization, reason string, rejectQueued bool) (*Session, error) {
	var result *Session
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		// ownerMatch takes admission's Session lock before the lease row, so
		// enqueue either precedes rejection or observes its terminal outcome.
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		fromStates := make([]int32, len(from))
		for i, state := range from {
			fromStates[i] = int32(state)
		}
		row, err := q.SettleSession(ctx, sqlcdb.SettleSessionParams{
			ToState: int32(to), Reason: nullIfEmpty(reason), TargetID: id, SessionID: owner.SessionID,
			FromStates: fromStates, WaitingState: int32(SessionWaitingState),
		})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if result, err = sessionFrom(sqlcdb.GetSessionRow(row)); err != nil {
			return err
		}
		if rejectQueued {
			if err := q.RejectQueuedDispatches(ctx, sqlcdb.RejectQueuedDispatchesParams{
				UnknownState: int32(UnknownState), FailedState: int32(FailedState), TargetID: id, SessionID: owner.SessionID,
				QueuedState: int32(QueueState),
			}); err != nil {
				return err
			}
		}
		return notify(ctx, tx, owner.SessionID)
	})
	return result, err
}

// RecoverSession requeues only this Session's uncertain in-flight work under its lease.
// Runtime command/session IDs make replay safe after a lost reply.
func (s *Store) RecoverSession(ctx context.Context, owner SessionOwner) (bool, error) {
	current := false
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		var err error
		current, err = ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		blocker, err := sessionClosedBlocker()
		if err != nil {
			return err
		}
		dispatchCount, err := q.RequeueDeliveringDispatches(ctx, sqlcdb.RequeueDeliveringDispatchesParams{
			QueuedState: int32(QueueState), ClosedBlocker: blocker, SessionID: owner.SessionID, DeliveringState: int32(DeliveringState),
		})
		if err != nil {
			return err
		}
		sessionCount, err := q.RequeueInProgressSession(ctx, int32(SessionWaitingState), owner.SessionID, int32(SessionInProgressState))
		if err != nil || dispatchCount+sessionCount == 0 {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
	return current, err
}

// NoteWaiting changes only a still-queued row under the current Session lease.
func (s *Store) NoteWaiting(ctx context.Context, id string, owner SessionOwner, reason string) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		n, err := q.NoteDispatchWaiting(ctx, sqlcdb.NoteDispatchWaitingParams{
			Reason: reason, CommandID: id, SessionID: owner.SessionID, QueuedState: int32(QueueState),
		})
		if err != nil || n == 0 {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
}

func (s *Store) NoteSessionWaiting(ctx context.Context, id string, owner SessionOwner, reason string) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		n, err := q.NoteSessionWaiting(ctx, sqlcdb.NoteSessionWaitingParams{
			Reason: reason, TargetID: id, SessionID: owner.SessionID, WaitingState: int32(SessionWaitingState),
		})
		if err != nil || n == 0 {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
}

// SetDeliveryAssessment stores the typed blocker and latest wake observation on a queued receipt.
// The protobuf bytes and PostgreSQL notification commit together so every WatchDispatches replica
// can reread the updated facts even when DeliveryState and reason are unchanged.
func (s *Store) SetDeliveryAssessment(
	ctx context.Context,
	id string,
	owner SessionOwner,
	session bool,
	blocker *environmentpb.DeliveryBlocker,
	assessment *environmentpb.WakeAssessment,
) error {
	if assessment == nil {
		return errors.New("wake assessment is required")
	}
	blockerBytes, err := wireOptional(blocker)
	if err != nil {
		return err
	}
	assessmentBytes, err := Wire(assessment)
	if err != nil {
		return err
	}
	closedBlocker, err := sessionClosedBlocker()
	if err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		current, err := ownerMatch(ctx, tx, q, owner)
		if err != nil || !current {
			return err
		}
		var changed int64
		if session {
			changed, err = q.SetSessionDeliveryAssessment(ctx, sqlcdb.SetSessionDeliveryAssessmentParams{
				Blocker: blockerBytes, WakeAssessment: assessmentBytes, TargetID: id, SessionID: owner.SessionID,
				WaitingState: int32(SessionWaitingState),
			})
		} else {
			changed, err = q.SetDispatchDeliveryAssessment(ctx, sqlcdb.SetDispatchDeliveryAssessmentParams{
				ClosedBlocker: closedBlocker, Blocker: blockerBytes, SessionID: owner.SessionID, WakeAssessment: assessmentBytes,
				CommandID: id, QueuedState: int32(QueueState),
			})
		}
		if err != nil || changed == 0 {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
}
