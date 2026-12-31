// Package coderetention removes uncollected results without forgetting cell handles.
package coderetention

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
)

// Limits bounds retention per Session and the number of cells changed per transaction.
type Limits struct {
	Age        time.Duration
	Bytes      int64
	BatchCells int32
}

// ExpireInTx locks the conversation before retiring unread results. A pending
// tool reply can carry a cursor into the reply transaction, so defer expiry
// while any cell intent is pending. The caller must roll back on error.
// The original cell identity remains readable after expiry.
func ExpireInTx(ctx context.Context, tx *sql.Tx, session string, limits Limits) (int, error) {
	if limits.Age <= 0 || limits.Bytes <= 0 || limits.BatchCells <= 0 {
		return 0, errors.New("Code Mode result retention requires positive age, bytes and batch limits")
	}
	q := sqlcdb.New(tx)
	canExpire, err := q.LockCodeModeRetentionSession(ctx, session)
	if err != nil || !canExpire {
		return 0, err
	}
	expired, err := q.ExpireCodeModeResults(ctx, sqlcdb.ExpireCodeModeResultsParams{
		SessionID: session, RetentionSeconds: limits.Age.Seconds(), SessionBytes: limits.Bytes, BatchCells: limits.BatchCells,
	})
	if err != nil {
		return 0, err
	}
	if len(expired) != 0 {
		if err := q.DeleteRetiredCodeModeEvents(ctx, session, expired); err != nil {
			return 0, err
		}
	}
	return len(expired), nil
}

// CollectInTx frees payloads for a fully observed result in the transaction
// that commits the observation to the conversation. The caller holds the
// Session lease and must roll back on error or an unexpected refusal.
func CollectInTx(ctx context.Context, tx *sql.Tx, session, cell string) (bool, error) {
	q := sqlcdb.New(tx)
	n, err := q.MarkCodeModeResultCollected(ctx, session, cell)
	if err != nil || n == 0 {
		return false, err
	}
	if err := q.DeleteRetiredCodeModeEvents(ctx, session, []string{cell}); err != nil {
		return false, err
	}
	return true, nil
}

// SweepCatalogsInTx deletes up to limit catalogs with no referencing cell.
// Run in a read-committed transaction: the delete rechecks references after
// acquiring the catalog locks, using a fresh statement snapshot.
func SweepCatalogsInTx(ctx context.Context, tx *sql.Tx, limit int32) (int64, error) {
	if limit <= 0 {
		return 0, errors.New("Code Mode catalog sweep requires a positive batch limit")
	}
	q := sqlcdb.New(tx)
	candidates, err := q.LockUnreferencedCodeModeCatalogs(ctx, limit)
	if err != nil || len(candidates) == 0 {
		return 0, err
	}
	return q.DeleteUnreferencedCodeModeCatalogs(ctx, candidates)
}
