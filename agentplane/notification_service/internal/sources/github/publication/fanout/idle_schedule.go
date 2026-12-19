package fanout

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// ScheduleIdleBranches repairs old idle subscriptions, including those an older replica left unscheduled
// during a rolling upgrade. It does not shorten an explicit retry or schedule an expired subscription.
func (c *Coordinator) ScheduleIdleBranches(ctx context.Context, cutoff time.Time) error {
	return c.scheduleIdle(ctx, `WITH due AS (
		SELECT id FROM subscription WHERE github_subject_kind = 'branch'
		AND expires_at > now() AND next_attempt IS NULL AND error IS NULL
		AND (last_success_at IS NULL OR last_success_at <= $1)
		ORDER BY last_success_at NULLS FIRST, id LIMIT 100 FOR UPDATE SKIP LOCKED
	) UPDATE subscription SET next_attempt = now(), due_reason = 'repair', due_reason_at = now()
	FROM due WHERE subscription.id = due.id`, cutoff)
}

// ScheduleIdlePullRequests seeds a bounded page of active subscriptions left idle by older
// replicas. Persisting the spread before notifying lets every replica use the worker's existing
// deadline and prevents a restart from making the whole page due at once.
func (c *Coordinator) ScheduleIdlePullRequests(ctx context.Context, appID int64, interval time.Duration) error {
	return c.scheduleIdle(ctx, `WITH idle AS (
		SELECT id FROM subscription WHERE github_app_id = $1 AND github_subject_kind = 'pull_request'
			AND expires_at > now() AND next_attempt IS NULL AND error IS NULL
			AND (claim_until IS NULL OR claim_until <= now())
		ORDER BY last_success_at NULLS FIRST, id LIMIT 100 FOR UPDATE SKIP LOCKED
	), spread AS (SELECT id, now() + make_interval(secs => random() * $2) AS at FROM idle)
	UPDATE subscription SET next_attempt = spread.at, due_reason = 'repair', due_reason_at = spread.at
	FROM spread WHERE subscription.id = spread.id`, appID, interval.Seconds())
}

// Keep each page and its worker wakeup in one transaction. Empty maintenance
// passes must leave sleeping workers alone.
func (c *Coordinator) scheduleIdle(ctx context.Context, query string, args ...any) error {
	return c.runner.RunNamed(ctx, transaction.OperationSourceSchedule, func(tx transaction.Tx) error {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
	})
}
