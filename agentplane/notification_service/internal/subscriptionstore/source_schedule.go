package subscriptionstore

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// ScheduleSourceTx changes a subscription deadline, for reason, while its subscription is locked.
func (s *Store) ScheduleSourceTx(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, next *time.Time, reason DueReason) error {
	_, err := tx.ExecContext(ctx, `UPDATE subscription SET next_attempt = $2, due_reason = $3, due_reason_at = $2 WHERE id = $1`,
		subscriptionID, next, reason)
	return err
}

// GitHubSucceededTx projects the worker's effective CI filters in the existing checkpoint write.
func (s *Store) GitHubSucceededTx(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, next *time.Time, reason DueReason, at time.Time, drained bool, ciEvents []string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE subscription SET next_attempt = $2, due_reason = $6, due_reason_at = $2, last_success_at = $3, error_kind = NULL, error = NULL,
			error_since = NULL, error_observed_at = NULL, github_ci_events = $5,
			github_shadow_candidate = CASE WHEN NOT $4 THEN github_shadow_candidate END
		WHERE id = $1`, subscriptionID, next, at, drained, ciEvents, reason)
	return err
}
