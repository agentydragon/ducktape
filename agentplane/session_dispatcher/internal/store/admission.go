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
	return s.setAdmission(ctx, sessionID, caller, closeSession)
}

// ReopenSession reopens the Session's admission: held commands resume in their original order, notices
// resume, and the SESSION_CLOSED blockers clear. A deleted required Environment refuses reopening.
// Reopening an open Session changes nothing while its required Environment exists.
func (s *Store) ReopenSession(ctx context.Context, sessionID string, caller Caller) (*Session, error) {
	return s.setAdmission(ctx, sessionID, caller, reopenSession)
}

// ArchiveSession atomically closes admission and marks the Session archived.
func (s *Store) ArchiveSession(ctx context.Context, sessionID string, caller Caller) (*Session, error) {
	return s.setAdmission(ctx, sessionID, caller, archiveSession)
}

// UnarchiveSession makes the Session visible without reopening its admission.
func (s *Store) UnarchiveSession(ctx context.Context, sessionID string, caller Caller) (*Session, error) {
	return s.setAdmission(ctx, sessionID, caller, unarchiveSession)
}

type admissionChange int

const (
	closeSession admissionChange = iota
	reopenSession
	archiveSession
	unarchiveSession
)

// assignments reads the locked Session. Return no assignments for a retry:
// even an identical UPDATE advances the Session watch version.
func (change admissionChange) assignments(current *Session) (string, error) {
	switch change {
	case closeSession:
		if current.ClosedAt != nil {
			return "", nil
		}
		return "closed_at=now()", nil
	case reopenSession:
		if current.EnvironmentDeletedAt != nil {
			return "", ErrSandboxDeleted
		}
		if current.ArchivedAt != nil {
			return "", ErrSessionArchived
		}
		if current.ClosedAt == nil {
			return "", nil
		}
		return "closed_at=NULL", nil
	case archiveSession:
		if current.ArchivedAt != nil {
			return "", nil
		}
		return "archived_at=now(),closed_at=COALESCE(closed_at,now())", nil
	case unarchiveSession:
		if current.ArchivedAt == nil {
			return "", nil
		}
		return "archived_at=NULL", nil
	default:
		return "", errors.New("unknown Session admission change")
	}
}

func (change admissionChange) updateQueue(ctx context.Context, tx *sql.Tx, sessionID string) error {
	if change == unarchiveSession {
		return nil
	}
	blocker, err := sessionClosedBlocker()
	if err != nil {
		return err
	}
	if change == reopenSession {
		_, err = tx.ExecContext(ctx, "UPDATE dispatch SET delivery_blocker=NULL,updated_at=now() WHERE session_id=$1 AND state_value=$2 AND delivery_blocker=$3",
			sessionID, QueueState, blocker)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE dispatch SET delivery_blocker=$2,updated_at=now() WHERE session_id=$1 AND state_value=$3",
			sessionID, blocker, QueueState)
	}
	return err
}

// setAdmission runs change under the Session lock, so it is ordered with every command enqueue, and wakes
// the delivery and notice workers when it changed something.
func (s *Store) setAdmission(ctx context.Context, sessionID string, caller Caller, change admissionChange) (*Session, error) {
	var result *Session
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if err := sessionLock(ctx, tx, sessionID); err != nil {
			return err
		}
		query, arguments := sessionForCaller(sessionID, caller)
		current, err := scanSession(tx.QueryRowContext(ctx, query+" FOR UPDATE", arguments...))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		assignments, err := change.assignments(current)
		if err != nil {
			return err
		}
		if assignments == "" {
			result = current
			return nil
		}
		if current.ClosedAt == nil && (change == closeSession || change == archiveSession) {
			// Closing would release the Identity while a restore may already be running.
			var transferring bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_handoff WHERE session_id=$1 AND completed_at IS NULL)", sessionID).Scan(&transferring); err != nil {
				return err
			}
			if transferring {
				return ErrHandoff
			}
			if err := cancelWatches(ctx, tx, sessionID, caller); err != nil {
				return err
			}
		}
		update := "UPDATE session SET " + assignments + ",updated_at=now() WHERE session_id=$1 RETURNING " + sessionColumns
		result, err = scanSession(tx.QueryRowContext(ctx, update, sessionID))
		if err != nil {
			return err
		}
		if err := change.updateQueue(ctx, tx, sessionID); err != nil {
			return err
		}
		if err := notify(ctx, tx, sessionID); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, MailboxNotifyChannel, sessionID)
	})
	return result, err
}
