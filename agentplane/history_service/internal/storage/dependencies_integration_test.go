package storage

import (
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
)

func commandFailed(cursor uint64, commandID string) *eventlogpb.EventEntry {
	return observed(cursor, &eventpb.Event{Observation: &eventpb.Event_CommandFailed{CommandFailed: &eventpb.CommandFailed{CommandId: commandID}}})
}

func TestWindowContextSendsWhatLaterEntriesDependOnFirst(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	confirmed := confirmedInput(4, "old-turn")
	confirmed.Event.GetHarnessUserMessageConfirmed().OriginCommandIds = []string{"old-command"}
	appendEntries(t, store, sessionID,
		itemStarted(1, "old-item"), itemCompleted(2, "old-item"),
		admitted(3, "old-command", "old input"), confirmed,
		reconciled(5, "old-item"),
		modelTurnStarted(6, "old-turn", ""),
		observed(7, &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{TurnId: "old-turn"}}}),
		itemStarted(8, "unnamed-item"), itemCompleted(9, "unnamed-item"),
	)
	follow := func(kinds []historypb.EventKind) (*FollowView, FollowPage) {
		t.Helper()
		view := NewFollowView(&historypb.ViewFilter{WindowContext: true}, 9, false)
		windowContext, err := store.ReadFollowContext(t.Context(), sessionID, kinds, view, 0, 9)
		if err != nil {
			t.Fatal(err)
		}
		return view, windowContext
	}
	view, windowContext := follow(nil)
	assertDeltaPage(t, "window context", windowContext.Entries, windowContext.Cuts, []uint64{6, 7})

	// Live entries name an item and a command from before the start, and an item started after it.
	appendEntries(t, store, sessionID, itemStarted(10, "new-item"), reconciled(11, "old-item", "new-item"), commandFailed(12, "old-command"))
	page, err := store.ReadFollowEntries(t.Context(), sessionID, 9, nil, false, view)
	if err != nil {
		t.Fatal(err)
	}
	assertDeltaPage(t, "live entries", page.Entries, page.Cuts, []uint64{10, 11, 12})
	assertDeltaPage(t, "their dependencies", page.Context, page.ContextCuts, []uint64{1, 3, 4, 5})

	// The stream sent them already.
	appendEntries(t, store, sessionID, reconciled(13, "old-item"))
	if page, err = store.ReadFollowEntries(t.Context(), sessionID, 12, nil, false, view); err != nil {
		t.Fatal(err)
	}
	assertDeltaPage(t, "repeated dependencies", page.Context, page.ContextCuts, nil)

	// Without ItemStarted, a stream reads no item's dependencies.
	kinds := []historypb.EventKind{historypb.EventKind_EVENT_KIND_CONVERSATION_RECONCILED, historypb.EventKind_EVENT_KIND_COMMAND_ADMITTED, historypb.EventKind_EVENT_KIND_COMMAND_FAILED}
	view, _ = follow(kinds)
	if page, err = store.ReadFollowEntries(t.Context(), sessionID, 9, kinds, false, view); err != nil {
		t.Fatal(err)
	}
	assertDeltaPage(t, "kind-filtered dependencies", page.Context, page.ContextCuts, []uint64{3})
}

func TestWindowContextCarriesItsOwnDependencies(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID,
		itemStarted(1, "old-item"), itemCompleted(2, "old-item"),
		modelTurnStarted(3, "open-turn", ""),
		itemStarted(4, "followed-item"),
		// A reconciliation naming the followed item names an older one too.
		reconciled(5, "followed-item", "old-item"),
	)
	view := &historypb.ViewFilter{WindowContext: true, FollowItems: []*historypb.FollowedItem{{ItemId: "followed-item", HeldThroughCursor: 4}}}
	page := readContext(t, store, sessionID, nil, view, 5)
	assertDeltaPage(t, "window context", page.Entries, page.Cuts, []uint64{1, 3, 5})
}
