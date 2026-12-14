package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

var ErrSubscriptionInactive = errors.New("subscription cancelled or expired")

// SubscriptionSpec is assembled by Dispatcher. The provider principal comes from
// trusted routing configuration. Source is the serialized provider-specific proto.
type SubscriptionSpec struct {
	Provider         string
	ProviderSPIFFEID string
	Source           []byte
	ExpiresAt        time.Time
}

func (s *Store) CreateSubscription(ctx context.Context, sessionID string, spec SubscriptionSpec, caller Caller) (uuid.UUID, error) {
	var id uuid.UUID
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		mailbox, err := lockMailbox(ctx, tx, sessionID, caller)
		if err != nil {
			return err
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		if mailbox.ID == uuid.Nil {
			return ErrNoMailbox
		}
		return tx.QueryRowContext(ctx, `INSERT INTO mailbox_subscription
			(session_id, provider, provider_spiffe_id, source_spec, expires_at)
			VALUES ($1, $2, $3, $4, $5) RETURNING subscription_id`,
			sessionID, spec.Provider, spec.ProviderSPIFFEID, spec.Source, spec.ExpiresAt).Scan(&id)
	})
	return id, err
}

func (s *Store) CancelSubscription(ctx context.Context, sessionID string, id uuid.UUID, caller Caller) error {
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if _, err := lockMailbox(ctx, tx, sessionID, caller); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE mailbox_subscription
			SET cancelled_at = COALESCE(cancelled_at, statement_timestamp())
			WHERE session_id = $1 AND subscription_id = $2`, sessionID, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// SubscriptionDecision is also the readable inbox payload. A temporary
// failure leaves the subscription pending, without a decision.
type SubscriptionDecision struct {
	Accepted bool   `json:"accepted"`
	Detail   string `json:"detail,omitempty"`
}

// DecideSubscription serializes with cancellation and Session close. The first
// decision wins. Retries return its original entry even if source state changed.
func (s *Store) DecideSubscription(ctx context.Context, id uuid.UUID, decision SubscriptionDecision, caller ServiceCaller) (*MailboxEntry, error) {
	var sessionID, provider string
	err := s.DB.QueryRowContext(ctx, `SELECT session_id, provider FROM mailbox_subscription
		WHERE subscription_id = $1 AND provider_spiffe_id = $2`, id, caller.SPIFFEID).Scan(&sessionID, &provider)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var entry *MailboxEntry
	err = transaction(ctx, s.DB, func(tx *sql.Tx) error {
		mailbox, err := lockMailbox(ctx, tx, sessionID, caller)
		if err != nil {
			return err
		}
		var cursor sql.NullInt64
		var active bool
		err = tx.QueryRowContext(ctx, `SELECT decision_cursor, cancelled_at IS NULL AND expires_at > statement_timestamp()
			FROM mailbox_subscription WHERE subscription_id = $1 AND session_id = $2 AND provider_spiffe_id = $3
			FOR UPDATE`, id, sessionID, caller.SPIFFEID).Scan(&cursor, &active)
		if err != nil {
			return err
		}
		if cursor.Valid {
			entry, err = scanMailboxEntry(tx.QueryRowContext(ctx, `SELECT `+mailboxEntryColumns+` FROM mailbox_entry
				WHERE session_id = $1 AND cursor = $2`, sessionID, cursor.Int64))
			return err
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		if !active {
			return ErrSubscriptionInactive
		}
		if !decision.Accepted && strings.TrimSpace(decision.Detail) == "" {
			return errors.New("rejection requires an explanation")
		}
		payload, err := json.Marshal(decision)
		if err != nil {
			return err
		}
		entry, err = insertMailboxEntry(ctx, tx, mailbox, `INSERT INTO mailbox_entry
			(session_id, cursor, kind, provider, source_event_key, subscription_ids, payload)
			VALUES ($1, $2, $3, $4, $5, ARRAY[$6::text], $7)`,
			mailboxEventKind, provider, "subscription-decision:"+id.String(), id.String(), payload)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE mailbox_subscription SET accepted = $2, decision_cursor = $3
			WHERE subscription_id = $1`, id, decision.Accepted, entry.Cursor)
		return err
	})
	if err != nil {
		return nil, err
	}
	return entry, nil
}
