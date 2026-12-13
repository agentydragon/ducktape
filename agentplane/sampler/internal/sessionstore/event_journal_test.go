package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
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
		_, firstSession, err := lockSession(ctx, tx, session.ID)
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
		entries, err := readJournalRange(ctx, tx, session.ID, before+1, before+2)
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
		entries, err = readJournalRange(ctx, tx, session.ID, before+3, before+3)
		if err != nil {
			return err
		}
		if len(entries) != 1 || entries[0].GetCursor() != before+3 {
			return errors.New("journal range read did not flush the final buffered event")
		}
		var calls int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM wake_log WHERE channel=$1 AND payload=''`, OutboxChannel).Scan(&calls); err != nil {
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

func TestTransactionJournalBatchRollsBackWithItsTransaction(t *testing.T) {
	store, session, _ := claimedSession(t)
	before := session.Cursor
	failure := errors.New("rollback journal batch")
	err := store.transaction(t.Context(), "sampler.test_journal_batch_rollback", func(ctx context.Context, tx *sql.Tx) error {
		_, locked, err := lockSession(ctx, tx, session.ID)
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
		if _, err := readJournalRange(ctx, tx, session.ID, before+1, before+2); err != nil {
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
	// Reserve all but two slots for a possible partial block. Three small
	// entries must reach PostgreSQL in a two-row insert and a final singleton.
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: eventblock.MaxEntries - 1, Level: 3}
	observe := wakeups.Observe(t, store.DB(), dsn, OutboxChannel)
	flush := func(rejectLast bool) error {
		return store.transaction(t.Context(), "sampler.test_split_flush", func(ctx context.Context, tx *sql.Tx) error {
			// A statement trigger observes the actual inserts, independently of
			// the store's grouping calculation. A rejected second group aborts
			// the same transaction that already wrote the first two rows.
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
			_, locked, err := lockSession(ctx, tx, session.ID)
			if err != nil {
				return err
			}
			for range 3 {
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
				(SELECT count(*) FROM wake_log WHERE channel=$1 AND payload='') FROM insert_log`, OutboxChannel).Scan(&groups, &calls); err != nil {
				return err
			}
			if !slices.Equal(groups, []int64{2, 1}) || calls != 1 {
				return fmt.Errorf("journal insert sizes=%v wakeups=%d, want [2 1] and one wakeup", groups, calls)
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
		want := 3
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
		entries, err := store.Events(t.Context(), session.ID, before, 8)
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

func TestJournalBlockKeepsFragmentedEvidenceWithinDecodedLimit(t *testing.T) {
	store, session, owner := claimedSession(t)
	large := strings.Repeat("a", 2*BoundaryBytes+40)
	operation := "fragmented-evidence"
	if err := store.ProtocolEvent(t.Context(), owner, operation, eventpb.ExecutionProgress_KIND_EXECUTOR,
		eventpb.ExecutionProgress_PHASE_RECEIVED, map[string]any{"payload": large}); err != nil {
		t.Fatal(err)
	}
	for range 16 {
		if err := store.ProtocolEvent(t.Context(), owner, "other-evidence", eventpb.ExecutionProgress_KIND_EXECUTOR,
			eventpb.ExecutionProgress_PHASE_RECEIVED, map[string]any{"payload": "small evidence"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CompactJournal(t.Context(), session.ID, true); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), session.ID, session.Cursor, 32)
	if err != nil {
		t.Fatal(err)
	}
	var data []byte
	var sequences []uint64
	foundProgress := false
	for _, entry := range entries {
		event := entry.GetEvent()
		if boundary := event.GetBoundaryRecord(); boundary != nil && boundary.GetCorrelationId() == operation {
			if boundary.GetFragmentCount() != 3 || boundary.GetFragmentIndex() != uint32(len(sequences)) {
				t.Fatalf("unexpected fragment %d of %d", boundary.GetFragmentIndex(), boundary.GetFragmentCount())
			}
			data = append(data, boundary.GetPayload()...)
			sequences = append(sequences, entry.GetOrigin().GetSequence())
		}
		if event.GetExecutionProgress().GetOperationId() == operation {
			foundProgress = true
			if !slices.Equal(sequences, event.GetSourceSequences()) {
				t.Fatalf("fragment sources=%v want=%v", event.GetSourceSequences(), sequences)
			}
		}
	}
	if !foundProgress {
		t.Fatal("missing progress for fragmented evidence")
	}
	var want map[string]string
	if err := json.Unmarshal(data, &want); err != nil || want["payload"] != large {
		t.Fatalf("fragment reconstruction failed (payload bytes=%d): %v", len(want["payload"]), err)
	}
}
