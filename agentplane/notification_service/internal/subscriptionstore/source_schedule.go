package subscriptionstore

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// ScheduleSourceTx changes a subscription deadline while its subscription is locked.
func (s *Store) ScheduleSourceTx(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, next *time.Time) error {
	_, err := tx.ExecContext(ctx, `UPDATE subscription SET next_attempt = $2 WHERE id = $1`, subscriptionID, next)
	return err
}

// SourceSucceededTx records successful source reconciliation while its subscription is locked.
func (s *Store) SourceSucceededTx(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, next *time.Time, at time.Time, drained bool) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE subscription SET next_attempt = $2, last_success_at = $3, error_kind = NULL, error = NULL,
			error_since = NULL, error_observed_at = NULL,
			github_shadow_candidate = CASE WHEN NOT $4 THEN github_shadow_candidate END
		WHERE id = $1`, subscriptionID, next, at, drained)
	return err
}
