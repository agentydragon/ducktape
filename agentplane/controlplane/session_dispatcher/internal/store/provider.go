package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const ProviderNotifyChannel = "agentplane_dispatcher_provider"

func (s *Store) ListProviderSubscriptions(ctx context.Context, provider string, after uuid.NullUUID, limit int, caller ServiceCaller) ([]*dispatcherpb.ProviderSubscription, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT w.subscription_id, w.source_spec, w.created_at, w.expires_at, w.accepted IS TRUE,
		s.execution_identity_name, s.execution_identity_uid::text
		FROM mailbox_subscription w JOIN session s USING (session_id)
		WHERE w.provider = $1 AND w.provider_spiffe_id = $2 AND ($3::uuid IS NULL OR w.subscription_id > $3)
		  AND w.cancelled_at IS NULL AND w.accepted IS NOT FALSE AND w.expires_at > statement_timestamp()
		  AND s.closed_at IS NULL
		ORDER BY w.subscription_id LIMIT $4`, provider, caller.SPIFFEID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*dispatcherpb.ProviderSubscription
	for rows.Next() {
		sub := &dispatcherpb.ProviderSubscription{}
		var created, expires time.Time
		var name, uid sql.NullString
		if err := rows.Scan(&sub.SubscriptionId, &sub.SourceSpec, &created, &expires, &sub.Accepted, &name, &uid); err != nil {
			return nil, err
		}
		if name.Valid && uid.Valid {
			sub.Identity = &identitypb.Identity{Name: name.String, Uid: uid.String}
		}
		sub.CreatedAt, sub.ExpiresAt = timestamppb.New(created), timestamppb.New(expires)
		result = append(result, sub)
	}
	return result, rows.Err()
}

// DeliverProviderObservation resolves all destinations from the provider's own subscriptions.
// Lock every Session in the same order before touching shared content or testing eligibility.
// Otherwise overlapping fanouts can deadlock, or a cancellation can win while we wait.
func (s *Store) DeliverProviderObservation(ctx context.Context, event MailboxEvent, caller ServiceCaller) ([]*dispatcherpb.ProviderDelivery, error) {
	results := make([]*dispatcherpb.ProviderDelivery, len(event.SubscriptionIDs))
	byID := make(map[string]*dispatcherpb.ProviderDelivery, len(results))
	for i, id := range event.SubscriptionIDs {
		results[i] = &dispatcherpb.ProviderDelivery{SubscriptionId: id, Outcome: dispatcherpb.ProviderDelivery_OUTCOME_NOT_FOUND}
		byID[id] = results[i]
	}
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		var sessions pq.StringArray
		if err := tx.QueryRowContext(ctx, `SELECT ARRAY(SELECT DISTINCT session_id FROM mailbox_subscription
			WHERE provider = $1 AND provider_spiffe_id = $2 AND subscription_id = ANY($3::uuid[])
			ORDER BY session_id)`, event.Provider, caller.SPIFFEID, pq.Array(event.SubscriptionIDs)).Scan(&sessions); err != nil {
			return err
		}
		mailboxes := make(map[string]*Mailbox, len(sessions))
		for _, sessionID := range sessions {
			mailbox, err := lockMailbox(ctx, tx, sessionID, caller)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			mailboxes[sessionID] = mailbox
		}
		matches, err := providerMatches(ctx, tx, event, caller, sessions, mailboxes, byID)
		if err != nil {
			return err
		}
		for _, sessionID := range sessions {
			ids := matches[sessionID]
			if len(ids) == 0 {
				continue
			}
			delivery := event
			delivery.SubscriptionIDs = ids
			entry, err := appendMailboxEvent(ctx, tx, mailboxes[sessionID], delivery)
			if err != nil {
				return err
			}
			for _, id := range ids {
				byID[id].Outcome = dispatcherpb.ProviderDelivery_OUTCOME_DELIVERED
				byID[id].Cursor = entry.Cursor
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// Use one eligibility timestamp after taking the locks. A committed match remains a
// successful replay even after cancellation or close. appendMailboxEvent checks its bytes.
func providerMatches(ctx context.Context, tx *sql.Tx, event MailboxEvent, caller ServiceCaller, sessions pq.StringArray,
	mailboxes map[string]*Mailbox, byID map[string]*dispatcherpb.ProviderDelivery,
) (map[string][]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT w.subscription_id, w.session_id, w.cancelled_at IS NOT NULL,
		w.expires_at <= statement_timestamp(), w.accepted, w.decision_cursor, d.cursor,
		COALESCE(w.subscription_id::text = ANY(d.subscription_ids), false)
		FROM mailbox_subscription w LEFT JOIN mailbox_delivery d ON d.session_id = w.session_id
		  AND d.kind = $5 AND d.provider = w.provider AND d.source_event_key = $4
		WHERE w.provider = $1 AND w.provider_spiffe_id = $2 AND w.subscription_id = ANY($3::uuid[])
		  AND w.session_id = ANY($6::varchar[]) FOR UPDATE OF w`,
		event.Provider, caller.SPIFFEID, pq.Array(event.SubscriptionIDs), event.SourceEventKey, mailboxEventKind, sessions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := make(map[string][]string)
	for rows.Next() {
		var id, sessionID string
		var cancelled, expired, delivered bool
		var accepted sql.NullBool
		var decision, cursor sql.NullInt64
		if err := rows.Scan(&id, &sessionID, &cancelled, &expired, &accepted, &decision, &cursor, &delivered); err != nil {
			return nil, err
		}
		mailbox := mailboxes[sessionID]
		if mailbox == nil {
			continue
		}
		result := byID[id]
		switch {
		case delivered && accepted.Bool && cursor.Int64 > decision.Int64:
			matches[sessionID] = append(matches[sessionID], id)
		case cancelled || mailbox.Closed:
			result.Outcome = dispatcherpb.ProviderDelivery_OUTCOME_CANCELLED
		case expired:
			result.Outcome = dispatcherpb.ProviderDelivery_OUTCOME_EXPIRED
		case !accepted.Valid:
			result.Outcome = dispatcherpb.ProviderDelivery_OUTCOME_PENDING
		case !accepted.Bool:
			result.Outcome = dispatcherpb.ProviderDelivery_OUTCOME_REJECTED
		case cursor.Valid && cursor.Int64 <= decision.Int64:
			result.Outcome = dispatcherpb.ProviderDelivery_OUTCOME_BEFORE_DECISION
		default:
			matches[sessionID] = append(matches[sessionID], id)
		}
	}
	return matches, rows.Err()
}

// ReportProviderStatus writes only while the reporter still owns this watch.
// Health changes must not invalidate the owner's optimistic renewal version.
func (s *Store) ReportProviderStatus(ctx context.Context, id uuid.UUID, caller ServiceCaller, data []byte) error {
	return transaction(ctx, s.DB, func(tx *sql.Tx) error {
		var session string
		err := tx.QueryRowContext(ctx, `SELECT session_id FROM mailbox_subscription WHERE subscription_id=$1 AND provider_spiffe_id=$2
 AND accepted AND cancelled_at IS NULL AND expires_at>statement_timestamp() FOR SHARE`, id, caller.SPIFFEID).Scan(&session)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO subscription_provider_status AS p VALUES ($1,$2,$3)
 ON CONFLICT(subscription_id) DO UPDATE SET diagnostics=excluded.diagnostics,provider_spiffe_id=excluded.provider_spiffe_id
 WHERE (p.diagnostics,p.provider_spiffe_id) IS DISTINCT FROM (excluded.diagnostics,excluded.provider_spiffe_id)`, id, caller.SPIFFEID, data)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, "SELECT pg_notify($1,$2)", MailboxNotifyChannel, session)
		return err
	})
}

func (s *Store) ProviderStatuses(ctx context.Context, session string, caller Caller) ([][]byte, error) {
	scope, args := OwnerScope(caller, "s.", 2)
	rows, err := s.DB.QueryContext(ctx, `SELECT p.diagnostics FROM subscription_provider_status p
 JOIN mailbox_subscription w USING(subscription_id,provider_spiffe_id)
 JOIN session s USING(session_id)
 WHERE session_id=$1 AND w.accepted AND w.cancelled_at IS NULL AND w.expires_at>statement_timestamp()
 AND `+scope+` ORDER BY p.subscription_id`, append([]any{session}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var data [][]byte
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		data = append(data, b)
	}
	return data, rows.Err()
}
