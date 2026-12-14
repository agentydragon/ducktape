package state

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
)

var forkRefresh = refreshTable("github_fork_coverage", "app_id", "repository_id")

// ForkLookup fences one App's discovery of a PR head repository. The previous
// outcome selects the lookup path and detects transitions. It never grants access.
type ForkLookup struct {
	appID, repositoryID int64
	previous            sql.NullBool
	generation          int64
	held                lease.Lease
}

// AcquireForkLookup returns nil on a fresh installation 404. Only unknown
// and uncovered forks need a single probe across replicas. On a covered fork
// PRs keep checking access independently, with no writes unless coverage changes.
func (g *State) AcquireForkLookup(ctx context.Context, appID, repositoryID int64, ttl time.Duration) (*ForkLookup, error) {
	const read = `
		SELECT covered, generation,
			coalesce($3::double precision > 0 AND missing_checked_at > clock_timestamp() - make_interval(secs => $3), false)
		FROM github_fork_coverage WHERE app_id = $1 AND repository_id = $2`
	lookup := ForkLookup{appID: appID, repositoryID: repositoryID}
	var fresh bool
	args := []any{appID, repositoryID, ttl.Seconds()}
	scan := func(row *sql.Row) error {
		return row.Scan(&lookup.previous, &lookup.generation, &fresh)
	}
	err := scan(g.db.QueryRowContext(ctx, read, args...))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if fresh {
		return nil, nil
	}
	if lookup.previous.Bool {
		return &lookup, nil
	}

	err = g.runner.RunNamed(ctx, transaction.OperationRefreshAcquire, func(tx transaction.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO github_fork_coverage (app_id, repository_id)
			VALUES ($1, $2) ON CONFLICT DO NOTHING`, appID, repositoryID); err != nil {
			return err
		}
		if err := scan(tx.QueryRowContext(ctx, read+" FOR UPDATE", args...)); err != nil || fresh || lookup.previous.Bool {
			return err
		}
		held, err := forkRefresh.Acquire(ctx, tx, []any{appID, repositoryID}, refreshLease)
		var busy *lease.HeldError
		if errors.As(err, &busy) {
			return &RefreshDeferredError{Until: busy.Until.UTC()}
		}
		lookup.held = held
		return err
	})
	if err != nil || fresh {
		return nil, err
	}
	return &lookup, nil
}

// CompleteForkLookup reports an initial observation or change only after the
// result has committed. A concurrent installation event revokes the claim.
func (g *State) CompleteForkLookup(ctx context.Context, lookup ForkLookup, covered bool) (bool, error) {
	if lookup.previous.Bool && covered {
		return false, nil
	}
	// A previously covered fork only changes on a live 404. Reject a late
	// result if another probe or an installation event moved the generation.
	result, err := g.db.ExecContext(ctx, `
		UPDATE github_fork_coverage SET covered = $4, generation = generation + 1,
			missing_checked_at = CASE WHEN NOT $4 THEN clock_timestamp() END,
			claim = NULL, claim_until = NULL
		WHERE app_id = $1 AND repository_id = $2 AND generation = $3
		  AND (covered OR (claim = $5 AND claim_until > clock_timestamp()))`,
		lookup.appID, lookup.repositoryID, lookup.generation, covered, lookup.held.Holder)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, &RefreshDeferredError{Until: now()}
	}
	return !lookup.previous.Valid || lookup.previous.Bool != covered, nil
}

// ReleaseForkLookup leaves the last observation intact on errors and backoff.
func (g *State) ReleaseForkLookup(ctx context.Context, lookup ForkLookup) error {
	if lookup.previous.Bool {
		return nil
	}
	return forkRefresh.Release(ctx, g.db, lookup.held)
}
