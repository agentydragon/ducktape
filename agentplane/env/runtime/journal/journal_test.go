package journal

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/protobuf/proto"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func TestConcurrentUserMessageConfirmationsCommitOnce(t *testing.T) {
	journal := openTestJournal(t)
	ctx := context.Background()
	command := &commandpb.Command{CommandId: "input-1", Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "hello"}}}
	if _, _, err := journal.Admit(ctx, command, ""); err != nil {
		t.Fatal(err)
	}
	event := &eventpb.Event{Observation: &eventpb.Event_HarnessUserMessageConfirmed{HarnessUserMessageConfirmed: &eventpb.HarnessUserMessageConfirmed{OriginCommandIds: []string{"input-1"}, Text: "hello", TurnId: "turn", HarnessMessageId: "item"}}}
	before := journal.LastCursor()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := journal.Append(ctx, event, AppendOptions{TerminalCommandIDs: []string{"input-1"}})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := journal.LastCursor(); got != before+1 {
		t.Fatalf("concurrent confirmations advanced cursor to %d, want %d", got, before+1)
	}
}

func TestAdmissionDeduplicatesFullCommandAndRejectsConflicts(t *testing.T) {
	journal := openTestJournal(t)
	ctx := context.Background()
	command := &commandpb.Command{
		CommandId: "input-1",
		Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "hello"}},
	}
	entry, admitted, err := journal.Admit(ctx, command, "")
	if err != nil || !admitted || entry.GetCursor() != 1 {
		t.Fatalf("first admission = (%v, %t, %v)", entry, admitted, err)
	}
	duplicate, admitted, err := journal.Admit(ctx, proto.CloneOf(command), "")
	if err != nil || admitted || duplicate == nil || !proto.Equal(duplicate, entry) || journal.LastCursor() != 1 {
		t.Fatalf("duplicate admission = (%v, %t, %v), first=%v cursor=%d", duplicate, admitted, err, entry, journal.LastCursor())
	}
	conflict := proto.CloneOf(command)
	conflict.GetSubmitInput().Text = "different"
	if _, _, err := journal.Admit(ctx, conflict, ""); !errors.Is(err, ErrCommandConflict) {
		t.Fatalf("conflicting admission error = %v", err)
	}
	if journal.LastCursor() != 1 {
		t.Fatalf("conflicting admission advanced cursor to %d", journal.LastCursor())
	}
}

func TestTurnTargetedAdmissionRejectsStaleInterrupt(t *testing.T) {
	journal := openTestJournal(t)
	ctx := context.Background()
	if _, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "old-turn"}},
	}, AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, event := range []*eventpb.Event{
		{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{TurnId: "old-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED}}},
		{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "next-turn"}}},
	} {
		if _, err := journal.Append(ctx, event, AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	interrupt := &commandpb.Command{
		CommandId: "interrupt-old",
		Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "old-turn"}},
	}
	if _, _, err := journal.Admit(ctx, interrupt, "old-turn"); !errors.Is(err, ErrActiveTurnChanged) {
		t.Fatalf("stale interrupt error = %v", err)
	}
	entries, err := journal.Since(ctx, 0, 8)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.GetEvent().GetCommandAdmitted() != nil {
			t.Fatal("stale interrupt was admitted")
		}
	}
	if journal.LastCursor() != 3 {
		t.Fatalf("stale interrupt advanced cursor to %d", journal.LastCursor())
	}
}

func TestDuplicateInterruptReturnsOriginalAdmissionAfterTurnEndsAndSeal(t *testing.T) {
	ctx := context.Background()
	journal := openTestJournal(t)
	if _, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "turn-1"}},
	}, AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	command := &commandpb.Command{
		CommandId: "interrupt-1",
		Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "turn-1"}},
	}
	original, admitted, err := journal.Admit(ctx, command, "turn-1")
	if err != nil || !admitted {
		t.Fatalf("initial interrupt admission = (%v, %t, %v)", original, admitted, err)
	}
	if _, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
			TurnId: "turn-1", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
		}},
	}, AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Seal(ctx, "incarnation"); err != nil {
		t.Fatal(err)
	}

	retried, admitted, err := journal.Admit(ctx, proto.CloneOf(command), "turn-1")
	if err != nil || admitted || retried == nil || !proto.Equal(retried, original) {
		t.Fatalf("duplicate interrupt admission = (%v, %t, %v), original %v", retried, admitted, err, original)
	}
	conflicting := proto.CloneOf(command)
	conflicting.GetInterruptTurn().TurnId = "another-turn"
	if _, _, err := journal.Admit(ctx, conflicting, "another-turn"); !errors.Is(err, ErrCommandConflict) {
		t.Fatalf("conflicting stale interrupt error = %v", err)
	}
	fresh := proto.CloneOf(command)
	fresh.CommandId = "interrupt-2"
	if _, _, err := journal.Admit(ctx, fresh, "turn-1"); !errors.Is(err, ErrSealed) {
		t.Fatalf("fresh interrupt after seal error = %v", err)
	}
}

func TestOneEventCoalescesCommandReceiptsAtomically(t *testing.T) {
	journal := openTestJournal(t)
	ctx := context.Background()
	for _, id := range []string{"input-a", "input-b"} {
		command := &commandpb.Command{
			CommandId: id,
			Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: id}},
		}
		if _, _, err := journal.Admit(ctx, command, ""); err != nil {
			t.Fatal(err)
		}
	}
	event := &eventpb.Event{
		Observation: &eventpb.Event_HarnessUserMessageConfirmed{HarnessUserMessageConfirmed: &eventpb.HarnessUserMessageConfirmed{
			OriginCommandIds: []string{"input-a", "input-b"}, Text: "combined", HarnessMessageId: "native-7", TurnId: "turn-1",
		}},
	}
	receipt, err := journal.Append(ctx, event, AppendOptions{
		TerminalCommandIDs: []string{"input-a", "input-b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"input-a", "input-b"} {
		command, err := journal.GetCommand(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if command == nil || command.TerminalCursor == nil || *command.TerminalCursor != receipt.GetCursor() {
			t.Fatalf("receipt for %s = %+v", id, command)
		}
	}
	entries, err := journal.Since(ctx, receipt.GetCursor()-1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !proto.Equal(entries[0].GetEvent().GetHarnessUserMessageConfirmed(), event.GetHarnessUserMessageConfirmed()) {
		t.Fatalf("terminal receipt event = %v", entries)
	}
	before := journal.LastCursor()
	_, err = journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessUserMessageConfirmed{HarnessUserMessageConfirmed: &eventpb.HarnessUserMessageConfirmed{Text: "orphan"}},
	}, AppendOptions{TerminalCommandIDs: []string{"input-a", "missing"}})
	if !errors.Is(err, ErrUnknownCommand) {
		t.Fatalf("unknown receipt error = %v", err)
	}
	if journal.LastCursor() != before {
		t.Fatalf("rejected receipt append published cursor %d; want %d", journal.LastCursor(), before)
	}
}

func TestNativeRequestSurvivesJournalReopenAndPartialSettlement(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(ctx, path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	commands := []*commandpb.Command{
		{CommandId: "model-1", Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: "test-model"}}},
		{CommandId: "effort-1", Operation: &commandpb.Command_ChangeReasoningEffort{ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: "high"}}},
		{CommandId: "input-1", Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "hello"}}},
	}
	for _, command := range commands {
		if _, _, err := journal.Admit(ctx, command, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := journal.DispatchPlanned(ctx, command.CommandId); err != nil {
			t.Fatal(err)
		}
	}
	if err := journal.RecordNativeRequest(ctx, "request-1", harness.CodexTurnStart, []string{"input-1", "model-1", "effort-1"}); err != nil {
		t.Fatal(err)
	}
	receipt, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_ModelChanged{ModelChanged: &eventpb.ModelChanged{CommandId: "model-1", Model: "test-model"}},
	}, AppendOptions{TerminalCommandIDs: []string{"model-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = Open(ctx, path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	requests, err := journal.PendingNativeRequests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 || requests[0].ID != "request-1" || requests[0].Kind != harness.CodexTurnStart || len(requests[0].Commands) != 3 {
		t.Fatalf("recovered requests = %+v", requests)
	}
	for i, record := range requests[0].Commands {
		if !proto.Equal(record.Command, commands[i]) || !record.DispatchPlanned {
			t.Fatalf("recovered command = %+v", record)
		}
	}
	if cursor := requests[0].Commands[0].TerminalCursor; cursor == nil || *cursor != receipt.GetCursor() {
		t.Fatalf("lost settled model receipt: %v", cursor)
	}
	if _, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_ReasoningEffortChanged{ReasoningEffortChanged: &eventpb.ReasoningEffortChanged{CommandId: "effort-1", Effort: "high"}},
	}, AppendOptions{TerminalCommandIDs: []string{"effort-1"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessUserMessageConfirmed{HarnessUserMessageConfirmed: &eventpb.HarnessUserMessageConfirmed{OriginCommandIds: []string{"input-1"}, HarnessMessageId: "message-1", TurnId: "turn-1", Text: "hello"}},
	}, AppendOptions{TerminalCommandIDs: []string{"input-1"}}); err != nil {
		t.Fatal(err)
	}
	requests, err = journal.PendingNativeRequests(ctx)
	if err != nil || len(requests) != 0 {
		t.Fatalf("settled requests = %+v, error = %v", requests, err)
	}
}

func requireJournalChange(t *testing.T, changed <-chan struct{}) {
	t.Helper()
	select {
	case <-changed:
	default:
		t.Fatal("journal reader missed a change")
	}
}

func TestCloseWakesIdleJournalReaders(t *testing.T) {
	journal := openTestJournal(t)
	changed := journal.ChangesSince()
	if entries, err := journal.Since(t.Context(), 0, 1); err != nil || len(entries) != 0 {
		t.Fatalf("initial read = %v, %v", entries, err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	requireJournalChange(t, changed)
	if _, err := journal.Since(t.Context(), 0, 1); err == nil {
		t.Fatal("closed journal remained readable")
	}
}

func TestJournalBatchPublishesAtCommitBoundary(t *testing.T) {
	journal := openTestJournal(t)
	ctx := context.Background()
	changed := journal.ChangesSince()
	err := journal.WithBatch(ctx, func(batchCtx context.Context) error {
		first, err := journal.Append(batchCtx, &eventpb.Event{
			Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "batch-turn"}},
		}, AppendOptions{})
		if err != nil {
			return err
		}
		if first.GetCursor() != 1 || journal.LastCursor() != 0 {
			return errors.New("batch exposed an uncommitted cursor")
		}
		select {
		case <-changed:
			return errors.New("uncommitted entry woke journal readers")
		default:
		}
		if err := journal.CommitBatch(batchCtx); err != nil {
			return err
		}
		if journal.LastCursor() != 1 || journal.RecoveryState().ActiveTurnID != "batch-turn" {
			return errors.New("batch commit did not publish its checkpoint")
		}
		requireJournalChange(t, changed)
		changed = journal.ChangesSince()
		_, err = journal.Append(batchCtx, &eventpb.Event{
			Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
				TurnId: "batch-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
			}},
		}, AppendOptions{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	requireJournalChange(t, changed)
	if journal.LastCursor() != 2 || journal.RecoveryState().ActiveTurnID != "" {
		t.Fatalf("batch final state = %+v", journal.RecoveryState())
	}
}

func TestApplyCheckpointIgnoresMismatchedTurnCompletion(t *testing.T) {
	state := RecoveryState{ActiveTurnID: "active-successor"}
	applyCheckpoint(&state, &eventlogpb.EventEntry{
		Cursor: 7,
		Event: &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
			TurnId: "finished-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
		}}},
	})
	if state.ThroughCursor != 7 || state.ActiveTurnID != "active-successor" {
		t.Fatalf("checkpoint after mismatched completion = %+v", state)
	}
}

func TestStaleTurnCompletionsDoNotClearCurrentTurnOrPoisonBatch(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(ctx, path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	appendTurn := func(turnID string) {
		t.Helper()
		if _, err := journal.Append(ctx, &eventpb.Event{
			Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: turnID}},
		}, AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	completeTurn := func(turnID string) {
		t.Helper()
		if _, err := journal.Append(ctx, &eventpb.Event{
			Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
				TurnId: turnID, Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
			}},
		}, AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	appendTurn("finished-turn")
	completeTurn("finished-turn")
	appendTurn("active-successor")

	// A duplicate completion can arrive inside the generic frame batch. It must
	// leave the successor checkpoint intact and be a no-op, not fail the batch.
	if err := journal.WithBatch(ctx, func(batchCtx context.Context) error {
		for _, turnID := range []string{"finished-turn", "unknown-turn"} {
			entry, err := journal.Append(batchCtx, &eventpb.Event{
				Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
					TurnId: turnID, Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
				}},
			}, AppendOptions{})
			if err != nil {
				return err
			}
			if entry != nil {
				return errors.New("stale completion was appended")
			}
		}
		entry, err := journal.Append(batchCtx, &eventpb.Event{
			Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("still writable")}},
		}, AppendOptions{})
		if err != nil {
			return err
		}
		if entry == nil {
			return errors.New("ordinary Event was not appended after duplicate completion")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := journal.RecoveryState().ActiveTurnID; got != "active-successor" {
		t.Fatalf("active turn after stale completion = %q, want active-successor", got)
	}
	var successorEnd sql.NullInt64
	if err := journal.conn.QueryRowContext(ctx, "SELECT end_cursor FROM turn_boundary WHERE turn_id = ?", "active-successor").Scan(&successorEnd); err != nil {
		t.Fatal(err)
	}
	if successorEnd.Valid {
		t.Fatalf("successor turn ended at cursor %d after stale completion", successorEnd.Int64)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = Open(ctx, path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	if got := journal.RecoveryState().ActiveTurnID; got != "active-successor" {
		t.Fatalf("recovered active turn after stale completion = %q, want active-successor", got)
	}

	completeTurn("active-successor")
	beforeDuplicate := journal.LastCursor()
	entry, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
			TurnId: "active-successor", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
		}},
	}, AppendOptions{})
	if err != nil || entry != nil {
		t.Fatalf("duplicate completion entry = %v, err = %v", entry, err)
	}
	if journal.LastCursor() != beforeDuplicate || journal.RecoveryState().ActiveTurnID != "" {
		t.Fatalf("duplicate final completion changed journal: cursor=%d state=%+v", journal.LastCursor(), journal.RecoveryState())
	}
}

func TestCompletionWithCorruptTurnBoundaryDoesNotPublishCheckpoint(t *testing.T) {
	for _, corruption := range []string{"missing", "already closed"} {
		t.Run(corruption, func(t *testing.T) {
			journal := openTestJournal(t)
			ctx := context.Background()
			if _, err := journal.Append(ctx, &eventpb.Event{
				Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "active-turn"}},
			}, AppendOptions{}); err != nil {
				t.Fatal(err)
			}
			statement := "DELETE FROM turn_boundary WHERE turn_id = ?"
			if corruption == "already closed" {
				statement = "UPDATE turn_boundary SET end_cursor = 1, status = ? WHERE turn_id = ?"
				if _, err := journal.conn.ExecContext(ctx, statement, eventpb.TurnStatus_TURN_STATUS_COMPLETED, "active-turn"); err != nil {
					t.Fatal(err)
				}
			} else if _, err := journal.conn.ExecContext(ctx, statement, "active-turn"); err != nil {
				t.Fatal(err)
			}

			entry, err := journal.Append(ctx, &eventpb.Event{
				Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
					TurnId: "active-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
				}},
			}, AppendOptions{})
			var storageErr *StorageError
			if entry != nil || !errors.As(err, &storageErr) {
				t.Fatalf("completion with %s boundary = entry %v, err %v; want storage error", corruption, entry, err)
			}
			if journal.LastCursor() != 1 || journal.RecoveryState().ThroughCursor != 1 || journal.RecoveryState().ActiveTurnID != "active-turn" {
				t.Fatalf("failed completion published checkpoint: cursor=%d state=%+v", journal.LastCursor(), journal.RecoveryState())
			}
			var entries int
			var through int64
			var active string
			if err := journal.conn.QueryRowContext(ctx, "SELECT count(*) FROM event_entry").Scan(&entries); err != nil {
				t.Fatal(err)
			}
			if err := journal.conn.QueryRowContext(ctx, "SELECT through_cursor, active_turn_id FROM checkpoint WHERE id = 1").Scan(&through, &active); err != nil {
				t.Fatal(err)
			}
			if entries != 1 || through != 1 || active != "active-turn" {
				t.Fatalf("failed completion changed durable checkpoint: entries=%d through=%d active=%q", entries, through, active)
			}
		})
	}
}

func TestFailedJournalWriteDoesNotPublishCursor(t *testing.T) {
	journal := openTestJournal(t)
	ctx := context.Background()
	if _, err := journal.conn.ExecContext(ctx, `CREATE TRIGGER reject_event BEFORE INSERT ON event_entry BEGIN SELECT RAISE(ABORT, 'blocked write'); END`); err != nil {
		t.Fatal(err)
	}
	changed := journal.ChangesSince()
	_, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessLost{HarnessLost: &eventpb.HarnessLost{}},
	}, AppendOptions{})
	if err == nil {
		t.Fatal("expected injected journal write failure")
	}
	requireJournalChange(t, changed)
	if journal.LastCursor() != 0 || journal.RecoveryState().ThroughCursor != 0 {
		t.Fatalf("failed write was published: state=%+v", journal.RecoveryState())
	}
	if _, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessLost{HarnessLost: &eventpb.HarnessLost{}},
	}, AppendOptions{}); !errors.Is(err, ErrFailed) {
		t.Fatalf("writer after storage failure error = %v", err)
	}
}

func journalWithExternalReader(t *testing.T) (*Journal, *sql.DB, *sql.Tx) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(t.Context(), path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	reader, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	read, err := reader.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = read.Rollback() })
	var count int
	if err := read.QueryRowContext(t.Context(), "SELECT count(*) FROM event_entry").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return journal, reader, read
}

func TestJournalCommitWaitsForExternalReader(t *testing.T) {
	journal, reader, read := journalWithExternalReader(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- journal.WithBatch(ctx, func(ctx context.Context) error {
			_, err := journal.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessLost{HarnessLost: &eventpb.HarnessLost{}}}, AppendOptions{})
			return err
		})
	}()
	// Once COMMIT holds a PENDING lock, SQLite refuses new readers while it
	// waits for the original reader. Observe that boundary instead of sleeping.
	for {
		select {
		case err := <-done:
			t.Fatalf("commit returned while the external reader held its lock: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		default:
		}
		var count int
		err := reader.QueryRowContext(ctx, "SELECT count(*) FROM event_entry").Scan(&count)
		if err == nil {
			continue
		}
		var sqliteErr *sqlite.Error
		if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_BUSY {
			t.Fatalf("probe reader = %v, want lock contention", err)
		}
		break
	}
	if journal.LastCursor() != 0 {
		t.Fatal("blocked commit published its cursor")
	}
	if err := read.Rollback(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("commit after reader released its lock: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if journal.LastCursor() != 1 || journal.RecoveryState().ThroughCursor != 1 {
		t.Fatalf("committed state = %+v, want cursor 1", journal.RecoveryState())
	}
	if _, err := journal.Seal(ctx, "test-incarnation"); err != nil {
		t.Fatalf("seal after transient reader: %v", err)
	}
}

func TestFailedCommitReleasesSQLiteLocks(t *testing.T) {
	for _, batch := range []bool{false, true} {
		name := "append"
		if batch {
			name = "batch"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			journal, reader, read := journalWithExternalReader(t)
			// Force the terminal contention path even when normal writes wait for readers.
			if _, err := journal.conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
				t.Fatal(err)
			}
			var count int
			write := func(ctx context.Context) error {
				_, err := journal.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessLost{HarnessLost: &eventpb.HarnessLost{}}}, AppendOptions{})
				return err
			}
			var commitErr error
			if batch {
				commitErr = journal.WithBatch(ctx, write)
			} else {
				commitErr = write(ctx)
			}
			if !isStorageError(commitErr) {
				t.Fatalf("commit while external reader holds a lock = %v, want storage error", commitErr)
			}
			if err := read.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err := reader.QueryRowContext(ctx, "SELECT count(*) FROM event_entry").Scan(&count); err != nil {
				t.Fatalf("failed COMMIT retained SQLite locks: %v (commit error: %v)", err, commitErr)
			}
			if count != 0 || journal.LastCursor() != 0 || journal.RecoveryState().ThroughCursor != 0 {
				t.Fatalf("failed commit exposed entries: stored=%d state=%+v", count, journal.RecoveryState())
			}
			if err := write(ctx); !errors.Is(err, ErrFailed) {
				t.Fatalf("writer after failed COMMIT = %v, want failed journal", err)
			}
		})
	}
}

func TestUnfinishedReadOnlyScanFailsCommitAndLeavesJournalFailed(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(ctx, path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	event := &eventpb.Event{Observation: &eventpb.Event_Native{Native: &eventpb.Native{Line: "retained frame"}}}
	for range 2 {
		if _, err := journal.Append(ctx, event, AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	before := journal.RecoveryState()
	reader, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	// A diagnostic decoder can hold this cursor open while processing each row,
	// even though it opened read-only and never explicitly began a transaction.
	rows, err := reader.QueryContext(ctx, "SELECT cursor, metadata FROM event_entry")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rows.Close() })
	if !rows.Next() {
		t.Fatalf("read first retained row: %v", rows.Err())
	}
	staged := false
	err = journal.WithBatch(ctx, func(ctx context.Context) error {
		_, err := journal.Append(ctx, event, AppendOptions{})
		staged = err == nil
		return err
	})
	var storageErr *StorageError
	var sqliteErr *sqlite.Error
	if !staged || !errors.As(err, &storageErr) || !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_BUSY {
		t.Fatalf("commit behind unfinished scan: staged=%t, err=%v", staged, err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if got := journal.RecoveryState(); got != before {
		t.Fatalf("failed commit changed checkpoint: before=%+v after=%+v", before, got)
	}
	if _, err := journal.Append(ctx, event, AppendOptions{}); !errors.Is(err, ErrFailed) {
		t.Fatalf("journal after reader released its lock: %v", err)
	}
}

func TestJournalSealReopensWithDurableReopenEvent(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	first, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessExited{HarnessExited: &eventpb.HarnessExited{ExitCode: 0}},
	}, AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	changed := journal.ChangesSince()
	sealedAt, err := journal.Seal(ctx, "incarnation-a")
	if err != nil || sealedAt != first.GetCursor() {
		t.Fatalf("seal = %d, %v", sealedAt, err)
	}
	requireJournalChange(t, changed)
	if _, err := journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_Native{Native: &eventpb.Native{Line: "after seal"}},
	}, AppendOptions{}); !errors.Is(err, ErrSealed) {
		t.Fatalf("append after seal error = %v", err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if seal := reopened.SealState(); seal == nil || seal.Cursor != first.GetCursor() {
		t.Fatalf("reopened seal = %+v", seal)
	}
	changed = reopened.ChangesSince()
	if err := reopened.Reopen(ctx, "incarnation-b"); err != nil {
		t.Fatal(err)
	}
	requireJournalChange(t, changed)
	if reopened.SealState() != nil {
		t.Fatal("reopen left the seal published")
	}
	entries, err := reopened.Since(ctx, first.GetCursor(), 1)
	if err != nil || len(entries) != 1 || entries[0].GetEvent().GetJournalReopened().GetIncarnationUid() != "incarnation-b" {
		t.Fatalf("reopen event = %v, %v", entries, err)
	}
}

func openTestJournal(t *testing.T) *Journal {
	t.Helper()
	journal, err := Open(context.Background(), filepath.Join(t.TempDir(), "journal.sqlite"), "test-source")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	return journal
}

func TestCommittedBatchAllowsReplayAndAdmissionWhileCallbackWaits(t *testing.T) {
	journal := openTestJournal(t)
	committed, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- journal.WithBatch(context.Background(), func(ctx context.Context) error {
			if _, err := journal.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_Native{Native: &eventpb.Native{Line: "first"}}}, AppendOptions{}); err != nil {
				return err
			}
			if err := journal.CommitBatch(ctx); err != nil {
				return err
			}
			close(committed)
			<-release
			_, err := journal.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_Native{Native: &eventpb.Native{Line: "last"}}}, AppendOptions{})
			return err
		})
	}()
	<-committed
	replayed := make(chan error, 1)
	go func() {
		entries, err := journal.Since(context.Background(), 0, 10)
		if err != nil {
			replayed <- err
			return
		}
		if len(entries) != 1 || entries[0].GetEvent().GetNative().Line != "first" {
			replayed <- errors.New("committed batch was not available to replay")
			return
		}
		_, _, err = journal.Admit(context.Background(), &commandpb.Command{CommandId: "between", Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "between"}}}, "")
		replayed <- err
	}()
	select {
	case err := <-replayed:
		close(release)
		if batchErr := <-done; batchErr != nil {
			t.Fatal(batchErr)
		}
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(release)
		<-done
		<-replayed
		t.Fatal("committed callback retained journal writer ownership")
	}
	entries, err := journal.Since(context.Background(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || entries[1].GetEvent().GetCommandAdmitted().GetCommand().GetCommandId() != "between" || entries[2].GetEvent().GetNative().Line != "last" {
		t.Fatalf("journal handoff order = %v", entries)
	}
}

// Journal and History rows store events as binary protobuf. A row written while `HarnessStderr` was
// `string text = 1` must decode under `bytes data = 1`: these are the bytes that schema wrote for
// Event{harness_stderr: {text: "λ old"}}.
func TestHarnessStderrDecodesRowsWrittenAsString(t *testing.T) {
	stored := []byte{0x3a, 0x08, 0x0a, 0x06, 0xce, 0xbb, ' ', 'o', 'l', 'd'}
	var event eventpb.Event
	if err := proto.Unmarshal(stored, &event); err != nil {
		t.Fatal(err)
	}
	if got := string(event.GetHarnessStderr().GetData()); got != "λ old" {
		t.Fatalf("decoded stderr = %q", got)
	}
}
