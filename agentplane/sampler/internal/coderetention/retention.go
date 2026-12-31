// Package coderetention removes uncollected results without forgetting cell handles.
package coderetention

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
)

// Limits bounds retention per Session and the number of cells changed per transaction.
type Limits struct {
	Age        time.Duration
	Bytes      int64
	BatchCells int32
}

// SweepPage retires results for up to batchSessions even if no driver owns
// those Sessions. Use the returned cursor on the next tick, including after a
// per-Session error. An empty cursor begins a new pass.
func SweepPage(ctx context.Context, db *sql.DB, after string, batchSessions int32, limits Limits) (next string, expired int, err error) {
	if batchSessions <= 0 {
		return after, 0, errors.New("Code Mode result retention requires a positive Session batch")
	}
	if err := limits.validate(); err != nil {
		return after, 0, err
	}
	sessions, err := sqlcdb.New(db).CodeModeRetentionSessions(ctx, after, batchSessions)
	if err != nil {
		return after, 0, err
	}
	for _, session := range sessions {
		var count int
		err := postgres.Transaction(ctx, db, sql.TxOptions{}, func(tx *sql.Tx) error {
			var err error
			count, err = retireInTx(ctx, tx, session, limits)
			return err
		})
		if err != nil {
			return session, expired, fmt.Errorf("retire Code Mode results for Session %q: %w", session, err)
		}
		expired += count
	}
	if len(sessions) < int(batchSessions) {
		return "", expired, nil
	}
	return sessions[len(sessions)-1], expired, nil
}

func (l Limits) validate() error {
	if l.Age <= 0 || l.Bytes <= 0 || l.BatchCells <= 0 {
		return errors.New("Code Mode result retention requires positive age, bytes and batch limits")
	}
	return nil
}

// retireInTx locks the conversation before retiring unread results. A pending
// tool reply can carry a cursor into the reply transaction, so defer expiry
// while any cell intent is pending. The caller must roll back on error.
// The original cell identity remains readable after expiry. Skip a busy
// conversation and revisit it during a later sweep.
func retireInTx(ctx context.Context, tx *sql.Tx, session string, limits Limits) (int, error) {
	if err := limits.validate(); err != nil {
		return 0, err
	}
	q := sqlcdb.New(tx)
	canExpire, err := q.LockCodeModeRetentionSession(ctx, session)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil || !canExpire {
		return 0, err
	}
	retired, err := q.RetireCodeModeResults(ctx, sqlcdb.RetireCodeModeResultsParams{
		SessionID: session, RetentionSeconds: limits.Age.Seconds(), SessionBytes: limits.Bytes, BatchCells: limits.BatchCells,
	})
	if err != nil {
		return 0, err
	}
	ids := make([]string, 0, len(retired))
	expired := 0
	for _, cell := range retired {
		ids = append(ids, cell.CellID)
		if cell.Expired {
			expired++
		}
	}
	if len(ids) != 0 {
		if err := q.DeleteRetiredCodeModeEvents(ctx, session, ids); err != nil {
			return 0, err
		}
	}
	return expired, nil
}

// Run performs bounded sweeps until the Sampler stops. An error in cleanup
// does not interrupt serving, and a later pass retries the affected Session.
func Run(ctx context.Context, db *sql.DB, interval, timeout time.Duration, batchSessions int32, limits Limits) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	var after string
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			page, cancel := context.WithTimeout(ctx, timeout)
			next, _, err := SweepPage(page, db, after, batchSessions, limits)
			cancel()
			after = next
			if err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "Code Mode result retention sweep failed", "error", err)
			}
		}
	}
}
