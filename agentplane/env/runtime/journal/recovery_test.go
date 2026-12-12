package journal

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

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
	if err == nil {
		t.Fatalf("stale checkpoint was accepted: %v", got)
	}
	if _, err := j.conn.ExecContext(ctx, "UPDATE checkpoint SET harness_failure_through_cursor=NULL"); err != nil {
		t.Fatal(err)
	}
	if got, err := j.LatestHarnessFailureCursor(ctx); err == nil {
		t.Fatalf("missing checkpoint was accepted: %v", got)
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
