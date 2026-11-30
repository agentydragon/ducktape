package inbox

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

// Inbox is one Session's inbox: the entries of every source its subscriptions follow, in the order they were
// committed. A cursor is an entry's position, from 1.
type Inbox struct {
	ID            uuid.UUID
	OwnerIdentity model.Identity
	SessionID     string
	// LastCursor is the cursor of the newest committed entry, or 0.
	LastCursor int64
	// Acknowledged moves only when the agent acknowledges.
	Acknowledged int64
	// Covered is the cursor up to which a notice names entries, independent of acknowledgement.
	Covered int64
	// ExpiredThrough is the cursor up to which payloads have expired.
	ExpiredThrough int64
	Retired        bool
	DeliveryError  *string
}

const inboxColumns = `id, session_id, last_cursor, acknowledged, covered, expired_through, retired,
	delivery_error, owner_identity_name, owner_identity_uid`

type rowScanner interface{ Scan(...any) error }

// scanInbox reads inboxColumns, then any columns the query adds into extra.
func scanInbox(row rowScanner, extra ...any) (Inbox, error) {
	var inbox Inbox
	var deliveryError sql.NullString
	if err := row.Scan(append([]any{
		&inbox.ID, &inbox.SessionID, &inbox.LastCursor, &inbox.Acknowledged,
		&inbox.Covered, &inbox.ExpiredThrough, &inbox.Retired, &deliveryError, &inbox.OwnerIdentity.Name, &inbox.OwnerIdentity.UID,
	}, extra...)...); err != nil {
		return Inbox{}, err
	}
	if deliveryError.Valid {
		inbox.DeliveryError = &deliveryError.String
	}
	return inbox, nil
}

// owned is the owner's inbox, locked for update. An inbox of another owner is not found.
func owned(ctx context.Context, tx transaction.Tx, inboxID uuid.UUID, owner Owner) (Inbox, error) {
	predicate, args := ownerPredicate(owner, "", 2)
	inbox, err := scanInbox(tx.QueryRowContext(ctx,
		`SELECT `+inboxColumns+` FROM inbox WHERE id = $1 AND `+predicate+` FOR UPDATE`,
		append([]any{inboxID}, args...)...))
	if errors.Is(err, sql.ErrNoRows) {
		return Inbox{}, ErrNotFound
	}
	return inbox, err
}

// ensureInbox creates a Session-keyed inbox or locks that Session's inbox for its exact execution Identity.
func (s *Store) ensureInbox(ctx context.Context, tx transaction.Tx, owner Owner, sessionID string) (Inbox, error) {
	if owner.Identity.Name == "" || owner.Identity.UID == "" {
		return Inbox{}, ErrNotFound
	}
	written := now()
	// Serialize creation per Identity to enforce its inbox quota.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, owner.Identity.Name+"/"+owner.Identity.UID); err != nil {
		return Inbox{}, err
	}
	var existing uuid.UUID
	identityPredicate, identityArgs := ownerPredicate(owner, "", 2)
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM inbox WHERE session_id = $1 AND `+identityPredicate,
		append([]any{sessionID}, identityArgs...)...).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		var count int
		if err := tx.QueryRowContext(ctx, `
			SELECT count(*) FROM inbox WHERE owner_identity_name = $1 AND owner_identity_uid = $2`,
			owner.Identity.Name, owner.Identity.UID).Scan(&count); err != nil {
			return Inbox{}, err
		}
		if count >= s.quotas.InboxesPerAccount {
			return Inbox{}, &QuotaError{Quota: InboxesPerAccount, Limit: s.quotas.InboxesPerAccount}
		}
	} else if err != nil {
		return Inbox{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO inbox (id, session_id,
			last_cursor, acknowledged, covered, expired_through, retired, updated_at, next_attempt, claim_until,
			owner_identity_name, owner_identity_uid)
		VALUES ($1, $2, 0, 0, 0, 0, false, $3, $3, $3, $4, $5)
		ON CONFLICT DO NOTHING`,
		uuid.New(), sessionID, written, owner.Identity.Name, owner.Identity.UID); err != nil {
		return Inbox{}, err
	}
	predicate, args := ownerPredicate(owner, "", 2)
	inbox, err := scanInbox(tx.QueryRowContext(ctx,
		`SELECT `+inboxColumns+` FROM inbox WHERE session_id = $1 AND `+predicate+` FOR UPDATE`,
		append([]any{sessionID}, args...)...))
	// Another Identity may already own this globally unique Session ID. Do not disclose it.
	if errors.Is(err, sql.ErrNoRows) {
		return Inbox{}, ErrNotFound
	}
	if err != nil {
		return Inbox{}, err
	}
	if inbox.Retired {
		return Inbox{}, ErrInboxRetired
	}
	return inbox, nil
}
