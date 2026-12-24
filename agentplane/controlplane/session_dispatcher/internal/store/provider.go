package store

import (
	"context"
	"database/sql"
	"errors"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const ProviderNotifyChannel = "agentplane_dispatcher_provider"

func (s *Store) ListProviderSubscriptions(ctx context.Context, provider string, after uuid.NullUUID, limit int, caller ServiceCaller) ([]*dispatcherpb.ProviderSubscription, error) {
	var afterID *uuid.UUID
	if after.Valid {
		afterID = &after.UUID
	}
	rows, err := s.q.ListProviderSubscriptions(ctx, sqlcdb.ListProviderSubscriptionsParams{
		Provider: provider, ProviderSpiffeID: caller.SPIFFEID, After: afterID, RowLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	var result []*dispatcherpb.ProviderSubscription
	for _, row := range rows {
		sub := &dispatcherpb.ProviderSubscription{
			SubscriptionId: row.SubscriptionID, SourceSpec: row.SourceSpec, Accepted: row.Accepted,
			CreatedAt: timestamppb.New(row.CreatedAt), ExpiresAt: timestamppb.New(row.ExpiresAt),
		}
		if row.ExecutionIdentityName.Valid && row.ExecutionIdentityUID != nil {
			sub.Identity = &identitypb.Identity{Name: row.ExecutionIdentityName.String, Uid: row.ExecutionIdentityUID.String()}
		}
		result = append(result, sub)
	}
	return result, nil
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
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		sessions, err := q.ProviderSubscriptionSessions(ctx, event.Provider, caller.SPIFFEID, event.SubscriptionIDs)
		if err != nil {
			return err
		}
		mailboxes := make(map[string]*Mailbox, len(sessions))
		for _, sessionID := range sessions {
			mailbox, err := lockMailbox(ctx, q, sessionID, caller)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			mailboxes[sessionID] = mailbox
		}
		matches, err := providerMatches(ctx, q, event, caller, sessions, mailboxes, byID)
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
			entry, err := appendMailboxEvent(ctx, tx, q, mailboxes[sessionID], delivery)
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
func providerMatches(ctx context.Context, q *sqlcdb.Queries, event MailboxEvent, caller ServiceCaller, sessions []string,
	mailboxes map[string]*Mailbox, byID map[string]*dispatcherpb.ProviderDelivery,
) (map[string][]string, error) {
	rows, err := q.LockProviderMatches(ctx, sqlcdb.LockProviderMatchesParams{
		Kind: mailboxEventKind, SourceEventKey: event.SourceEventKey, Provider: event.Provider,
		ProviderSpiffeID: caller.SPIFFEID, SubscriptionIds: event.SubscriptionIDs, SessionIds: sessions,
	})
	if err != nil {
		return nil, err
	}
	matches := make(map[string][]string)
	for _, row := range rows {
		id, sessionID := row.SubscriptionID, row.SessionID
		accepted, decision, cursor := row.Accepted, row.DecisionCursor, row.Cursor
		mailbox := mailboxes[sessionID]
		if mailbox == nil {
			continue
		}
		result := byID[id]
		switch {
		case row.Delivered && accepted.Bool && cursor.Int64 > decision.Int64:
			matches[sessionID] = append(matches[sessionID], id)
		case row.Cancelled || mailbox.Closed:
			result.Outcome = dispatcherpb.ProviderDelivery_OUTCOME_CANCELLED
		case row.Expired:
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
	return matches, nil
}

// ReportProviderStatus writes only while the reporter still owns this watch.
// Health changes must not invalidate the owner's optimistic renewal version.
func (s *Store) ReportProviderStatus(ctx context.Context, id uuid.UUID, caller ServiceCaller, data []byte) error {
	return s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		session, err := q.LockActiveProviderSubscription(ctx, id.String(), caller.SPIFFEID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		n, err := q.UpsertProviderStatus(ctx, id.String(), caller.SPIFFEID, data)
		if err != nil || n == 0 {
			return err
		}
		return postgres.Notify(ctx, tx, MailboxNotifyChannel, session)
	})
}

func (s *Store) ProviderStatuses(ctx context.Context, session string, caller Caller) ([][]byte, error) {
	scope := ScopeOf(caller)
	return s.q.ProviderStatusesForCaller(ctx, sqlcdb.ProviderStatusesForCallerParams{
		SessionID: session, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
}
