package store

import (
	"context"
	"database/sql"
	"errors"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/lib/pq"
)

// SessionHead reads the durable head after a queue key becomes runnable. The
// in-process queue never decides ordering or whether a Session is complete.
func (s *Store) SessionHead(ctx context.Context, sessionID string) (*Session, *Dispatch, error) {
	session, err := scanSession(s.DB.QueryRowContext(ctx,
		"SELECT "+sessionColumns+" FROM session WHERE session_id=$1 AND state_value=$2 AND closed_at IS NULL AND environment_deleted_at IS NULL", sessionID, SessionWaitingState))
	if err == nil {
		return session, nil, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	head, err := scanDispatch(s.DB.QueryRowContext(ctx, `SELECT `+dispatchColumns+` FROM dispatch AS d WHERE d.session_id=$1 AND d.state_value=$2
		AND NOT EXISTS (SELECT 1 FROM dispatch earlier WHERE earlier.session_id=d.session_id
			AND earlier.position<d.position AND earlier.state_value IN ($2,$3))
		AND NOT EXISTS (SELECT 1 FROM session o WHERE o.session_id=d.session_id
			AND (o.state_value IN ($4,$5) OR o.closed_at IS NOT NULL OR o.environment_deleted_at IS NOT NULL)) ORDER BY d.position LIMIT 1`, sessionID, QueueState, DeliveringState, SessionWaitingState, SessionInProgressState))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	return nil, head, err
}

// WakeCommands includes cancelled work that can still have an external wake in flight.
func (s *Store) WakeCommands(ctx context.Context, sessionID, sandboxName, sandboxUID string) ([]*Dispatch, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT "+dispatchColumns+` FROM dispatch AS d
		WHERE session_id=$1 AND sandbox_name=$2 AND sandbox_uid=$3
		AND (state_value=$4 OR wake_from_incarnation IS NOT NULL) ORDER BY position`, sessionID, sandboxName, sandboxUID, QueueState)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*Dispatch
	for rows.Next() {
		row, err := scanDispatch(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// SessionsWithPendingWork includes stranded in-flight work even when no lease row exists.
func (s *Store) SessionsWithPendingWork(ctx context.Context) ([]*Session, error) {
	return s.querySessions(ctx, `SELECT `+sessionColumns+` FROM session
		WHERE session.environment_deleted_at IS NULL AND (session.state_value = ANY($1) OR EXISTS (
			SELECT 1 FROM dispatch d WHERE d.session_id=session.session_id AND d.state_value = ANY($2)))`,
		pq.Array([]dispatcherpb.SessionStatus_Materialization{SessionWaitingState, SessionInProgressState}), pq.Array([]dispatcherpb.DeliveryState{QueueState, DeliveringState}))
}

// MarkDeliveryAttempt authorizes forwarding under the same Session lock as CloseSession.
// If close wins, return the claimed command to the held queue in this transaction.
// Once committed, the RPC may reach the host even after a close. Requeue, restart and
// lease handoff preserve that possibility.
func (s *Store) MarkDeliveryAttempt(ctx context.Context, id string, owner SessionOwner) (bool, error) {
	marked := false
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		current, err := ownerMatch(ctx, tx, owner)
		if err != nil || !current {
			return err
		}
		blocker, err := sessionClosedBlocker()
		if err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `UPDATE dispatch AS d
			SET delivery_attempted=d.delivery_attempted OR (o.closed_at IS NULL),
				state_value=CASE WHEN o.closed_at IS NOT NULL THEN $4 ELSE d.state_value END,
				delivery_blocker=CASE WHEN o.closed_at IS NOT NULL THEN $5 ELSE d.delivery_blocker END,
				updated_at=CASE WHEN o.closed_at IS NOT NULL THEN now() ELSE d.updated_at END
			FROM session AS o
			WHERE d.command_id=$1 AND d.session_id=$2 AND o.session_id=d.session_id AND d.state_value=$3
			RETURNING o.closed_at IS NULL`, id, owner.SessionID, DeliveringState, QueueState, blocker).Scan(&marked)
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
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		current, err := ownerMatch(ctx, tx, owner)
		if err != nil || !current {
			return err
		}
		// A nil `[]byte` stores an empty bytea, which reads back as an empty admission; only a nil
		// interface stores NULL.
		var payload any
		if admission != nil {
			payload, err = Wire(admission)
			if err != nil {
				return err
			}
		}
		blocker, err := sessionClosedBlocker()
		if err != nil {
			return err
		}
		result, err = scanDispatch(tx.QueryRowContext(ctx, `UPDATE dispatch AS d
			SET state_value=CASE WHEN $3::integer=$7 AND d.state_value=$8 AND d.delivery_attempted THEN $9::integer ELSE $3 END,
				reason=$4, admission=$5, updated_at=now(),
				delivery_blocker=CASE WHEN $3=$8 AND o.closed_at IS NOT NULL THEN $10 ELSE d.delivery_blocker END
			FROM session AS o
			WHERE d.command_id=$1 AND d.session_id=$2 AND o.session_id=d.session_id AND d.state_value = ANY($6)
				AND (d.state_value<>$8 OR o.closed_at IS NULL)
			RETURNING `+dispatchColumns,
			id, owner.SessionID, to, nullIfEmpty(reason), payload, pq.Array(from), FailedState, QueueState, UnknownState, blocker))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if result != nil {
			return notify(ctx, tx, owner.SessionID)
		}
		return nil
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
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		// ownerMatch takes admission's Session lock before the lease row, so
		// enqueue either precedes rejection or observes its terminal outcome.
		current, err := ownerMatch(ctx, tx, owner)
		if err != nil || !current {
			return err
		}
		result, err = scanSession(tx.QueryRowContext(ctx, `UPDATE session SET state_value=$3,reason=$4,updated_at=now()
			WHERE session_id=$1 AND session_id=$2 AND state_value = ANY($5)
			AND (state_value<>$6 OR closed_at IS NULL) RETURNING `+sessionColumns,
			id, owner.SessionID, to, nullIfEmpty(reason), pq.Array(from), SessionWaitingState))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if rejectQueued {
			if _, err := tx.ExecContext(ctx, `UPDATE dispatch SET state_value=CASE WHEN delivery_attempted THEN $5::integer ELSE $3::integer END,reason='session_rejected',updated_at=now()
				WHERE session_id=$1 AND session_id=$2 AND state_value=$4`, id, owner.SessionID, FailedState, QueueState, UnknownState); err != nil {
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
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		var err error
		current, err = ownerMatch(ctx, tx, owner)
		if err != nil || !current {
			return err
		}
		blocker, err := sessionClosedBlocker()
		if err != nil {
			return err
		}
		dispatches, err := tx.ExecContext(ctx, `UPDATE dispatch AS d
			SET state_value=$2, reason='dispatcher_restarted', updated_at=now(),
				delivery_blocker=CASE WHEN o.closed_at IS NOT NULL THEN $4 ELSE d.delivery_blocker END
			FROM session AS o WHERE d.session_id=$1 AND o.session_id=d.session_id AND d.state_value=$3`,
			owner.SessionID, QueueState, DeliveringState, blocker)
		if err != nil {
			return err
		}
		sessions, err := tx.ExecContext(ctx, `UPDATE session SET state_value=$2, reason='dispatcher_restarted', updated_at=now()
			WHERE session_id=$1 AND state_value=$3`, owner.SessionID, SessionWaitingState, SessionInProgressState)
		if err != nil {
			return err
		}
		dispatchCount, err := dispatches.RowsAffected()
		if err != nil {
			return err
		}
		sessionCount, err := sessions.RowsAffected()
		if err != nil || dispatchCount+sessionCount == 0 {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
	return current, err
}

// NoteWaiting changes only a still-queued row under the current Session lease.
func (s *Store) NoteWaiting(ctx context.Context, id string, owner SessionOwner, reason string) error {
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		current, err := ownerMatch(ctx, tx, owner)
		if err != nil || !current {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE dispatch SET reason=$3,updated_at=now()
			WHERE command_id=$1 AND session_id=$2 AND state_value=$4 AND reason IS DISTINCT FROM $3
			AND EXISTS (SELECT 1 FROM session WHERE session_id=$2 AND closed_at IS NULL)`,
			id, owner.SessionID, reason, QueueState)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			return notify(ctx, tx, owner.SessionID)
		}
		return nil
	})
}

func (s *Store) NoteSessionWaiting(ctx context.Context, id string, owner SessionOwner, reason string) error {
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		current, err := ownerMatch(ctx, tx, owner)
		if err != nil || !current {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE session SET reason=$3,updated_at=now()
			WHERE session_id=$1 AND session_id=$2 AND state_value=$4 AND reason IS DISTINCT FROM $3 AND closed_at IS NULL`,
			id, owner.SessionID, reason, SessionWaitingState)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n > 0 {
			return notify(ctx, tx, owner.SessionID)
		}
		return nil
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
	table, key := wakeTable(session)
	waiting := waitingState(session)
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		current, err := ownerMatch(ctx, tx, owner)
		if err != nil || !current {
			return err
		}
		// A preparation pass or an authorized wake may outlast a close.
		// Keep its wake observation but retain the closed blocker for held commands.
		result, err := tx.ExecContext(ctx, `WITH desired AS (
				SELECT CASE WHEN NOT $6::boolean AND closed_at IS NOT NULL THEN $7::bytea ELSE $3::bytea END AS blocker
				FROM session WHERE session_id=$2
			)
			UPDATE `+table+` SET delivery_blocker=desired.blocker,wake_assessment=$4,updated_at=now()
			FROM desired WHERE `+key+`=$1 AND session_id=$2 AND state_value=$5
			AND (delivery_blocker IS DISTINCT FROM desired.blocker OR wake_assessment IS DISTINCT FROM $4)`,
			id, owner.SessionID, blockerBytes, assessmentBytes, waiting, session, closedBlocker)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return err
		}
		return notify(ctx, tx, owner.SessionID)
	})
}
