package journal

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestRecoveryEventKindsMatchProto(t *testing.T) {
	fields := (&eventpb.Event{}).ProtoReflect().Descriptor().Fields()
	for name, want := range map[string]int32{
		"harness_started":       harnessStartedKind,
		"harness_exited":        harnessExitedKind,
		"harness_launch_failed": harnessLaunchFailedKind,
	} {
		field := fields.ByName(protoreflect.Name(name))
		if field == nil || int32(field.Number()) != want {
			t.Fatalf("%s field number = %v, want %d", name, field, want)
		}
	}
}

func TestObservedItemKeepsOwningTurnWhenItCompletesLater(t *testing.T) {
	journal := openTestJournal(t)
	ctx := context.Background()
	for _, event := range []*eventpb.Event{
		{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "owner"}}},
		{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "tool", Kind: eventpb.ItemKind_ITEM_KIND_TOOL_CALL, ToolName: "commandExecution"}}},
		{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{TurnId: "owner", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED}}},
		{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "later"}}},
		{Observation: &eventpb.Event_ItemCompleted{ItemCompleted: &eventpb.ItemCompleted{ItemId: "tool", Outcome: &eventpb.ItemCompleted_Tool{Tool: &eventpb.ToolResult{Output: "done", Succeeded: true}}}}},
		{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{TurnId: "later", Status: eventpb.TurnStatus_TURN_STATUS_INTERRUPTED}}},
	} {
		if _, err := journal.Append(ctx, event, AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	items, err := journal.ObservedItems(ctx, "later")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items["tool"].TurnID != "owner" || !items["tool"].Completed || items["tool"].Output != "done" {
		t.Fatalf("lost item owner or later completion: %+v", items)
	}
}

func TestHarnessFailureBackfillResumesAndKeepsEvidence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	j, err := Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	var failure uint64
	if err := j.WithBatch(ctx, func(ctx context.Context) error {
		entry, err := j.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessLaunchFailed{HarnessLaunchFailed: &eventpb.HarnessLaunchFailed{Reason: "failed"}}}, AppendOptions{})
		if err != nil {
			return err
		}
		failure = entry.Cursor
		for range 2*harnessFailureBackfillPageSize + 1 {
			if _, err := j.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessExited{HarnessExited: &eventpb.HarnessExited{StoppedByRunner: true}}}, AppendOptions{}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	db := openJournalFile(t, path)
	if _, err := db.ExecContext(ctx, "UPDATE checkpoint SET harness_failure_through_cursor=NULL"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	// Interrupt the upgraded journal's second progress commit.
	if _, err := j.conn.ExecContext(ctx, `CREATE TEMP TRIGGER stop_backfill BEFORE UPDATE ON harness_failure_backfill BEGIN SELECT RAISE(ABORT, 'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := j.LatestHarnessFailureCursor(ctx); err == nil {
		t.Fatal("backfill unexpectedly completed")
	}
	var next, through int64
	if err := j.conn.QueryRowContext(ctx, "SELECT through_cursor, next_cursor FROM harness_failure_backfill WHERE id=1").Scan(&through, &next); err != nil {
		t.Fatal(err)
	}
	if next != through-harnessFailureBackfillPageSize {
		t.Fatalf("saved scan position = %d at journal end %d", next, through)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	got, err := j.LatestHarnessFailureCursor(ctx)
	if err != nil || got == nil || *got != failure {
		t.Fatalf("resumed failure = %v, %v, want %d", got, err, failure)
	}
	var savedFailure, validThrough sql.NullInt64
	if err := j.conn.QueryRowContext(ctx, "SELECT harness_failure_cursor, harness_failure_through_cursor FROM checkpoint WHERE id=1").Scan(&savedFailure, &validThrough); err != nil {
		t.Fatal(err)
	}
	if !savedFailure.Valid || savedFailure.Int64 != int64(failure) || !validThrough.Valid || validThrough.Int64 != through {
		t.Fatalf("backfilled checkpoint = %v, %v", savedFailure, validThrough)
	}
}

func TestHarnessFailureCheckpointRejectsStaleAndRollsBack(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	j, err := Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	first, err := j.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessLaunchFailed{HarnessLaunchFailed: &eventpb.HarnessLaunchFailed{Reason: "failed"}}}, AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("abort transaction")
	err = j.WithBatch(ctx, func(ctx context.Context) error {
		if _, err := j.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}, AppendOptions{}); err != nil {
			return err
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("rollback = %v", err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	got, err := j.LatestHarnessFailureCursor(ctx)
	if err != nil || got == nil || *got != first.Cursor {
		t.Fatalf("failure after rollback = %v, %v", got, err)
	}
	if _, err := j.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}, AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	// An old binary can advance the journal without advancing the new field.
	if _, err := j.conn.ExecContext(ctx, "UPDATE checkpoint SET harness_failure_cursor=?, harness_failure_through_cursor=?", first.Cursor, first.Cursor); err != nil {
		t.Fatal(err)
	}
	got, err = j.LatestHarnessFailureCursor(ctx)
	if err != nil || got != nil {
		t.Fatalf("stale failure after newer start = %v, %v", got, err)
	}
}

func TestLatestHarnessFailureCursorIgnoresSetupAndOrderlyExit(t *testing.T) {
	j := openTestJournal(t)
	ctx := t.Context()
	var want *uint64
	for _, test := range []struct {
		event           *eventpb.Event
		failed, started bool
	}{
		{event: &eventpb.Event{Observation: &eventpb.Event_SetupFinished{SetupFinished: &eventpb.SetupFinished{ExitCode: 1}}}},
		{event: &eventpb.Event{Observation: &eventpb.Event_HarnessLaunchFailed{HarnessLaunchFailed: &eventpb.HarnessLaunchFailed{Reason: "failed"}}}, failed: true},
		{event: &eventpb.Event{Observation: &eventpb.Event_HarnessExited{HarnessExited: &eventpb.HarnessExited{StoppedByRunner: true}}}},
		{event: &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}, started: true},
		{event: &eventpb.Event{Observation: &eventpb.Event_HarnessExited{HarnessExited: &eventpb.HarnessExited{ExitCode: 17}}}, failed: true},
		{event: &eventpb.Event{Observation: &eventpb.Event_SetupInterrupted{SetupInterrupted: &eventpb.SetupInterrupted{}}}},
		{event: &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}, started: true},
	} {
		entry, err := j.Append(ctx, test.event, AppendOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if test.failed {
			cursor := entry.Cursor
			want = &cursor
		}
		if test.started {
			want = nil
		}
		got, err := j.LatestHarnessFailureCursor(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Fatalf("failure after %v = %v, want %v", test.event, got, want)
		}
	}
}
