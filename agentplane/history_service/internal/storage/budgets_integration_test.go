package storage

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
)

// Two bytes per character, so an odd prefix falls inside one.
var wideText = strings.Repeat("é", 20)

func appendBudgetJournal(t *testing.T, store *Store, sessionID uuid.UUID) {
	t.Helper()
	admitted := entry(1)
	admitted.Event.Observation = &eventpb.Event_CommandAdmitted{CommandAdmitted: &eventpb.CommandAdmitted{Command: &commandpb.Command{
		CommandId: "input-command", Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: wideText}},
	}}}
	confirmed := confirmedInput(2, "budget-turn")
	confirmed.Event.GetHarnessUserMessageConfirmed().Text = wideText
	reasoningStarted := itemStarted(3, "reasoning-item")
	reasoningStarted.Event.GetItemStarted().Kind = eventpb.ItemKind_ITEM_KIND_REASONING
	reasoning := itemCompleted(4, "reasoning-item")
	reasoning.Event.GetItemCompleted().Outcome = &eventpb.ItemCompleted_Text{Text: wideText}
	toolStarted := itemStarted(5, "tool-item")
	toolStarted.Event.GetItemStarted().Kind = eventpb.ItemKind_ITEM_KIND_TOOL_CALL
	unstarted := itemCompleted(8, "unstarted-item")
	unstarted.Event.GetItemCompleted().Outcome = &eventpb.ItemCompleted_Text{Text: wideText}
	appendEntries(t, store, sessionID,
		admitted, confirmed, reasoningStarted, reasoning, toolStarted,
		toolEntry(6, &eventpb.ToolArguments{ItemId: "tool-item", ArgumentsJson: wideText}),
		toolEntry(7, &eventpb.ToolResult{Output: wideText}),
		// No ItemStarted names this item, so it has no kind.
		unstarted,
	)
}

var budgetView = &historypb.ViewFilter{Bodies: []*historypb.BodyBudget{
	{Field: historypb.BodyField_BODY_FIELD_TEXT, ItemKinds: []eventpb.ItemKind{eventpb.ItemKind_ITEM_KIND_REASONING}, MaxBytes: 10, PrefixBytes: 5},
	// Every other text, including an item of no known kind, comes whole up to 1 KiB.
	{Field: historypb.BodyField_BODY_FIELD_TEXT, MaxBytes: 1024, PrefixBytes: 1},
	{Field: historypb.BodyField_BODY_FIELD_TOOL_OUTPUT},
	{Field: historypb.BodyField_BODY_FIELD_INPUT, MaxBytes: 8, PrefixBytes: 8},
}}

func budgetCut(cursor uint64, field historypb.BodyField, kept uint64) *historypb.BodyCut {
	return &historypb.BodyCut{Cursor: cursor, Field: field, FullBytes: uint64(len(wideText)), KeptBytes: kept}
}

func assertCuts(t *testing.T, name string, got []*historypb.BodyCut, want ...*historypb.BodyCut) {
	t.Helper()
	gotList := &historypb.ReadSessionEventsResponse{Cuts: got}
	wantList := &historypb.ReadSessionEventsResponse{Cuts: want}
	if !proto.Equal(gotList, wantList) {
		t.Errorf("%s cuts:\n%s\nwant:\n%s", name, prototext.Format(gotList), prototext.Format(wantList))
	}
}

func TestBudgetsCutBodiesByFieldAndItemKind(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendBudgetJournal(t, store, sessionID)
	page, err := store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{Limit: 100, View: budgetView})
	if err != nil {
		t.Fatal(err)
	}
	// The odd prefix backs off to the character boundary at 4 bytes.
	assertCuts(t, "page", page.GetCuts(),
		budgetCut(1, historypb.BodyField_BODY_FIELD_INPUT, 8), budgetCut(2, historypb.BodyField_BODY_FIELD_INPUT, 8),
		budgetCut(4, historypb.BodyField_BODY_FIELD_TEXT, 4), budgetCut(7, historypb.BodyField_BODY_FIELD_TOOL_OUTPUT, 0))
	byCursor := map[uint64]*eventlogpb.EventEntry{}
	for _, entry := range page.GetEntries() {
		byCursor[entry.GetCursor()] = entry
	}
	for cursor, want := range map[uint64]string{1: "éééé", 2: "éééé", 4: "éé", 6: wideText, 7: "", 8: wideText} {
		if body, _ := entryBody(byCursor[cursor]); *body.text != want {
			t.Errorf("cursor %d body %q, want %q", cursor, *body.text, want)
		}
	}

	// Without the ItemStarted in the page, the item's kind comes from reading back.
	completed := []historypb.EventKind{historypb.EventKind_EVENT_KIND_ITEM_COMPLETED}
	page, err = store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
		Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: 3}, Limit: 100, Kinds: completed, View: budgetView,
	})
	if err != nil {
		t.Fatal(err)
	}
	assertCuts(t, "completions", page.GetCuts(),
		budgetCut(4, historypb.BodyField_BODY_FIELD_TEXT, 4), budgetCut(7, historypb.BodyField_BODY_FIELD_TOOL_OUTPUT, 0))

	follow, err := store.ReadFollowEntries(t.Context(), sessionID, 3, completed, true, NewFollowView(budgetView, 3, false))
	if err != nil {
		t.Fatal(err)
	}
	assertCuts(t, "follow", follow.Cuts,
		budgetCut(4, historypb.BodyField_BODY_FIELD_TEXT, 4), budgetCut(7, historypb.BodyField_BODY_FIELD_TOOL_OUTPUT, 0))
}

func TestBudgetsRejectMalformedViews(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entry(1))
	tooMany := make([]*historypb.BodyBudget, BodyBudgetsLimit+1)
	for i := range tooMany {
		tooMany[i] = &historypb.BodyBudget{Field: historypb.BodyField_BODY_FIELD_TEXT}
	}
	tooManyItems := make([]*historypb.FollowedItem, FollowedItemsLimit+1)
	for i := range tooManyItems {
		tooManyItems[i] = &historypb.FollowedItem{ItemId: fmt.Sprintf("followed-item-%d", i)}
	}
	for name, view := range map[string]*historypb.ViewFilter{
		"too many budgets":    {Bodies: tooMany},
		"unspecified field":   {Bodies: []*historypb.BodyBudget{{MaxBytes: 1}}},
		"oversized budget":    {Bodies: []*historypb.BodyBudget{{Field: historypb.BodyField_BODY_FIELD_TEXT, MaxBytes: BodyBudgetMaxBytes + 1}}},
		"prefix past maximum": {Bodies: []*historypb.BodyBudget{{Field: historypb.BodyField_BODY_FIELD_TEXT, MaxBytes: 1, PrefixBytes: 2}}},
		"too many items":      {FollowItems: tooManyItems},
		"empty item ID":       {FollowItems: []*historypb.FollowedItem{{}}},
		"repeated item":       {FollowItems: []*historypb.FollowedItem{{ItemId: "followed-item"}, {ItemId: "followed-item"}}},
	} {
		_, err := store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{Limit: 1, View: view})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%s: page read %v", name, err)
		}
		_, err = store.ResolveFollowStart(t.Context(), sessionID, &historypb.FollowSessionRequest{
			Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, View: view,
		})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("%s: follow start %v", name, err)
		}
	}
}

func reasoningStarted(cursor uint64, itemID string) *eventlogpb.EventEntry {
	started := itemStarted(cursor, itemID)
	started.Event.GetItemStarted().Kind = eventpb.ItemKind_ITEM_KIND_REASONING
	return started
}

// deltaJournal streams a reasoning item across three turns, a tool's output, and an item whose deltas reach its
// budget exactly. Read with deltaView, the reasoning crosses its 5 bytes at 8 and the boundary item at 13.
var deltaJournal = []func() *eventlogpb.EventEntry{
	func() *eventlogpb.EventEntry { return turnStarted(1, "turn-a") },
	func() *eventlogpb.EventEntry { return reasoningStarted(2, "reasoning-item") },
	func() *eventlogpb.EventEntry { return textDelta(3, "reasoning-item", "éa") },
	func() *eventlogpb.EventEntry { return itemStarted(4, "tool-item") },
	func() *eventlogpb.EventEntry {
		return toolEntry(5, &eventpb.ToolOutputDelta{ItemId: "tool-item", Text: "out"})
	},
	func() *eventlogpb.EventEntry {
		return toolEntry(6, &eventpb.ToolOutputDelta{ItemId: "tool-item", Text: "put"})
	},
	func() *eventlogpb.EventEntry { return turnStarted(7, "turn-b") },
	func() *eventlogpb.EventEntry { return textDelta(8, "reasoning-item", "éb") },
	func() *eventlogpb.EventEntry { return turnStarted(9, "turn-c") },
	func() *eventlogpb.EventEntry { return textDelta(10, "reasoning-item", "éc") },
	func() *eventlogpb.EventEntry { return reasoningStarted(11, "boundary-item") },
	func() *eventlogpb.EventEntry { return textDelta(12, "boundary-item", "abcde") },
	func() *eventlogpb.EventEntry { return textDelta(13, "boundary-item", "f") },
	func() *eventlogpb.EventEntry { return textDelta(14, "boundary-item", "g") },
}

var deltaView = &historypb.ViewFilter{Bodies: []*historypb.BodyBudget{
	{Field: historypb.BodyField_BODY_FIELD_TEXT, ItemKinds: []eventpb.ItemKind{eventpb.ItemKind_ITEM_KIND_REASONING}, MaxBytes: 5, PrefixBytes: 5},
	{Field: historypb.BodyField_BODY_FIELD_TOOL_OUTPUT},
}}

func deltaCut(cursor uint64, field historypb.BodyField, full, kept uint64) *historypb.BodyCut {
	return &historypb.BodyCut{Cursor: cursor, Field: field, FullBytes: full, KeptBytes: kept}
}

var (
	outputCut    = deltaCut(5, historypb.BodyField_BODY_FIELD_TOOL_OUTPUT, 3, 0)
	reasoningCut = deltaCut(8, historypb.BodyField_BODY_FIELD_TEXT, 3, 2)
	boundaryCut  = deltaCut(13, historypb.BodyField_BODY_FIELD_TEXT, 1, 0)
)

func assertDeltaPage(t *testing.T, name string, entries []*eventlogpb.EventEntry, cuts []*historypb.BodyCut, want []uint64, wantCuts ...*historypb.BodyCut) {
	t.Helper()
	if got := cursors(&historypb.ReadSessionEventsResponse{Entries: entries}); !slices.Equal(got, want) {
		t.Errorf("%s entries %v, want %v", name, got, want)
	}
	assertCuts(t, name, cuts, wantCuts...)
}

func TestBudgetsStopDeltasPastPrefixCountedFromItemStart(t *testing.T) {
	for name, options := range map[string]Options{"singleton rows": {FollowLimits: testFollowLimits}, "packed blocks": {FollowLimits: testFollowLimits, EventPackers: historytesting.EventPackers(t, 2)}} {
		t.Run(name, func(t *testing.T) {
			store := NewStore(testDB(t), options)
			sessionID := opened(t, store)
			// A stream opened before the journal's end keeps its counts for later pages.
			stream := NewFollowView(deltaView, 0, false)
			for _, journal := range deltaJournal[:8] {
				appendEntries(t, store, sessionID, journal())
			}
			first, err := store.ReadFollowEntries(t.Context(), sessionID, 0, nil, true, stream)
			if err != nil {
				t.Fatal(err)
			}
			assertDeltaPage(t, "first follow page", first.Entries, first.Cuts, []uint64{1, 2, 3, 4, 5, 7, 8}, outputCut, reasoningCut)
			for _, journal := range deltaJournal[8:] {
				appendEntries(t, store, sessionID, journal())
			}
			later, err := store.ReadFollowEntries(t.Context(), sessionID, first.ThroughCursor, nil, true, stream)
			if err != nil {
				t.Fatal(err)
			}
			assertDeltaPage(t, "later follow page", later.Entries, later.Cuts, []uint64{9, 11, 12, 13}, boundaryCut)
			// A stream opened mid-item counts the item's earlier deltas.
			opened, err := store.ReadFollowEntries(t.Context(), sessionID, 8, nil, true, NewFollowView(deltaView, 8, false))
			if err != nil {
				t.Fatal(err)
			}
			assertDeltaPage(t, "follow opened mid-item", opened.Entries, opened.Cuts, []uint64{9, 11, 12, 13}, boundaryCut)

			for _, test := range []struct {
				name     string
				request  *historypb.ReadSessionEventsRequest
				want     []uint64
				wantCuts []*historypb.BodyCut
			}{
				{"whole journal", &historypb.ReadSessionEventsRequest{View: deltaView}, []uint64{1, 2, 3, 4, 5, 7, 8, 9, 11, 12, 13}, []*historypb.BodyCut{outputCut, reasoningCut, boundaryCut}},
				// The reasoning's delta in the unselected turn still counts.
				{"turns around a gap", &historypb.ReadSessionEventsRequest{
					Select: &historypb.ReadSessionEventsRequest_Turns{Turns: &historypb.TurnIds{TurnIds: []string{"turn-a", "turn-c"}}}, View: deltaView,
				}, []uint64{1, 2, 3, 4, 5, 9, 11, 12, 13}, []*historypb.BodyCut{outputCut, boundaryCut}},
				// Followed items come whole.
				{"followed items", &historypb.ReadSessionEventsRequest{View: &historypb.ViewFilter{
					Bodies:      deltaView.GetBodies(),
					FollowItems: []*historypb.FollowedItem{{ItemId: "reasoning-item"}, {ItemId: "boundary-item"}},
				}}, []uint64{1, 2, 3, 4, 5, 7, 8, 9, 10, 11, 12, 13, 14}, []*historypb.BodyCut{outputCut}},
			} {
				test.request.Limit = 100
				page, err := store.ReadSelectedPage(t.Context(), sessionID, test.request)
				if err != nil {
					t.Fatalf("%s: %v", test.name, err)
				}
				assertDeltaPage(t, test.name, page.GetEntries(), page.GetCuts(), test.want, test.wantCuts...)
			}
			// Dropped deltas don't count toward a limit.
			page, err := store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
				Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: 8}, Limit: 3, View: deltaView,
			})
			if err != nil {
				t.Fatal(err)
			}
			assertDeltaPage(t, "limited page", page.GetEntries(), page.GetCuts(), []uint64{9, 11, 12})
		})
	}
}
