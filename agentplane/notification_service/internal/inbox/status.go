package inbox

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

// SessionSubscriptions reads the subscriptions of the one inbox for a Session, with the time they were read at.
// The service database scopes the operator; a workload is additionally scoped by its exact execution Identity.
// A missing or unauthorized inbox has none.
func (s *Store) SessionSubscriptions(ctx context.Context, sessionID string, owner *Owner) ([]Subscription, time.Time, error) {
	observed := now()
	var result []Subscription
	err := s.transaction(ctx, func(tx transaction.Tx) error {
		query := `SELECT session_id FROM inbox WHERE session_id = $1`
		args := []any{sessionID}
		if owner != nil {
			predicate, ownerArgs := ownerPredicate(*owner, "", 2)
			query += ` AND ` + predicate
			args = append(args, ownerArgs...)
		}
		var found string
		if err := tx.QueryRowContext(ctx, query, args...).Scan(&found); errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx,
			`SELECT `+subscriptionColumns+` FROM subscription s WHERE s.session_id = $1 ORDER BY s.id`, found)
		if err != nil {
			return err
		}
		result, err = readSubscriptions(ctx, tx, rows, observed)
		return err
	})
	return result, observed, err
}
