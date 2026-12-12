package sessionstore

import (
	"context"
	"database/sql"
	"sort"
)

type transactionJournalBatchKey struct{}

// transactionJournalBatch collects event appends made by one SQL transaction.
// The database transaction still defines atomicity; this only coalesces the
// journal's physical inserts, cursor update, and wakeup.
type transactionJournalBatch struct {
	store    *Store
	sessions map[string]*Session
	notified bool
}

func journalBatchFromContext(ctx context.Context) *transactionJournalBatch {
	batch, _ := ctx.Value(transactionJournalBatchKey{}).(*transactionJournalBatch)
	return batch
}

func (batch *transactionJournalBatch) flush(ctx context.Context, tx *sql.Tx) error {
	ids := make([]string, 0, len(batch.sessions))
	for id := range batch.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if session := batch.sessions[id]; session != nil {
			if err := batch.store.flushJournal(ctx, tx, session); err != nil {
				return err
			}
		}
	}
	return nil
}

func (batch *transactionJournalBatch) notify(ctx context.Context, tx *sql.Tx) error {
	if batch.notified {
		return nil
	}
	if err := notify(ctx, tx); err != nil {
		return err
	}
	batch.notified = true
	return nil
}

// flushBeforeRead makes appended rows and their cursor visible to subsequent
// reads in this transaction. Its wakeup remains transactional and is emitted once.
func (batch *transactionJournalBatch) flushBeforeRead(ctx context.Context, tx *sql.Tx, sessionID string) error {
	session := batch.sessions[sessionID]
	if session == nil || len(session.pendingJournal) == 0 {
		return nil
	}
	// Finish transactionally so both journal readers and cursor reloads see the
	// same state. Later appends reuse this transaction's wakeup.
	return batch.store.flushJournal(ctx, tx, session)
}

func (batch *transactionJournalBatch) flushBeforeConversationRead(ctx context.Context, tx *sql.Tx, conversationID string) error {
	for sessionID, session := range batch.sessions {
		if session.ConversationID == conversationID {
			return batch.flushBeforeRead(ctx, tx, sessionID)
		}
	}
	return nil
}

func (batch *transactionJournalBatch) prepareAppend(ctx context.Context, tx *sql.Tx, session *Session) error {
	previous := batch.sessions[session.ID]
	if previous == nil || previous == session {
		return nil
	}
	if err := batch.store.flushJournal(ctx, tx, previous); err != nil {
		return err
	}
	if session.Cursor < previous.Cursor {
		session.Cursor = previous.Cursor
	}
	return nil
}

func flushPendingJournalBeforeSessionRead(ctx context.Context, tx *sql.Tx, sessionID string) error {
	batch := journalBatchFromContext(ctx)
	if batch == nil {
		return nil
	}
	return batch.flushBeforeRead(ctx, tx, sessionID)
}

func flushPendingJournalBeforeConversationRead(ctx context.Context, tx *sql.Tx, conversationID string) error {
	batch := journalBatchFromContext(ctx)
	if batch == nil {
		return nil
	}
	return batch.flushBeforeConversationRead(ctx, tx, conversationID)
}
