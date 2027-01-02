package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/lib/pq"
)

// Count pg_notify calls before PostgreSQL coalesces identical wakeups at commit.
const traceJournalWakeups = `
	SET LOCAL search_path = public, pg_catalog;
	CREATE TEMP TABLE wake_log(channel text, payload text);
	CREATE FUNCTION public.pg_notify(text, text) RETURNS void LANGUAGE SQL AS $$
		INSERT INTO wake_log VALUES ($1, $2);
		SELECT pg_catalog.pg_notify($1, $2)
	$$`

func TestTransactionJournalBatchSupportsReadAfterWrite(t *testing.T) {
	store, session, _ := claimedSession(t)
	before := session.Cursor
	err := store.transaction(t.Context(), "sampler.test_journal_batch", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, traceJournalWakeups); err != nil {
			return err
		}
		_, firstSession, err := lockSessionHeader(ctx, tx, session.ID)
		if err != nil {
			return err
		}
		for range 2 {
			if _, err := store.appendEvent(ctx, tx, firstSession, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{
				HarnessStarted: &eventpb.HarnessStarted{},
			}}); err != nil {
				return err
			}
		}
		if len(firstSession.pendingJournal) != 2 {
			return errors.New("transaction did not buffer both journal events")
		}
		var inserted int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sampler_event WHERE session_id=$1 AND sequence>$2`, session.ID, before).Scan(&inserted); err != nil {
			return err
		}
		if inserted != 0 {
			return errors.New("journal batch became visible before a read required it")
		}

		// Reloading the Session must first flush its pending cursor and rows.
		fresh, err := sessionForConversation(ctx, tx, firstSession.ConversationID)
		if err != nil {
			return err
		}
		if fresh.Cursor != before+2 {
			return errors.New("fresh Session reload observed a stale journal cursor")
		}
		entries, err := readJournalRange(ctx, blockReadLimits{}, tx, session.ID, before+1, before+2)
		if err != nil {
			return err
		}
		if len(entries) != 2 || entries[0].GetCursor() != before+1 || entries[1].GetCursor() != before+2 {
			return errors.New("journal range read did not observe the buffered events")
		}

		// Appends through the freshly loaded pointer continue the same ordered batch.
		entry, err := store.appendEvent(ctx, tx, fresh, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{
			HarnessStarted: &eventpb.HarnessStarted{},
		}})
		if err != nil {
			return err
		}
		if entry.GetCursor() != before+3 {
			return errors.New("fresh Session append reused a cursor")
		}
		entries, err = readJournalRange(ctx, blockReadLimits{}, tx, session.ID, before+3, before+3)
		if err != nil {
			return err
		}
		if len(entries) != 1 || entries[0].GetCursor() != before+3 {
			return errors.New("journal range read did not flush the final buffered event")
		}
		var calls int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM wake_log WHERE channel=$1 AND payload=$2`, OutboxChannel, session.ID).Scan(&calls); err != nil {
			return err
		}
		if calls != 1 {
			return errors.New("expected exactly one outbox wakeup across both read barriers")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), session.ID, before, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("committed event count=%d, want 3", len(entries))
	}
	if entries[2].GetCursor() != before+3 {
		t.Fatalf("last cursor=%d, want %d", entries[2].GetCursor(), before+3)
	}
	cursor, err := store.CurrentCursor(t.Context(), session.ID)
	if err != nil || cursor != before+3 {
		t.Fatalf("current cursor=%d err=%v, want %d", cursor, err, before+3)
	}
}

func TestJournalNotifiesEveryChangedSessionOnce(t *testing.T) {
	store, first, _ := claimedSession(t)
	second := openSessionForStore(t, store, "")
	ids := []string{first.ID, second.ID}
	slices.Sort(ids)
	err := store.transaction(t.Context(), "sampler.test_multi_session_journal", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, traceJournalWakeups); err != nil {
			return err
		}
		for _, id := range ids {
			_, session, err := lockSessionHeader(ctx, tx, id)
			if err != nil {
				return err
			}
			for range 2 {
				if _, err := store.appendEvent(ctx, tx, session, &eventpb.Event{
					Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}},
				}); err != nil {
					return err
				}
				if err := store.flushJournal(ctx, tx, session); err != nil {
					return err
				}
			}
		}
		var payloads pq.StringArray
		if err := tx.QueryRowContext(ctx, `SELECT array_agg(payload ORDER BY payload) FROM wake_log WHERE channel=$1`, OutboxChannel).Scan(&payloads); err != nil {
			return err
		}
		if !slices.Equal(payloads, ids) {
			return fmt.Errorf("outbox payloads = %v, want one for each changed Session %v", payloads, ids)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTransactionJournalBatchRollsBackWithItsTransaction(t *testing.T) {
	store, session, _ := claimedSession(t)
	before := session.Cursor
	failure := errors.New("rollback journal batch")
	err := store.transaction(t.Context(), "sampler.test_journal_batch_rollback", func(ctx context.Context, tx *sql.Tx) error {
		_, locked, err := lockSessionHeader(ctx, tx, session.ID)
		if err != nil {
			return err
		}
		for range 2 {
			if _, err := store.appendEvent(ctx, tx, locked, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{
				HarnessStarted: &eventpb.HarnessStarted{},
			}}); err != nil {
				return err
			}
		}
		if _, err := readJournalRange(ctx, blockReadLimits{}, tx, session.ID, before+1, before+2); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatalf("transaction error=%v, want rollback cause", err)
	}
	entries, err := store.Events(t.Context(), session.ID, before, 8)
	if err != nil {
		t.Fatal(err)
	}
	cursor, cursorErr := store.CurrentCursor(t.Context(), session.ID)
	if len(entries) != 0 || cursorErr != nil || cursor != before {
		t.Fatalf("rollback left events=%d cursor=%d err=%v, want no events and cursor %d", len(entries), cursor, cursorErr, before)
	}
}

func TestSplitJournalFlush(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	before := session.Cursor
	// One-event blocks never beat their standalone rows, so every event stays standalone and the
	// standalone writer must split a batch above its entry cap.
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 1, Level: 3}
	const events = eventblock.MaxEntries + 1
	observe := wakeups.Observe(t, store.DB(), dsn, OutboxChannel)
	flush := func(rejectLast bool) error {
		return store.transaction(t.Context(), "sampler.test_split_flush", func(ctx context.Context, tx *sql.Tx) error {
			// A statement trigger observes the actual inserts, independently of
			// the store's grouping calculation. A rejected second group aborts
			// the same transaction that already wrote the first group.
			if _, err := tx.ExecContext(ctx, traceJournalWakeups+`;
				CREATE TEMP TABLE insert_log (ordinal serial, width integer);
				CREATE FUNCTION log_group() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					INSERT INTO insert_log(width) SELECT count(*) FROM new_rows;
					RETURN NULL;
				END $$;
				CREATE TRIGGER group_size AFTER INSERT ON sampler_event
					REFERENCING NEW TABLE AS new_rows FOR EACH STATEMENT EXECUTE FUNCTION log_group()`); err != nil {
				return err
			}
			if rejectLast {
				if _, err := tx.ExecContext(ctx, `ALTER TABLE insert_log ADD CONSTRAINT reject_final_insert CHECK (ordinal <> 2 OR width <> 1)`); err != nil {
					return err
				}
			}
			_, locked, err := lockSessionHeader(ctx, tx, session.ID)
			if err != nil {
				return err
			}
			for range events {
				if _, err := store.appendEvent(ctx, tx, locked, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}); err != nil {
					return err
				}
			}
			if err := store.flushJournal(ctx, tx, locked); err != nil {
				return err
			}
			var groups pq.Int64Array
			var calls int
			if err := tx.QueryRowContext(ctx, `SELECT array_agg(width ORDER BY ordinal),
				(SELECT count(*) FROM wake_log WHERE channel=$1 AND payload=$2) FROM insert_log`, OutboxChannel, session.ID).Scan(&groups, &calls); err != nil {
				return err
			}
			want := []int64{eventblock.MaxEntries, 1}
			if !slices.Equal(groups, want) || calls != 1 {
				return fmt.Errorf("journal insert sizes=%v wakeups=%d, want %v and one wakeup", groups, calls, want)
			}
			return nil
		})
	}
	for _, rejectLast := range []bool{true, false} {
		woke := observe(func() {
			err := flush(rejectLast)
			if rejectLast {
				var constraint *pq.Error
				if !errors.As(err, &constraint) || constraint.Constraint != "reject_final_insert" {
					t.Fatalf("expected final insert failure, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
		want := events
		if rejectLast {
			want = 0
		}
		if woke[OutboxChannel] != (want > 0) {
			t.Fatalf("rejectLast=%t outbox wakeup=%v", rejectLast, woke)
		}
		cursor, err := store.CurrentCursor(t.Context(), session.ID)
		if err != nil || cursor != before+uint64(want) {
			t.Fatalf("cursor=%d err=%v, want %d", cursor, err, before+uint64(want))
		}
		entries, err := store.Events(t.Context(), session.ID, before, events)
		if err != nil || len(entries) != want {
			t.Fatalf("replayed %d events err=%v, want %d", len(entries), err, want)
		}
		for i, entry := range entries {
			seq := before + uint64(i) + 1
			if entry.GetCursor() != seq || entry.GetOrigin().GetSequence() != seq {
				t.Fatalf("entry %d cursor=%d sequence=%d, want %d", i, entry.GetCursor(), entry.GetOrigin().GetSequence(), seq)
			}
		}
	}
}

func TestJournalBatchPrefixBoundsBytesAndEntries(t *testing.T) {
	rows := [][]byte{
		bytes.Repeat([]byte{1}, 3<<20),
		bytes.Repeat([]byte{2}, 2<<20),
		bytes.Repeat([]byte{3}, 1<<20),
	}
	if got := journalBatchPrefix(rows, 256, 4<<20); got != 1 {
		t.Fatalf("byte-bounded prefix=%d, want one 3 MiB row under a 4 MiB cap", got)
	}
	if got := journalBatchPrefix(rows[1:], 1, 4<<20); got != 1 {
		t.Fatalf("entry-bounded prefix=%d, want one row", got)
	}
	if got := journalBatchPrefix(rows, 256, 1<<20); got != 1 {
		t.Fatalf("oversized single-row prefix=%d, want progress with one standalone row", got)
	}
}
