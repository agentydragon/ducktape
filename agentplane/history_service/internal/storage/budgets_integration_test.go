package storage

import (
	"errors"
	"strings"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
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

	follow, err := store.ReadFollowEntries(t.Context(), sessionID, 3, completed, true, budgetView)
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
	for name, budgets := range map[string][]*historypb.BodyBudget{
		"too many budgets":    tooMany,
		"unspecified field":   {{MaxBytes: 1}},
		"oversized budget":    {{Field: historypb.BodyField_BODY_FIELD_TEXT, MaxBytes: BodyBudgetMaxBytes + 1}},
		"prefix past maximum": {{Field: historypb.BodyField_BODY_FIELD_TEXT, MaxBytes: 1, PrefixBytes: 2}},
	} {
		view := &historypb.ViewFilter{Bodies: budgets}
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
