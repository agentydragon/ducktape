package fanout

import (
	"context"
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
)

const retentionPageSize = 1000

// CleanupPayloads changes only the optional body. Matching reads the fact and redelivery reads the digest.
// Row locks serialize with receipt deletion and let other cleaners skip our batch without blocking ingress.
func (c *Coordinator) CleanupPayloads(ctx context.Context, cutoff time.Time) error {
	return c.runner.RunNamed(ctx, transaction.OperationCleanupPayloads, func(tx transaction.Tx) error {
		err := tx.Queries.CleanupPayloads(ctx, sqlcdb.CleanupPayloadsParams{
			ReceivedAt: cutoff,
			Limit:      int32(retentionPageSize),
		})
		return err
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
		if err := tx.Queries.DeleteDeliveries(ctx, sqlcdb.DeleteDeliveriesParams{
			ReceivedAt: cutoff,
			Limit:      int32(retentionPageSize),
		}); err != nil {
			return err
		}
		// Each event log has its own sequence and its own page.
		if err := tx.Queries.DeleteOldMergeability(ctx, sqlcdb.DeleteOldMergeabilityParams{Column1: cutoff, Limit: retentionPageSize}); err != nil {
			return err
		}
		if err := tx.Queries.DeleteOldCommit(ctx, sqlcdb.DeleteOldCommitParams{Column1: cutoff, Limit: retentionPageSize}); err != nil {
			return err
		}
		if err := tx.Queries.DeleteOldPRState(ctx, sqlcdb.DeleteOldPRStateParams{Column1: cutoff, Limit: retentionPageSize}); err != nil {
			return err
		}
		if err := tx.Queries.DeleteOldComment(ctx, sqlcdb.DeleteOldCommentParams{Column1: cutoff, Limit: retentionPageSize}); err != nil {
			return err
		}
		// One event can have many followers. Page orphaned checkpoints separately
		// after deleting events. Any eligible page is safe, so avoid sorting the backlog.
		if err := tx.Queries.ClearObservations(ctx, sqlcdb.ClearObservationsParams{
			CreatedAt: cutoff,
			Limit:     int32(retentionPageSize),
		}); err != nil {
			return err
		}
		// Old heads cease to be current snapshots once no live PR subscription follows them.
		// Keep the active head's deduplication facts even when its checks have not changed recently.
		err := tx.Queries.ClearCommits(ctx, sqlcdb.ClearCommitsParams{
			ObservedAt: sql.NullTime{Time: cutoff, Valid: true},
			Limit:      int32(retentionPageSize),
		})
		return err
	})
}
