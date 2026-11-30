package inbox

import (
	"context"
	"database/sql"
	"errors"
	"time"

	entrystorage "github.com/agentydragon/ducktape/agentplane/notification_service/internal/inbox/internal/entry"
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

// Notice is the latest message sent to an inbox's Session naming the entries that await the agent.
type Notice struct {
	// CommandID is the durable command ID the notice is submitted under, so a retry is the same command.
	CommandID     uuid.UUID
	ThroughCursor int64
	// Text is the exact message, fixed when the notice is prepared.
	Text      string
	Attempted bool
	Admitted  bool
	Confirmed bool
	Error     *string
	// HistoryCursor is the History cursor through which receipts have been copied.
	HistoryCursor int64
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

func latestNotice(ctx context.Context, tx transaction.Tx, inboxID uuid.UUID) (*Notice, error) {
	var notice Notice
	var noticeError sql.NullString
	err := tx.QueryRowContext(ctx, `
		SELECT command_id, through_cursor, text, attempted, admitted, confirmed, error, runner_cursor
		FROM notice WHERE inbox_id = $1`, inboxID).Scan(&notice.CommandID, &notice.ThroughCursor, &notice.Text,
		&notice.Attempted, &notice.Admitted, &notice.Confirmed, &noticeError, &notice.HistoryCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if noticeError.Valid {
		notice.Error = &noticeError.String
	}
	return &notice, nil
}

// AppendTx records a prepared event of a subscription in its inbox: the inbox's entry for the event, appended at
// the next cursor unless it already holds one, and the subscription's match with it. The caller holds the
// inbox's row locked for update in tx.
func (s *Store) AppendTx(ctx context.Context, tx transaction.Tx, inboxID, subscriptionID uuid.UUID, input model.AppendInput) error {
	cursor, found, err := entrystorage.Lookup(ctx, tx, inboxID, input.Key)
	if err != nil {
		return err
	}
	if !found {
		var messages int64
		if err := tx.QueryRowContext(ctx,
			`SELECT last_cursor, (SELECT count(*) FROM message WHERE inbox_id = $1) FROM inbox WHERE id = $1`,
			inboxID).Scan(&cursor, &messages); err != nil {
			return err
		}
		if cursor-messages >= int64(s.quotas.EntriesPerInbox) {
			return &QuotaError{Quota: EntriesPerInbox, Limit: s.quotas.EntriesPerInbox}
		}
		cursor++
		if _, err := tx.ExecContext(ctx, `UPDATE inbox SET last_cursor = $2, next_attempt = CASE
			WHEN delivery_error IS NOT NULL AND next_attempt IS NOT NULL THEN next_attempt
			ELSE LEAST(next_attempt, now())
		END WHERE id = $1`, inboxID, cursor); err != nil {
			return err
		}
		if err := entrystorage.Insert(ctx, tx, inboxID, cursor, input, now()); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO subscription_match (subscription_id, cursor) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
		subscriptionID, cursor)
	return err
}

// Cleanup expires acknowledged payloads older than 30 days and deletes inboxes retired that long ago, for
// up to 100 inboxes after afterID in ID order. It returns the last inbox it covered, or nil once there are no
// more. Entries keep their event identity, so a replay after payload expiry cannot notify again.
func (s *Store) Cleanup(ctx context.Context, afterID *uuid.UUID) (*uuid.UUID, error) {
	var last *uuid.UUID
	err := s.transaction(ctx, func(tx transaction.Tx) error {
		cutoff := now().Add(-30 * 24 * time.Hour)
		rows, err := tx.QueryContext(ctx, `
			SELECT id, retired, updated_at, expired_through, acknowledged FROM inbox
			WHERE id > $1 ORDER BY id LIMIT 100 FOR UPDATE SKIP LOCKED`, startAfter(afterID))
		if err != nil {
			return err
		}
		type candidate struct {
			id             uuid.UUID
			retired        bool
			updatedAt      time.Time
			expiredThrough int64
			acknowledged   int64
		}
		var candidates []candidate
		for rows.Next() {
			var c candidate
			if err := rows.Scan(&c.id, &c.retired, &c.updatedAt, &c.expiredThrough, &c.acknowledged); err != nil {
				rows.Close()
				return err
			}
			candidates = append(candidates, c)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, c := range candidates {
			id := c.id
			last = &id
			if c.retired && c.updatedAt.Before(cutoff) {
				if _, err := tx.ExecContext(ctx, `DELETE FROM inbox WHERE id = $1`, c.id); err != nil {
					return err
				}
				continue
			}
			if err := expirePayloads(ctx, tx, c.id, c.expiredThrough, c.acknowledged, cutoff); err != nil {
				return err
			}
		}
		return nil
	})
	return last, err
}

// expirePayloads drops the oldest acknowledged payloads, at most 1000, up to the first one
// created since the cutoff, and moves the inbox's expired prefix over them.
func expirePayloads(ctx context.Context, tx transaction.Tx, inboxID uuid.UUID, expiredThrough, acknowledged int64, cutoff time.Time) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT cursor, created_at FROM entry WHERE inbox_id = $1 AND cursor > $2 AND cursor <= $3 ORDER BY cursor LIMIT 1000`,
		inboxID, expiredThrough, acknowledged)
	if err != nil {
		return err
	}
	through := expiredThrough
	for rows.Next() {
		var cursor int64
		var createdAt time.Time
		if err := rows.Scan(&cursor, &createdAt); err != nil {
			rows.Close()
			return err
		}
		if !createdAt.Before(cutoff) {
			break
		}
		through = cursor
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if through == expiredThrough {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE entry SET payload = NULL, action_state = NULL, action_at = NULL, action_actor_kind = NULL, action_actor_namespace = NULL, action_actor_name = NULL, action_actor_issuer = NULL, action_actor_subject = NULL, action_actor_identity_name = NULL, action_actor_identity_uid = NULL, mergeability_repository = NULL, mergeability_base_ref = NULL, mergeability_head_sha = NULL, mergeability_base_sha = NULL, mergeability_previous = NULL, mergeability_current = NULL, mergeability_observed_at = NULL, mergeability_observed_at_submicro_nanos = NULL, merge_commit_sha = NULL, merge_commit_base_sha = NULL, merge_commit_head_sha = NULL, message_body = NULL, message_from_session = NULL WHERE inbox_id = $1 AND cursor > $2 AND cursor <= $3`,
		inboxID, expiredThrough, through); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE inbox SET expired_through = $2 WHERE id = $1`, inboxID, through)
	return err
}
