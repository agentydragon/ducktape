package fanout

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// ScheduleIdleBranches repairs old idle subscriptions, including those an older replica left unscheduled
// during a rolling upgrade. It does not shorten an explicit retry or schedule a cancelled subscription.
func (c *Coordinator) ScheduleIdleBranches(ctx context.Context, cutoff time.Time) error {
	return c.runner.RunNamed(ctx, transaction.OperationSourceSchedule, func(tx transaction.Tx) error {
		result, err := tx.ExecContext(ctx, `WITH due AS (
			SELECT id FROM subscription WHERE github_subject_kind = 'branch' AND NOT cancelled
			AND expires_at > now() AND next_attempt IS NULL AND error IS NULL
			AND (last_success_at IS NULL OR last_success_at <= $1)
			ORDER BY last_success_at NULLS FIRST, id LIMIT 100 FOR UPDATE SKIP LOCKED
		) UPDATE subscription SET next_attempt = now() FROM due WHERE subscription.id = due.id`, cutoff)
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
