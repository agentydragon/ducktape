package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var ErrSubscriptionInactive = errors.New("subscription cancelled or expired")

// SubscriptionSpec is assembled by Dispatcher. The provider principal comes from
// trusted routing configuration. Source is the serialized provider-specific proto.
type SubscriptionSpec struct {
	WatchedSessionID string
	Provider         string
	ProviderSPIFFEID string
	Source           []byte
	Key              string
	Days             int32
}

type Subscription struct {
	Diagnostics    []byte // Only populated by GetSubscription for an active watch.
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

func subscriptionFrom(row sqlcdb.MailboxSubscription) (*Subscription, error) {
	id, err := uuid.Parse(row.SubscriptionID)
	if err != nil {
		return nil, err
	}
	sub := &Subscription{
		ID: id, SessionID: row.SessionID, Source: row.SourceSpec, Days: row.LifetimeDays.Int32, Version: row.Revision,
		ExpiresAt: row.ExpiresAt, Cancelled: row.CancelledAt.Valid,
	}
	if row.CreationKey != nil {
		sub.Key = *row.CreationKey
	}
	if row.Accepted.Valid {
		sub.Accepted = &row.Accepted.Bool
	}
	if row.DecisionCursor.Valid {
		sub.DecisionCursor = &row.DecisionCursor.Int64
	}
	return sub, nil
}

// subscriptionResult converts a subscription read, ErrNotFound when it found none.
func subscriptionResult(row sqlcdb.MailboxSubscription, err error) (*Subscription, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return subscriptionFrom(row)
}

// Lock after the Session, before counting. Another Session of this Identity
// can concurrently take the last slot. Releases can only reduce usage.
func checkSubscriptionQuota(ctx context.Context, q *sqlcdb.Queries, session string, exclude uuid.UUID, limits *dispatcherconfig.SubscriptionLimits) error {
	owner, err := q.SessionExecutionIdentityUID(ctx, session)
	if err != nil {
		return err
	}
	if owner == nil {
		return ErrNotFound
	}
	if err := q.AdvisoryXactLock(ctx, "subscription-owner:"+owner.String()); err != nil {
		return err
	}
	usage, err := q.SubscriptionQuotaUsage(ctx, session, owner.String(), exclude.String())
	if err != nil {
		return err
	}
	if usage.ThisSession >= int64(limits.GetActivePerSession()) || usage.OtherSessions >= int64(limits.GetSessionsPerIdentity()) {
		return ErrSubscriptionQuota
	}
	return nil
}

func (s *Store) CreateSubscription(ctx context.Context, sessionID string, spec SubscriptionSpec, limits *dispatcherconfig.SubscriptionLimits, caller Caller) (*Subscription, error) {
	var sub *Subscription
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		mailbox, err := lockMailbox(ctx, q, sessionID, caller)
		if err != nil {
			return err
		}
		sub, err = subscriptionResult(q.SubscriptionByKey(ctx, sessionID, spec.Key))
		if err == nil {
			same, err := sameSource(sub.Source, spec.Source)
			if err != nil {
				return err
			}
			if sub.Days != spec.Days || !same {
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
		if err := checkSubscriptionQuota(ctx, q, sessionID, uuid.Nil, limits); err != nil {
			return err
		}
		sub, err = subscriptionResult(q.InsertSubscription(ctx, sqlcdb.InsertSubscriptionParams{
			SessionID: sessionID, Provider: spec.Provider, ProviderSpiffeID: spec.ProviderSPIFFEID, SourceSpec: spec.Source,
			LifetimeDays: spec.Days, CreationKey: spec.Key,
		}))
		if err == nil && spec.WatchedSessionID != "" {
			err = q.InsertSessionSubscription(ctx, sub.ID.String(), spec.WatchedSessionID)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return sub, nil
}

func (s *Store) GetSubscription(ctx context.Context, session string, id uuid.UUID, caller Caller) (*Subscription, error) {
	scope := ScopeOf(caller)
	row, err := s.q.GetSubscriptionForCaller(ctx, sqlcdb.GetSubscriptionForCallerParams{
		SessionID: session, SubscriptionID: id.String(), Privileged: scope.Privileged, OwnerUids: scope.UIDs,
	})
	sub, err := subscriptionResult(row.MailboxSubscription, err)
	if err != nil {
		return nil, err
	}
	sub.Diagnostics = row.Diagnostics
	return sub, nil
}

func (s *Store) ListSubscriptions(ctx context.Context, session string, after int64, caller Caller) ([]*Subscription, error) {
	if _, err := s.GetMailbox(ctx, session, caller); err != nil {
		return nil, err
	}
	scope := ScopeOf(caller)
	rows, err := s.q.ListSubscriptionsForCaller(ctx, sqlcdb.ListSubscriptionsForCallerParams{
		SessionID: session, After: after, Privileged: scope.Privileged, OwnerUids: scope.UIDs,
	})
	if err != nil {
		return nil, err
	}
	var result []*Subscription
	for _, row := range rows {
		sub, err := subscriptionFrom(row.MailboxSubscription)
		if err != nil {
			return nil, err
		}
		result = append(result, sub)
	}
	return result, nil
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
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		mailbox, err := lockMailbox(ctx, q, session, caller)
		if err != nil {
			return err
		}
		sub, err = subscriptionResult(q.LockSubscription(ctx, session, id.String()))
		if err != nil {
			return err
		}
		if renewal == nil {
			if sub.Cancelled {
				return nil
			}
			sub, err = subscriptionResult(q.CancelSubscription(ctx, id.String()))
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
		if err := checkSubscriptionQuota(ctx, q, session, id, renewal.Limits); err != nil {
			return err
		}
		sub, err = subscriptionResult(q.RenewSubscription(ctx, renewal.Days, id.String()))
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
	owner, err := s.q.ProviderSubscriptionSession(ctx, id.String(), caller.SPIFFEID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sessionID, provider := owner.SessionID, owner.Provider
	var entry *MailboxEntry
	err = s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		mailbox, err := lockMailbox(ctx, q, sessionID, caller)
		if err != nil {
			return err
		}
		state, err := q.LockSubscriptionDecision(ctx, id.String(), sessionID, caller.SPIFFEID)
		if err != nil {
			return err
		}
		if state.DecisionCursor.Valid {
			row, err := q.GetMailboxEntry(ctx, sessionID, state.DecisionCursor.Int64)
			if err != nil {
				return err
			}
			entry, err = mailboxEntryFrom(row)
			return err
		}
		if mailbox.Closed {
			return ErrSessionClosed
		}
		if !state.Active {
			return ErrSubscriptionInactive
		}
		if !decision.Accepted && strings.TrimSpace(decision.Detail) == "" {
			return errors.New("rejection requires an explanation")
		}
		entry, err = recordSubscriptionDecision(ctx, tx, q, mailbox, provider, id.String(), decision)
		return err
	})
	if err != nil {
		return nil, err
	}
	return entry, nil
}

// The caller holds the open mailbox and a still-pending, active assignment.
func recordSubscriptionDecision(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, mailbox *Mailbox, provider, id string, decision SubscriptionDecision) (*MailboxEntry, error) {
	payload, err := json.Marshal(decision)
	if err != nil {
		return nil, err
	}
	entry, err := insertMailboxEntry(ctx, tx, q, mailbox, func(cursor int64) error {
		return q.InsertMailboxEvent(ctx, sqlcdb.InsertMailboxEventParams{
			SessionID: mailbox.SessionID, Cursor: cursor, Kind: mailboxEventKind, Provider: provider,
			SourceEventKey: "subscription-decision:" + id, SubscriptionIds: []string{id}, Payload: payload,
		})
	})
	if err != nil {
		return nil, err
	}
	return entry, q.RecordSubscriptionDecision(ctx, decision.Accepted, entry.Cursor, id)
}

// sameSource reports whether two stored notification sources are the same message.
func sameSource(stored, requested []byte) (bool, error) {
	left, right := new(notificationspb.Source), new(notificationspb.Source)
	if err := proto.Unmarshal(stored, left); err != nil {
		return false, fmt.Errorf("decode stored subscription source: %w", err)
	}
	if err := proto.Unmarshal(requested, right); err != nil {
		return false, err
	}
	return proto.Equal(left, right), nil
}

// cancelWatches runs under the admission lock. Only the closing transition
// consumes live rows.
func cancelWatches(ctx context.Context, tx *sql.Tx, q *sqlcdb.Queries, session string, caller Caller) error {
	ended, err := q.CancelSessionSubscriptions(ctx, session)
	if err != nil || len(ended) == 0 {
		return err
	}
	ids := make([]string, 0, len(ended))
	sources := make([]json.RawMessage, 0, len(ended))
	for _, row := range ended {
		source := new(notificationspb.Source)
		if err := proto.Unmarshal(row.SourceSpec, source); err != nil {
			return err
		}
		data, err := protojson.Marshal(source)
		if err != nil {
			return err
		}
		ids = append(ids, row.SubscriptionID)
		sources = append(sources, data)
	}
	mailbox, err := lockMailbox(ctx, q, session, caller)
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
	_, err = appendMailboxEvent(ctx, tx, q, mailbox, MailboxEvent{Provider: "dispatcher", SourceEventKey: "subscriptions-cancelled:" + ids[0], SubscriptionIDs: ids, Payload: payload})
	return err
}
