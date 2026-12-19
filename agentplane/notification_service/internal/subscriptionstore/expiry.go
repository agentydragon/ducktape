package subscriptionstore

import (
	"context"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

// expiryPageSize bounds each deletion transaction, so a backlog never holds many row locks at once.
const expiryPageSize = 500

// DeleteExpired deletes one page of subscriptions whose lease ended before cutoff, and returns how many it deleted.
// Their checkpoints, deliveries and snapshots go with them (ON DELETE CASCADE).
//
// It takes no GitHub lock. Every writer of those child rows holds the subscription row locked: a claim's fenced
// transactions and Follow's insert. A claim is only taken while the lease is live, so a row past cutoff has none,
// and SKIP LOCKED leaves any row still held. RefreshFollow waits on the row lock, then finds the row gone, and its
// caller recreates the watch through Follow.
func (s *Store) DeleteExpired(ctx context.Context, cutoff time.Time) (int64, error) {
	var deleted int64
	err := s.runner.RunNamed(ctx, transaction.OperationSubscriptionExpiry, func(tx transaction.Tx) error {
		result, err := tx.ExecContext(ctx, `DELETE FROM subscription WHERE id IN (
			SELECT id FROM subscription
			WHERE expires_at < $1 AND (claim_until IS NULL OR claim_until <= now())
			ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)`, cutoff, expiryPageSize)
		if err != nil {
			return err
		}
		deleted, err = result.RowsAffected()
		return err
	})
	return deleted, err
}

// RunExpiry deletes subscriptions whose lease ended more than retention ago, draining a backlog page by page, then
// checks again after an interval. Every replica runs it; SKIP LOCKED keeps them off each other's pages.
func (s *Store) RunExpiry(ctx context.Context, retention time.Duration) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		delay := 10 * time.Minute
		for {
			deleted, err := s.DeleteExpired(ctx, time.Now().Add(-retention))
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				slog.WarnContext(ctx, "expired subscription cleanup unavailable; retrying", "error", err)
				delay = 30 * time.Second
				break
			}
			if deleted < expiryPageSize {
				break
			}
		}
		timer.Reset(delay)
	}
}
