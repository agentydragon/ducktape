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
	// A failure's backoff stands; otherwise the source is due at once.
	_, err := tx.ExecContext(ctx, `
		UPDATE subscription SET generation = generation + 1,
			next_attempt = COALESCE(CASE WHEN error IS NOT NULL THEN next_attempt END, $2::timestamptz)
		WHERE github_app_id = $1 AND NOT cancelled AND expires_at > now()`, appID, now())
	return err
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
