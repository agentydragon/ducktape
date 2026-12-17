package subscriptionstore

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// SessionSubscriptions reads the subscriptions of a Session, with the time they were read at. The service
// database scopes the operator; a workload is additionally scoped by its exact execution Identity. A missing or
// unauthorized Session has none.
func (s *Store) SessionSubscriptions(ctx context.Context, sessionID string, owner *Owner) ([]Subscription, time.Time, error) {
	observed := now()
	var result []Subscription
	err := s.runner.RunNamed(ctx, transaction.OperationSourceStatus, func(tx transaction.Tx) error {
		query := `SELECT ` + subscriptionColumns + ` FROM subscription s WHERE s.session_id = $1`
		args := []any{sessionID}
		if owner != nil {
			predicate, ownerArgs := ownerPredicate(*owner, "s.", 2)
			query += ` AND ` + predicate
			args = append(args, ownerArgs...)
		}
		rows, err := tx.QueryContext(ctx, query+` ORDER BY s.id`, args...)
		if err != nil {
			return err
		}
		result, err = readSubscriptions(ctx, tx, rows, observed)
		return err
	})
	return result, observed, err
}

// ProviderSubscriptions reads the Dispatcher watches among ids, with the time they were read at. Legacy
// subscriptions are never returned, even by ID; an ID the provider has not followed yet is absent.
func (s *Store) ProviderSubscriptions(ctx context.Context, ids []uuid.UUID) ([]Subscription, time.Time, error) {
	observed := now()
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		keys = append(keys, id.String())
	}
	var result []Subscription
	err := s.runner.RunNamed(ctx, transaction.OperationSourceStatus, func(tx transaction.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+subscriptionColumns+` FROM subscription s
			WHERE s.id = ANY($1::uuid[]) AND s.session_id = ('dispatcher:' || s.id::text) ORDER BY s.id`, pq.Array(keys))
		if err != nil {
			return err
		}
		result, err = readSubscriptions(ctx, tx, rows, observed)
		return err
	})
	return result, observed, err
}
