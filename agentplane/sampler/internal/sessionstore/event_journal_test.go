package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

func TestTransactionJournalBatchSupportsReadAfterWrite(t *testing.T) {
	store, session, _ := claimedSession(t)
	before := session.Cursor
	err := store.transaction(t.Context(), "sampler.test_journal_batch", func(ctx context.Context, tx *sql.Tx) error {
		// LISTEN sees identical notifications only once per transaction. Count calls
		// before PostgreSQL coalesces them across the two read barriers below.
		if _, err := tx.ExecContext(ctx, `
			SET LOCAL search_path = public, pg_catalog;
			CREATE TEMP TABLE wake_log(channel text, payload text);
			CREATE FUNCTION public.pg_notify(text, text) RETURNS void LANGUAGE SQL AS $$
				INSERT INTO wake_log VALUES ($1, $2);
				SELECT pg_catalog.pg_notify($1, $2)
			$$`); err != nil {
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
