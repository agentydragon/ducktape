package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// ProviderSubscription only reports Dispatcher watches. A legacy row or an
// assignment not yet followed by this replica has no status to report.
func (s *Store) ProviderSubscription(ctx context.Context, id uuid.UUID) (*Subscription, error) {
	var result *Subscription
	err := s.runner.RunNamed(ctx, transaction.OperationSourceStatus, func(tx transaction.Tx) error {
		sub, _, err := scanSubscription(tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM subscription s WHERE s.id=$1 AND s.session_id=$2`, id, ProviderKey(id)), now())
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := sub.loadSourceStatus(ctx, tx); err != nil {
			return err
		}
		result = &sub
		return nil
	})
	return result, err
}
