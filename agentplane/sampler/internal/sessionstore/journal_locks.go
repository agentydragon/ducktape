package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/lib/pq"
)

const (
	DefaultJournalLockWait = 5 * time.Second
	DefaultJournalLockHold = 250 * time.Millisecond
)

var (
	ErrJournalBusy         = errors.New("journal Session is busy")
	ErrJournalBatchChanged = errors.New("journal input changed during preparation")
)

// JournalLockBudget bounds acquisition and hold time separately for each apply transaction.
type JournalLockBudget struct {
	Wait time.Duration
	Hold time.Duration
}

type repackStorage struct {
	first, last uint64
	block       bool
	payload     []byte
}

func (row repackStorage) equal(other repackStorage) bool {
	return row.first == other.first && row.last == other.last && row.block == other.block && bytes.Equal(row.payload, other.payload)
}

// ListJournalSessions lists all retained Sessions in keyset order, including inactive Sessions.
func (s *Store) ListJournalSessions(ctx context.Context, after string, limit int) ([]string, error) {
	if limit <= 0 || limit > 4096 {
		return nil, protocol.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	return sqlcdb.New(s.db).ListJournalSessions(ctx, after, int32(limit))
}

func journalPayloadBytes(rows []repackStorage) int64 {
	var total int64
	for _, row := range rows {
		total += int64(len(row.payload))
	}
	return total
}

func replaceJournalStorage(ctx context.Context, tx *sql.Tx, sessionID string, sources []repackStorage, outputs []repackStorage) error {
	// Source verification still covers the entire batch. Change only the physical keys
	// whose complete row differs; an unchanged row can occur in the middle of a batch.
	byFirst := make(map[uint64]repackStorage, len(sources))
	for _, row := range sources {
		byFirst[row.first] = row
	}
	changed := make([]repackStorage, 0, len(outputs))
	for _, row := range outputs {
		if old, ok := byFirst[row.first]; ok && row.equal(old) {
			delete(byFirst, row.first)
		} else {
			changed = append(changed, row)
		}
	}
	var raw, blocks []int64
	for _, row := range byFirst {
		if row.block {
			blocks = append(blocks, int64(row.first))
		} else {
			raw = append(raw, int64(row.first))
		}
	}
	q := sqlcdb.New(tx)
	for _, deletion := range []struct {
		remove func(context.Context, string, []int64) (int64, error)
		keys   []int64
	}{
		{q.DeleteRepackEvents, raw},
		{q.DeleteRepackBlocks, blocks},
	} {
		if len(deletion.keys) == 0 {
			continue
		}
		count, err := deletion.remove(ctx, sessionID, deletion.keys)
		if err != nil {
			return err
		}
		if count != int64(len(deletion.keys)) {
			return fmt.Errorf("deleted %d source rows, expected %d", count, len(deletion.keys))
		}
	}
	outputs = changed
	if err := insertRepackOutputs(ctx, tx, sessionID, outputs, true); err != nil {
		return err
	}
	return insertRepackOutputs(ctx, tx, sessionID, outputs, false)
}

func insertRepackOutputs(ctx context.Context, tx *sql.Tx, sessionID string, outputs []repackStorage, blocks bool) error {
	var selected []repackStorage
	for _, output := range outputs {
		if output.block == blocks {
			selected = append(selected, output)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	firsts := make([]int32, 0, len(selected))
	lasts := make([]int32, 0, len(selected))
	payloads := make([][]byte, 0, len(selected))
	for _, output := range selected {
		if !blocks && output.first != output.last {
			return fmt.Errorf("standalone output spans cursors %d–%d", output.first, output.last)
		}
		firsts, lasts, payloads = append(firsts, int32(output.first)), append(lasts, int32(output.last)), append(payloads, output.payload)
	}
	q := sqlcdb.New(tx)
	var count int64
	var err error
	if blocks {
		count, err = q.InsertRepackBlocks(ctx, sqlcdb.InsertRepackBlocksParams{SessionID: sessionID, Firsts: firsts, Lasts: lasts, Payloads: payloads})
	} else {
		count, err = q.InsertRepackEvents(ctx, sessionID, firsts, payloads)
	}
	if err != nil {
		return err
	}
	if count != int64(len(selected)) {
		return fmt.Errorf("inserted %d repacked outputs, expected %d", count, len(selected))
	}
	return nil
}

func (s *Store) withJournalSessionLock(ctx context.Context, sessionID string, budget JournalLockBudget, apply func(context.Context, *sql.Tx, uint64) error) (time.Duration, error) {
	return s.withJournalLocks(ctx, sessionID, budget, false, apply)
}

// Reclamation checks conversation work as well as journal storage. Acquire
// the conversation first, and charge the second lock wait to the hold budget.
func (s *Store) withJournalLocks(ctx context.Context, sessionID string, budget JournalLockBudget, conversation bool, apply func(context.Context, *sql.Tx, uint64) error) (time.Duration, error) {
	transactionCtx, cancel := context.WithTimeout(ctx, budget.Wait+budget.Hold)
	defer cancel()
	var holdTimer *time.Timer
	var lockStarted time.Time
	var holdExceeded atomic.Bool
	err := postgres.Transaction(transactionCtx, s.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		q := sqlcdb.New(tx)
		if err := q.SetLockTimeout(transactionCtx, fmt.Sprintf("%dms", budget.Wait.Milliseconds())); err != nil {
			return err
		}
		startHold := func() {
			lockStarted = time.Now()
			holdTimer = time.AfterFunc(budget.Hold, func() {
				holdExceeded.Store(true)
				cancel()
			})
		}
		if conversation {
			pending, err := q.LockSessionConversationPending(transactionCtx, sessionID)
			if err != nil {
				return err
			}
			startHold()
			if pending {
				return ErrJournalBatchChanged
			}
		}
		cursor, err := q.LockSessionCursor(transactionCtx, sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		if !conversation {
			startHold()
		}
		return apply(transactionCtx, tx, uint64(cursor))
	})
	if holdTimer != nil {
		holdTimer.Stop()
	}
	var hold time.Duration
	if !lockStarted.IsZero() {
		hold = time.Since(lockStarted)
	}
	var pgErr *pq.Error
	isPGError := errors.As(err, &pgErr)
	// database/sql and lib/pq can report the same local budget as a
	// cancelled statement, a closed transaction, or a discarded connection.
	// Only the batch's own timer makes such errors retryable. Preserve an
	// operator cancellation or a database error unrelated to that timer.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, sql.ErrTxDone) || errors.Is(err, driver.ErrBadConn) ||
		(isPGError && pgErr.Code == "57014") {
		switch {
		case ctx.Err() != nil:
			return hold, ctx.Err()
		case holdExceeded.Load():
			return hold, fmt.Errorf("%w: lock hold exceeded %s: %w", ErrJournalBusy, budget.Hold, err)
		case transactionCtx.Err() == context.DeadlineExceeded:
			return hold, fmt.Errorf("%w: transaction deadline: %w", ErrJournalBusy, err)
		}
	}
	if isPGError && pgErr.Code == "55P03" {
		err = fmt.Errorf("%w: session row lock timeout: %w", ErrJournalBusy, err)
	}
	if err == nil && hold > budget.Hold {
		err = fmt.Errorf("%w: lock held for %s, limit %s", ErrJournalBusy, hold, budget.Hold)
	}
	return hold, err
}
