package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore/internal/watchrow"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/google/uuid"
)

// ProviderSubscription reports a followed Dispatcher watch. An assignment not
// yet followed has no status to report.
func (s *Store) ProviderSubscription(ctx context.Context, id uuid.UUID) (*Subscription, error) {
	var result *Subscription
	err := s.runner.RunNamed(ctx, transaction.OperationSourceStatus, func(tx transaction.Tx) error {
		row, err := sqlcdb.New(tx).ReadWatch(ctx, id)
		if err != nil {
			return err
		}
		sub, _, err := watchrow.Decode(row, watchrow.Now())
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := sub.LoadSourceStatus(ctx, tx); err != nil {
			return err
		}
		result = &sub
		return nil
	})
	return result, err
}
