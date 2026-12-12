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
	started := time.Now()
	defer func() { tx.Phase(ctx, transaction.PhaseWake, time.Since(started)) }()
	// The rows are locked in ID order, so concurrent deliveries cannot deadlock on one another. A failure's
	// backoff stands; otherwise the source is due at once. An already-due row keeps its earlier deadline so
	// repeated events cannot make the observed backlog appear younger.
	var selected, rescheduled int64
	err := tx.QueryRowContext(ctx, `
		WITH woken AS MATERIALIZED (
			SELECT id, next_attempt, error FROM subscription
			WHERE github_app_id = $1 AND NOT cancelled AND expires_at > now()
			ORDER BY id FOR UPDATE)
		, updated AS (
			UPDATE subscription s SET generation = s.generation + 1,
				next_attempt = CASE WHEN s.error IS NOT NULL THEN s.next_attempt
					WHEN s.next_attempt IS NULL OR s.next_attempt > $2 THEN $2 ELSE s.next_attempt END
			FROM woken WHERE s.id = woken.id
			RETURNING woken.next_attempt AS previous_next_attempt, woken.error AS previous_error
		)
		SELECT count(*), count(*) FILTER (WHERE previous_error IS NULL
			AND (previous_next_attempt IS NULL OR previous_next_attempt > $2)) FROM updated`, appID, now()).Scan(&selected, &rescheduled)
	if err != nil {
		return err
	}
	tx.AddWakeCounts(selected, rescheduled)
	return nil
}

func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
