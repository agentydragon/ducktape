package fanout

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// ScheduleIdleBranches schedules active branches that have no next attempt and no recent success.
// It leaves explicit retries and expired subscriptions alone.
func (c *Coordinator) ScheduleIdleBranches(ctx context.Context, cutoff time.Time) error {
	return c.scheduleIdle(ctx, func(q *sqlcdb.Queries) (int64, error) { return q.ScheduleBranches(ctx, cutoff) })
}

// ScheduleIdlePullRequests seeds deadlines for a bounded page of active pull request subscriptions
// without a pending attempt. Persisting the spread before notifying gives all replicas the same
// deadlines after a restart.
func (c *Coordinator) ScheduleIdlePullRequests(ctx context.Context, appID int64, interval time.Duration) error {
	return c.scheduleIdle(ctx, func(q *sqlcdb.Queries) (int64, error) {
		return q.SchedulePullRequests(ctx, appID, interval.Seconds())
	})
}

// Keep each page and its worker wakeup in one transaction. Empty maintenance
// passes must leave sleeping workers alone.
func (c *Coordinator) scheduleIdle(ctx context.Context, update func(*sqlcdb.Queries) (int64, error)) error {
	return c.runner.RunNamed(ctx, transaction.OperationSourceSchedule, func(tx transaction.Tx) error {
		count, err := update(tx.Queries)
		if err != nil || count == 0 {
			return err
		}
		return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
	})
}
