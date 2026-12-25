package storage

import (
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

func observed(cursor uint64, event *eventpb.Event) *eventlogpb.EventEntry {
	observed := entry(cursor)
	observed.Event = event
	return observed
}

func admitted(cursor uint64, commandID, input string) *eventlogpb.EventEntry {
	command := &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{}}}
	if input != "" {
		command.Operation = &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: input}}
	}
	return observed(cursor, &eventpb.Event{Observation: &eventpb.Event_CommandAdmitted{CommandAdmitted: &eventpb.CommandAdmitted{Command: command}}})
}

func modelTurnStarted(cursor uint64, turnID, model string) *eventlogpb.EventEntry {
	return observed(cursor, &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: turnID, Model: model}}})
}

func readContext(t *testing.T, store *Store, sessionID uuid.UUID, kinds []historypb.EventKind, view *historypb.ViewFilter, start uint64) FollowPage {
	t.Helper()
	page, err := store.ReadFollowContext(t.Context(), sessionID, kinds, NewFollowView(view, start, false), 0, start)
	if err != nil {
		t.Fatal(err)
	}
	if page.ThroughCursor != start {
		t.Fatalf("context through %d, want %d", page.ThroughCursor, start)
	}
	return page
}

func TestWindowContextCarriesTheStateAViewNeedsAtItsStart(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	confirmed := confirmedInput(8, "open-turn")
	confirmed.Event.GetHarnessUserMessageConfirmed().OriginCommandIds = []string{"input-command"}
	confirmed.Event.GetHarnessUserMessageConfirmed().Text = wideText
	appendEntries(t, store, sessionID,
		entry(1), // HarnessStarted
		admitted(2, "model-command", ""),
		observed(3, &eventpb.Event{Observation: &eventpb.Event_ModelChanged{ModelChanged: &eventpb.ModelChanged{Model: "test-model-b", CommandId: "model-command"}}}),
		modelTurnStarted(4, "closed-turn", "test-model-a"),
		admitted(5, "interrupt-command", ""),
		observed(6, &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{TurnId: "closed-turn", InterruptedByCommandId: "interrupt-command"}}}),
		admitted(7, "input-command", wideText),
		// A Sampler confirms an input before its turn starts.
		confirmed,
		modelTurnStarted(9, "open-turn", ""),
		itemStarted(10, "completed-item"), itemCompleted(11, "completed-item"),
		reasoningStarted(12, "running-item"), textDelta(13, "running-item", "éa"), textDelta(14, "running-item", "éb"),
		admitted(15, "queued-command", "queued"),
		admitted(16, "failed-command", ""),
		observed(17, &eventpb.Event{Observation: &eventpb.Event_CommandFailed{CommandFailed: &eventpb.CommandFailed{CommandId: "failed-command"}}}),
		observed(18, &eventpb.Event{Observation: &eventpb.Event_ReasoningEffortChanged{ReasoningEffortChanged: &eventpb.ReasoningEffortChanged{Effort: "high"}}}),
		nativeEntry(19, compressible),
	)
	view := &historypb.ViewFilter{WindowContext: true, Bodies: []*historypb.BodyBudget{
		{Field: historypb.BodyField_BODY_FIELD_TEXT, ItemKinds: []eventpb.ItemKind{eventpb.ItemKind_ITEM_KIND_REASONING}, MaxBytes: 3, PrefixBytes: 3},
		{Field: historypb.BodyField_BODY_FIELD_INPUT, MaxBytes: 8, PrefixBytes: 8},
	}}
	page := readContext(t, store, sessionID, nil, view, 19)
	assertDeltaPage(t, "window context", page.Entries, page.Cuts, []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 12, 13, 14, 15, 18},
		deltaCut(7, historypb.BodyField_BODY_FIELD_INPUT, uint64(len(wideText)), 8),
		deltaCut(8, historypb.BodyField_BODY_FIELD_INPUT, uint64(len(wideText)), 8),
		deltaCut(14, historypb.BodyField_BODY_FIELD_TEXT, 3, 0))

	turns := readContext(t, store, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_TURN_STARTED}, view, 19)
	assertDeltaPage(t, "kind-filtered context", turns.Entries, turns.Cuts, []uint64{4, 9})

	// Losing the harness ends the open turn, so its inputs no longer come; its unfinished item still does.
	appendEntries(t, store, sessionID, observed(20, &eventpb.Event{Observation: &eventpb.Event_HarnessLost{HarnessLost: &eventpb.HarnessLost{}}}))
	lost := readContext(t, store, sessionID, nil, &historypb.ViewFilter{WindowContext: true}, 20)
	assertDeltaPage(t, "after the harness is lost", lost.Entries, lost.Cuts, []uint64{2, 3, 4, 5, 6, 9, 12, 13, 14, 15, 18, 20})

	// The latest turn names its model.
	appendEntries(t, store, sessionID, modelTurnStarted(21, "model-turn", "test-model-c"))
	modelTurn := readContext(t, store, sessionID, nil, &historypb.ViewFilter{WindowContext: true}, 21)
	assertDeltaPage(t, "in a turn naming its model", modelTurn.Entries, modelTurn.Cuts, []uint64{2, 3, 15, 18, 20, 21})
}

func TestWindowContextLeavesOutItemsAReconciliationEnded(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID,
		modelTurnStarted(1, "open-turn", "test-model-a"),
		// An interrupted sampling leaves this item without a completion; the reconciliation reports it.
		reasoningStarted(2, "interrupted-item"), textDelta(3, "interrupted-item", "a"),
		reconciled(4, "interrupted-item"),
		reasoningStarted(5, "running-item"), textDelta(6, "running-item", "b"),
	)
	view := &historypb.ViewFilter{WindowContext: true}
	before := readContext(t, store, sessionID, nil, view, 3)
	assertDeltaPage(t, "before the reconciliation", before.Entries, before.Cuts, []uint64{1, 2, 3})
	after := readContext(t, store, sessionID, nil, view, 6)
	assertDeltaPage(t, "after the reconciliation", after.Entries, after.Cuts, []uint64{1, 5, 6})
}

func TestPageReadsCarryTheStateAndDependenciesTheirEntriesNeed(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID,
		admitted(1, "model-command", ""),
		observed(2, &eventpb.Event{Observation: &eventpb.Event_ModelChanged{ModelChanged: &eventpb.ModelChanged{Model: "test-model-b", CommandId: "model-command"}}}),
		itemStarted(3, "old-item"), itemCompleted(4, "old-item"),
		modelTurnStarted(5, "open-turn", "test-model-a"),
		itemStarted(6, "running-item"), textDelta(7, "running-item", "a"), textDelta(8, "running-item", "b"),
		reconciled(9, "old-item"), itemCompleted(10, "running-item"),
	)
	page, err := store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
		Select: &historypb.ReadSessionEventsRequest_BeforeCursor{BeforeCursor: 11}, Limit: 3,
		View: &historypb.ViewFilter{WindowContext: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertDeltaPage(t, "page", page.GetEntries(), page.GetCuts(), []uint64{8, 9, 10})
	// The running item's earlier delta stays for an item read.
	assertDeltaPage(t, "page context", page.GetContext().GetEntries(), page.GetContext().GetCuts(), []uint64{1, 2, 3, 5, 6})
}
