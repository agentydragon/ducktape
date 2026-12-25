package store

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
)

const (
	DispatchTombstoneRetention = 24 * time.Hour
	tombstonePruneInterval     = time.Minute
	tombstonePruneBatch        = 1000
)

// PruneDispatchTombstones expires one bounded batch and advances the durable coverage floor
// in the same transaction. Concurrent replica pruners claim disjoint rows.
func (s *Store) PruneDispatchTombstones(ctx context.Context) (int64, error) {
	var count int64
	err := s.transaction(ctx, func(tx *sql.Tx, q *sqlcdb.Queries) error {
		pruned, err := q.PruneDispatchTombstones(ctx, DispatchTombstoneRetention.Seconds(), tombstonePruneBatch)
		if err != nil {
			return err
		}
		count = pruned.Removed
		for _, id := range pruned.SessionIds {
			if err := notify(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	return count, err
}

// RunTombstonePruner retains the coverage floor across replica restarts. A storage outage
// delays expiry; it cannot erase the evidence needed to reject an expired resume cursor.
func (s *Store) RunTombstonePruner(ctx context.Context) error {
	ticker := time.NewTicker(tombstonePruneInterval)
	defer ticker.Stop()
	for {
		for {
			count, err := s.PruneDispatchTombstones(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				slog.WarnContext(ctx, "Dispatcher tombstone pruning unavailable; retrying", "error", err)
				break
			}
			if count < tombstonePruneBatch {
				break
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
