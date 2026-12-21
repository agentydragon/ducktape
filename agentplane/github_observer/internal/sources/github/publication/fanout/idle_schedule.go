package fanout

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// ScheduleIdleBranches repairs old idle subscriptions, including those an older replica left unscheduled
// during a rolling upgrade. It does not shorten an explicit retry or schedule an expired subscription.
func (c *Coordinator) ScheduleIdleBranches(ctx context.Context, cutoff time.Time) error {
	return c.scheduleIdle(ctx, func(q *sqlcdb.Queries) (int64, error) { return q.ScheduleBranches(ctx, cutoff) })
}

// ScheduleIdlePullRequests seeds a bounded page of active subscriptions left idle by older
// replicas. Persisting the spread before notifying lets every replica use the worker's existing
// deadline and prevents a restart from making the whole page due at once.
func (c *Coordinator) ScheduleIdlePullRequests(ctx context.Context, appID int64, interval time.Duration) error {
	return c.scheduleIdle(ctx, func(q *sqlcdb.Queries) (int64, error) {
		return q.SchedulePullRequests(ctx, sqlcdb.SchedulePullRequestsParams{Column1: appID, Column2: interval.Seconds()})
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
