package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"github.com/google/uuid"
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
// resume, and the SESSION_CLOSED blockers clear. A deleted required Environment, or a deleting or retired
// HarnessStore, refuses reopening.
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

// changes reads the locked Session. A retry changes nothing: even an identical UPDATE advances the
// Session watch version.
func (change admissionChange) changes(current *Session) (bool, error) {
	switch change {
	case closeSession:
		return current.ClosedAt == nil, nil
	case reopenSession:
		if current.EnvironmentDeletedAt != nil {
			return false, ErrEnvironmentDeleted
		}
		if current.ArchivedAt != nil {
			return false, ErrSessionArchived
		}
		return current.ClosedAt != nil, nil
	case archiveSession:
		return current.ArchivedAt == nil, nil
	case unarchiveSession:
		return current.ArchivedAt != nil, nil
	default:
		return false, errors.New("unknown Session admission change")
	}
}

func (change admissionChange) update(ctx context.Context, q *sqlcdb.Queries, sessionID string) (*Session, error) {
	var row sqlcdb.CloseSessionAdmissionRow
	var err error
	switch change {
	case closeSession:
		row, err = q.CloseSessionAdmission(ctx, sessionID)
	case reopenSession:
		var reopened sqlcdb.ReopenSessionAdmissionRow
		reopened, err = q.ReopenSessionAdmission(ctx, sessionID)
		row = sqlcdb.CloseSessionAdmissionRow(reopened)
	case archiveSession:
		var archived sqlcdb.ArchiveSessionRow
		archived, err = q.ArchiveSession(ctx, sessionID)
		row = sqlcdb.CloseSessionAdmissionRow(archived)
	case unarchiveSession:
		var unarchived sqlcdb.UnarchiveSessionRow
		unarchived, err = q.UnarchiveSession(ctx, sessionID)
		row = sqlcdb.CloseSessionAdmissionRow(unarchived)
	}
	if err != nil {
		return nil, err
	}
	return sessionFrom(sqlcdb.GetSessionRow(row))
}

func (change admissionChange) updateQueue(ctx context.Context, q *sqlcdb.Queries, sessionID string) error {
	if change == unarchiveSession {
		return nil
	}
	blocker, err := sessionClosedBlocker()
	if err != nil {
		return err
	}
	if change == reopenSession {
		return q.ReleaseClosedQueue(ctx, sessionID, int32(QueueState), blocker)
	}
	return q.HoldQueue(ctx, blocker, sessionID, int32(QueueState))
}

// setAdmission runs change under the Session lock, so it is ordered with every command enqueue, and wakes
// the delivery and notice workers when it changed something.
func (s *Store) setAdmission(ctx context.Context, sessionID string, caller Caller, change admissionChange) (*Session, error) {
	var result *Session
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		if err := sessionLock(ctx, q, sessionID); err != nil {
			return err
		}
		current, err := lockSessionForCaller(ctx, q, sessionID, caller)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		changed, err := change.changes(current)
		if err != nil {
			return err
		}
		if !changed {
			result = current
			return nil
		}
		if change == reopenSession && current.Continuation != nil {
			// Ordered with HarnessStore deletion, which closed Sessions do not block.
			uid, err := uuid.Parse(current.Continuation.GetHarnessStoreUid())
			if err != nil {
				return err
			}
			if err := lockHarnessStore(ctx, q, uid); err != nil {
				return err
			}
		}
		if current.ClosedAt == nil && (change == closeSession || change == archiveSession) {
			// Closing would release the Identity while a restore may already be running.
			transferring, err := q.SessionHandoffInProgress(ctx, sessionID)
			if err != nil {
				return err
			}
			if transferring {
				return ErrHandoff
			}
			if err := cancelWatches(ctx, tx, q, sessionID, caller); err != nil {
				return err
			}
		}
		if result, err = change.update(ctx, q, sessionID); err != nil {
			return err
		}
		if err := change.updateQueue(ctx, q, sessionID); err != nil {
			return err
		}
		if err := notify(ctx, tx, sessionID); err != nil {
			return err
		}
		return postgres.Notify(ctx, tx, MailboxNotifyChannel, sessionID)
	})
	return result, err
}
