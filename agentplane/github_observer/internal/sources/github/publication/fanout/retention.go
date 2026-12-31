package fanout

import (
	"context"
	"database/sql"
	"time"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
)

const retentionPageSize = 1000

// CleanupPayloads changes only the optional body. Matching reads the fact and redelivery reads the digest.
// Row locks serialize with receipt deletion and let other cleaners skip our batch without blocking ingress.
func (c *Coordinator) CleanupPayloads(ctx context.Context, cutoff time.Time) error {
	return c.runner.RunNamed(ctx, transaction.OperationCleanupPayloads, func(tx transaction.Tx) error {
		return tx.Queries.CleanupPayloads(ctx, cutoff, int32(retentionPageSize))
	})
}

// ForgetDeliveries ages out identities even if fact cleanup has since been disabled.
func (c *Coordinator) ForgetDeliveries(ctx context.Context) error {
	return c.runner.RunNamed(ctx, transaction.OperationCleanup, func(tx transaction.Tx) error {
		if err := githubstate.LockReceipts(ctx, tx); err != nil {
			return err
		}
		return tx.Queries.ForgetDeliveries(ctx, c.redeliveryWindow.Seconds(), retentionPageSize)
	})
}

// Cleanup deletes bounded batches of raw receipts, generated events and obsolete commit facts
// older than cutoff.
// Expired transition rows are removed even if no mailbox consumed them. Mailbox entries and current pull-request
// snapshots have independent lifetimes. The GitHub lock serializes this with ingestion and recording.
func (c *Coordinator) Cleanup(ctx context.Context, cutoff time.Time) error {
	return c.runner.RunNamed(ctx, transaction.OperationCleanup, func(tx transaction.Tx) error {
		if err := githubstate.Lock(ctx, tx); err != nil {
			return err
		}
		// Each event log has its own sequence and its own page.
		if err := tx.Queries.DeleteOldMergeability(ctx, cutoff, retentionPageSize); err != nil {
			return err
		}
		if err := tx.Queries.DeleteOldCommit(ctx, cutoff, retentionPageSize); err != nil {
			return err
		}
		if err := tx.Queries.DeleteOldPRState(ctx, cutoff, retentionPageSize); err != nil {
			return err
		}
		if err := tx.Queries.DeleteOldComment(ctx, cutoff, retentionPageSize); err != nil {
			return err
		}
		// One event can have many followers. Page orphaned checkpoints separately
		// after deleting events. Any eligible page is safe, so avoid sorting the backlog.
		if err := tx.Queries.ClearObservations(ctx, cutoff, int32(retentionPageSize)); err != nil {
			return err
		}
		// Old heads cease to be current snapshots once no live PR subscription follows them.
		// Keep the active head's deduplication facts even when its checks have not changed recently.
		if err := tx.Queries.ClearCommits(ctx, sql.NullTime{Time: cutoff, Valid: true}, int32(retentionPageSize)); err != nil {
			return err
		}
		// Take the receipt lock last to keep ingress waiting only for the move.
		if err := githubstate.LockReceipts(ctx, tx); err != nil {
			return err
		}
		return tx.Queries.DeleteDeliveries(ctx, c.redeliveryWindow.Seconds(), cutoff, retentionPageSize)
	})
}
