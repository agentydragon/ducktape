package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
)

// sessionClosedBlocker is the delivery blocker of a command held by a closed Session. Its exact bytes
// identify it, so a reopen clears these and no other blocker.
func sessionClosedBlocker() ([]byte, error) {
	return Wire(&environmentpb.DeliveryBlocker{Kind: environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_SESSION_CLOSED})
}

// CloseSession closes the Session's admission. New commands, mailbox appends and acknowledgements are
// then refused with ErrSessionClosed; queued commands stay queued, marked with the SESSION_CLOSED
// blocker, and the delivery worker skips them. Closing a closed Session changes nothing.
func (s *Store) CloseSession(ctx context.Context, sessionID string, caller Caller) (*Session, error) {
	blocker, err := sessionClosedBlocker()
	if err != nil {
		return nil, err
	}
	return s.setAdmission(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		result, err := tx.ExecContext(ctx, "UPDATE session SET closed_at=now(),updated_at=now() WHERE session_id=$1 AND closed_at IS NULL", sessionID)
		if err != nil {
			return false, err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return false, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE dispatch SET delivery_blocker=$2,updated_at=now() WHERE session_id=$1 AND state_value=$3",
			sessionID, blocker, QueueState)
		return true, err
	})
}

// ReopenSession reopens the Session's admission: held commands resume in their original order, notices
// resume, and the SESSION_CLOSED blockers clear. A deleted required Environment refuses reopening.
// Reopening an open Session changes nothing while its required Environment exists.
func (s *Store) ReopenSession(ctx context.Context, sessionID string, caller Caller) (*Session, error) {
	blocker, err := sessionClosedBlocker()
	if err != nil {
		return nil, err
	}
	return s.setAdmission(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		var deleted bool
		if err := tx.QueryRowContext(ctx, "SELECT environment_deleted_at IS NOT NULL FROM session WHERE session_id=$1", sessionID).Scan(&deleted); err != nil {
			return false, err
		}
		if deleted {
			return false, ErrSandboxDeleted
		}
		result, err := tx.ExecContext(ctx, "UPDATE session SET closed_at=NULL,updated_at=now() WHERE session_id=$1 AND closed_at IS NOT NULL AND archived_at IS NULL", sessionID)
		if err != nil {
			return false, err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return false, err
		}
		if changed == 0 {
			var archived bool
			if err := tx.QueryRowContext(ctx, "SELECT archived_at IS NOT NULL FROM session WHERE session_id=$1", sessionID).Scan(&archived); err != nil {
				return false, err
			}
			if archived {
				return false, ErrSessionArchived
			}
			return false, nil
		}
		_, err = tx.ExecContext(ctx, "UPDATE dispatch SET delivery_blocker=NULL,updated_at=now() WHERE session_id=$1 AND state_value=$2 AND delivery_blocker=$3",
			sessionID, QueueState, blocker)
		return true, err
	})
}

// ArchiveSession atomically closes admission and marks the Session archived.
func (s *Store) ArchiveSession(ctx context.Context, sessionID string, caller Caller) (*Session, error) {
	blocker, err := sessionClosedBlocker()
	if err != nil {
		return nil, err
	}
	return s.setAdmission(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		result, err := tx.ExecContext(ctx, "UPDATE session SET archived_at=now(),closed_at=COALESCE(closed_at,now()),updated_at=now() WHERE session_id=$1 AND archived_at IS NULL", sessionID)
		if err != nil {
			return false, err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 0 {
			return false, err
		}
		_, err = tx.ExecContext(ctx, "UPDATE dispatch SET delivery_blocker=$2,updated_at=now() WHERE session_id=$1 AND state_value=$3", sessionID, blocker, QueueState)
		return true, err
	})
}

// UnarchiveSession makes the Session visible without reopening its admission.
func (s *Store) UnarchiveSession(ctx context.Context, sessionID string, caller Caller) (*Session, error) {
	return s.setAdmission(ctx, sessionID, caller, func(ctx context.Context, tx *sql.Tx) (bool, error) {
		result, err := tx.ExecContext(ctx, "UPDATE session SET archived_at=NULL,updated_at=now() WHERE session_id=$1 AND archived_at IS NOT NULL", sessionID)
		if err != nil {
			return false, err
		}
		changed, err := result.RowsAffected()
		return changed != 0, err
	})
}

// setAdmission runs change under the Session lock, so it is ordered with every command enqueue, and wakes
// the delivery and notice workers when it changed something.
func (s *Store) setAdmission(ctx context.Context, sessionID string, caller Caller, change func(context.Context, *sql.Tx) (bool, error)) (*Session, error) {
	var result *Session
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if err := sessionLock(ctx, tx, sessionID); err != nil {
			return err
		}
		query, arguments := sessionForCaller(sessionID, caller)
		if _, err := scanSession(tx.QueryRowContext(ctx, query+" FOR UPDATE", arguments...)); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		changed, err := change(ctx, tx)
		if err != nil {
			return err
		}
		if result, err = scanSession(tx.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM session WHERE session_id=$1", sessionID)); err != nil {
			return err
		}
		if !changed {
			return nil
		}
		if err := notify(ctx, tx, sessionID); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, MailboxNotifyChannel, sessionID)
	})
	return result, err
}
