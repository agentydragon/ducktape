package subscriptionstore

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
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
