package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcherconfig"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var ErrSubscriptionInactive = errors.New("subscription cancelled or expired")

// SubscriptionSpec is assembled by Dispatcher. The provider principal comes from
// trusted routing configuration. Source is the serialized provider-specific proto.
type SubscriptionSpec struct {
	Provider         string
	ProviderSPIFFEID string
	Source           []byte
	Key              string
	Days             int32
}

type Subscription struct {
	ID             uuid.UUID
	SessionID      string
	Source         []byte
	Key            string
	Days           int32
	Version        int64
	ExpiresAt      time.Time
	Cancelled      bool
	Accepted       *bool
	DecisionCursor *int64
}

var (
	ErrSubscriptionConflict = errors.New("subscription key already used for different arguments")
	ErrSubscriptionVersion  = errors.New("subscription version changed")
	ErrSubscriptionQuota    = errors.New("active subscription quota exceeded")
)

const subscriptionColumns = `subscription_id, session_id, source_spec, coalesce(creation_key, ''), coalesce(lifetime_days, 0),
	revision, expires_at, cancelled_at IS NOT NULL, accepted, decision_cursor`

func scanSubscription(row interface{ Scan(...any) error }) (*Subscription, error) {
	var sub Subscription
	err := row.Scan(&sub.ID, &sub.SessionID, &sub.Source, &sub.Key, &sub.Days, &sub.Version, &sub.ExpiresAt, &sub.Cancelled, &sub.Accepted, &sub.DecisionCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

// Lock after the Session, before counting. Another Session of this Identity
// can concurrently take the last slot. Releases can only reduce usage.
func checkSubscriptionQuota(ctx context.Context, tx *sql.Tx, session string, exclude uuid.UUID, limits *dispatcherconfig.SubscriptionLimits) error {
	var owner sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT execution_identity_uid::text FROM session WHERE session_id=$1", session).Scan(&owner); err != nil {
		return err
	}
	if !owner.Valid {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "subscription-owner:"+owner.String); err != nil {
		return err
	}
	var count, others int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE session_id=$1),
		count(DISTINCT session_id) FILTER (WHERE session_id<>$1)
		FROM mailbox_subscription JOIN session USING(session_id)
		WHERE execution_identity_uid=$2 AND subscription_id<>$3 AND cancelled_at IS NULL AND accepted IS NOT FALSE AND expires_at>statement_timestamp()`, session, owner.String, exclude).Scan(&count, &others)
	if err != nil {
		return err
	}
	if count >= int(limits.GetActivePerSession()) || others >= int(limits.GetSessionsPerIdentity()) {
		return ErrSubscriptionQuota
	}
	return nil
}

func (s *Store) CreateSubscription(ctx context.Context, sessionID string, spec SubscriptionSpec, limits *dispatcherconfig.SubscriptionLimits, caller Caller) (*Subscription, error) {
	var sub *Subscription
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		mailbox, err := lockMailbox(ctx, tx, sessionID, caller)
		if err != nil {
			return err
		}
		if mailbox.ID == uuid.Nil {
			return ErrNoMailbox
		}
		sub, err = scanSubscription(tx.QueryRowContext(ctx, "SELECT "+subscriptionColumns+" FROM mailbox_subscription WHERE session_id=$1 AND creation_key=$2", sessionID, spec.Key))
		if err == nil {
			if sub.Days != spec.Days || !bytes.Equal(sub.Source, spec.Source) {
				return ErrSubscriptionConflict
			}
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		if err := checkSubscriptionQuota(ctx, tx, sessionID, uuid.Nil, limits); err != nil {
			return err
		}
		sub, err = scanSubscription(tx.QueryRowContext(ctx, `INSERT INTO mailbox_subscription
			(session_id, provider, provider_spiffe_id, source_spec, expires_at, creation_key, lifetime_days)
			VALUES ($1,$2,$3,$4,statement_timestamp()+$5::integer*interval '24 hours',$6,$5)
			RETURNING `+subscriptionColumns, sessionID, spec.Provider, spec.ProviderSPIFFEID, spec.Source, spec.Days, spec.Key))
		return err
	})
	if err != nil {
		return nil, err
	}
	return sub, nil
}

func (s *Store) GetSubscription(ctx context.Context, session string, id uuid.UUID, caller Caller) (*Subscription, error) {
	scope, args := OwnerScope(caller, "s.", 3)
	return scanSubscription(s.DB.QueryRowContext(ctx, "SELECT "+subscriptionColumns+` FROM mailbox_subscription
		JOIN session s USING(session_id) WHERE session_id=$1 AND subscription_id=$2 AND `+scope, append([]any{session, id}, args...)...))
}

func (s *Store) ListSubscriptions(ctx context.Context, session string, after int64, caller Caller) ([]*Subscription, error) {
	if _, err := s.GetMailbox(ctx, session, caller); err != nil {
		return nil, err
	}
	scope, args := OwnerScope(caller, "s.", 3)
	rows, err := s.DB.QueryContext(ctx, "SELECT "+subscriptionColumns+` FROM mailbox_subscription
		JOIN session s USING(session_id) WHERE session_id=$1 AND revision>$2 AND `+scope+`
		ORDER BY revision LIMIT 128`, append([]any{session, after}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []*Subscription
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, sub)
	}
	return result, rows.Err()
}

type Renewal struct {
	Version int64
	Days    int32
	Limits  *dispatcherconfig.SubscriptionLimits
}

// UpdateSubscription cancels when renewal is nil. Both operations serialize
// with decisions, Session close and other changes to this Session's quota.
func (s *Store) UpdateSubscription(ctx context.Context, session string, id uuid.UUID, renewal *Renewal, caller Caller) (*Subscription, error) {
	var sub *Subscription
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		mailbox, err := lockMailbox(ctx, tx, session, caller)
		if err != nil {
			return err
		}
		sub, err = scanSubscription(tx.QueryRowContext(ctx, "SELECT "+subscriptionColumns+" FROM mailbox_subscription WHERE session_id=$1 AND subscription_id=$2 FOR UPDATE", session, id))
		if err != nil {
			return err
		}
		if renewal == nil {
			if sub.Cancelled {
				return nil
			}
			sub, err = scanSubscription(tx.QueryRowContext(ctx, "UPDATE mailbox_subscription SET cancelled_at=statement_timestamp() WHERE subscription_id=$1 RETURNING "+subscriptionColumns, id))
			return err
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		if sub.Cancelled || (sub.Accepted != nil && !*sub.Accepted) {
			return ErrSubscriptionInactive
		}
		if renewal.Version != sub.Version {
			return ErrSubscriptionVersion
		}
		// Serialize even a still-live renewal with a concurrent claim on
		// the owner's last slot as the original expiry passes.
		if err := checkSubscriptionQuota(ctx, tx, session, id, renewal.Limits); err != nil {
			return err
		}
		sub, err = scanSubscription(tx.QueryRowContext(ctx, "UPDATE mailbox_subscription SET expires_at=statement_timestamp()+$2::integer*interval '24 hours' WHERE subscription_id=$1 RETURNING "+subscriptionColumns, id, renewal.Days))
		return err
	})
	if err != nil {
		return nil, err
	}
	return sub, nil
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

// cancelWatches runs under the admission lock. Only the closing transition
// consumes live rows. The close trigger remains a fallback for old replicas.
func cancelWatches(ctx context.Context, tx *sql.Tx, session string, caller Caller) error {
	rows, err := tx.QueryContext(ctx, `WITH ended AS (
		UPDATE mailbox_subscription SET cancelled_at = statement_timestamp()
		WHERE session_id = $1 AND cancelled_at IS NULL AND accepted IS NOT FALSE
		  AND expires_at > statement_timestamp()
		RETURNING subscription_id, source_spec
	) SELECT subscription_id, source_spec FROM ended ORDER BY subscription_id`, session)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	var sources []json.RawMessage
	for rows.Next() {
		var id string
		var spec []byte
		if err := rows.Scan(&id, &spec); err != nil {
			return err
		}
		source := new(notificationspb.Source)
		if err := proto.Unmarshal(spec, source); err != nil {
			return err
		}
		data, err := protojson.Marshal(source)
		if err != nil {
			return err
		}
		ids = append(ids, id)
		sources = append(sources, data)
	}
	if err := rows.Err(); err != nil || len(ids) == 0 {
		return err
	}
	mailbox, err := lockMailbox(ctx, tx, session, caller)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		Message   string            `json:"message"`
		Cancelled []json.RawMessage `json:"cancelled"`
	}{"Closing this Session cancelled these subscriptions. Check for missed updates and resubscribe with fresh keys if needed.", sources})
	if err != nil {
		return err
	}
	// Each subscription can only be cancelled once, even across close/reopen cycles.
	_, err = appendMailboxEvent(ctx, tx, mailbox, MailboxEvent{Provider: "dispatcher", SourceEventKey: "subscriptions-cancelled:" + ids[0], SubscriptionIDs: ids, Payload: payload})
	return err
}

// AnnounceSubscriptionCutover is explicitly enabled only after old watches
// retire. A fixed cutoff excludes new Sessions even if the process restarts.
// The stable event key makes retries safe across replicas.
func (s *Store) AnnounceSubscriptionCutover(ctx context.Context, before time.Time, caller ServiceCaller) error {
	var after string
	for {
		var id string
		err := s.DB.QueryRowContext(ctx, `SELECT s.session_id FROM session s
            JOIN session_mailbox USING(session_id)
            WHERE s.session_id>$1 AND s.created_at<$2 AND s.closed_at IS NULL
            AND s.environment_deleted_at IS NULL
            ORDER BY s.session_id LIMIT 1`, after, before).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = s.AppendMailboxEvent(ctx, id, MailboxEvent{
			Provider: "dispatcher", SourceEventKey: "subscription-cutover-v1",
			Payload: []byte("The subscription service changed. Old watches have stopped. Check current source state for missed changes and resubscribe to anything you still need using fresh keys. Existing inbox entries are preserved."),
		}, caller)
		if err != nil && !errors.Is(err, ErrSessionClosed) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNoMailbox) {
			return err
		}
		after = id
	}
}
