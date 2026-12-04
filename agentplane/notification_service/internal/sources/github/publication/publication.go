// Package publication publishes committed GitHub source changes to source workers.
package publication

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

type Adapter struct{}

func (Adapter) Publish(ctx context.Context, tx transaction.Tx, appID int64) error {
	if err := wakeApp(ctx, tx, appID); err != nil {
		return err
	}
	return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
}

func wakeApp(ctx context.Context, tx transaction.Tx, appID int64) error {
	// The rows are locked in ID order, so concurrent deliveries cannot deadlock on one another. A failure's
	// backoff stands; otherwise the source is due at once.
	_, err := tx.ExecContext(ctx, `
		WITH woken AS (
			SELECT id FROM subscription
			WHERE github_app_id = $1 AND NOT cancelled AND expires_at > now()
			ORDER BY id FOR UPDATE)
		UPDATE subscription s SET generation = s.generation + 1,
			next_attempt = COALESCE(CASE WHEN s.error IS NOT NULL THEN s.next_attempt END, $2::timestamptz)
		FROM woken WHERE s.id = woken.id`, appID, now())
	return err
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
