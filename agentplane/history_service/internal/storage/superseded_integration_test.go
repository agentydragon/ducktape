package storage

import (
	"slices"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

func toolEntry(cursor uint64, observation any) *eventlogpb.EventEntry {
	tool := entry(cursor)
	switch observation := observation.(type) {
	case *eventpb.ToolArgumentsDelta:
		tool.Event.Observation = &eventpb.Event_ToolArgumentsDelta{ToolArgumentsDelta: observation}
	case *eventpb.ToolArguments:
		tool.Event.Observation = &eventpb.Event_ToolArguments{ToolArguments: observation}
	case *eventpb.ToolOutputDelta:
		tool.Event.Observation = &eventpb.Event_ToolOutputDelta{ToolOutputDelta: observation}
	case *eventpb.ToolResult:
		tool.Event.Observation = &eventpb.Event_ItemCompleted{ItemCompleted: &eventpb.ItemCompleted{ItemId: "tool-item", Outcome: &eventpb.ItemCompleted_Tool{Tool: observation}}}
	}
	return tool
}

// supersededJournal holds a completed text item, a tool call whose arguments and output complete, and a running
// text item. Its superseded deltas are 2, 3, 6 and 8.
func supersededJournal(t *testing.T, store *Store) uuid.UUID {
	t.Helper()
	sessionID := opened(t, store)
	for _, journal := range []*eventlogpb.EventEntry{
		itemStarted(1, "text-item"), itemText(2, "text-item"), itemText(3, "text-item"), itemCompleted(4, "text-item"),
		itemStarted(5, "tool-item"),
		toolEntry(6, &eventpb.ToolArgumentsDelta{ItemId: "tool-item", PartialJson: compressible}),
		toolEntry(7, &eventpb.ToolArguments{ItemId: "tool-item", ArgumentsJson: compressible}),
		toolEntry(8, &eventpb.ToolOutputDelta{ItemId: "tool-item", Text: compressible}),
		itemStarted(9, "running-item"), itemText(10, "running-item"),
		toolEntry(11, &eventpb.ToolResult{Output: compressible}),
		itemText(12, "running-item"),
	} {
		appendEntries(t, store, sessionID, journal)
	}
	return sessionID
}

func TestReadsSkipDeltasTheirReadCoversCompletionsOf(t *testing.T) {
	text := []historypb.EventKind{historypb.EventKind_EVENT_KIND_TEXT_DELTA}
	skip := &historypb.ViewFilter{SkipSupersededDeltas: true}
	for name, options := range map[string]Options{"singleton rows": {FollowLimits: testFollowLimits}, "packed blocks": {FollowLimits: testFollowLimits, EventPackers: historytesting.EventPackers(t, 2)}} {
		t.Run(name, func(t *testing.T) {
			store := NewStore(testDB(t), options)
			sessionID := supersededJournal(t, store)
			after := func(cursor uint64) *historypb.ReadSessionEventsRequest {
				return &historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: cursor}}
			}
			before := func(cursor uint64) *historypb.ReadSessionEventsRequest {
				return &historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_BeforeCursor{BeforeCursor: cursor}}
			}
			for _, test := range []struct {
				name    string
				request *historypb.ReadSessionEventsRequest
				limit   int
				kinds   []historypb.EventKind
				want    []uint64
			}{
				{"whole journal", after(0), 100, nil, []uint64{1, 4, 5, 7, 9, 10, 11, 12}},
				{"first page", after(0), 3, nil, []uint64{1, 4, 5}},
				{"next page", after(5), 3, nil, []uint64{7, 9, 10}},
				{"deltas only", after(0), 100, text, []uint64{10, 12}},
				{"tail", before(13), 3, nil, []uint64{10, 11, 12}},
				{"longer tail", before(13), 5, nil, []uint64{7, 9, 10, 11, 12}},
				{"tail deltas only", before(13), 10, text, []uint64{10, 12}},
				// The completion at 4 is past this window, so its deltas stay.
				{"before a completion", before(4), 10, nil, []uint64{1, 2, 3}},
				{"one item", &historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_Items{
					Items: &historypb.ItemIds{ItemIds: []string{"tool-item"}},
				}}, 100, nil, []uint64{5, 7, 11}},
			} {
				test.request.Limit, test.request.Kinds, test.request.View = uint32(test.limit), test.kinds, skip
				page, err := store.ReadSelectedPage(t.Context(), sessionID, test.request)
				if err != nil || !slices.Equal(cursors(page), test.want) {
					t.Errorf("%s: %v, %v, want %v", test.name, cursors(page), err, test.want)
				}
			}
			for _, test := range []struct {
				kinds []historypb.EventKind
				want  []uint64
			}{{nil, []uint64{1, 4, 5, 7, 9, 10, 11, 12}}, {text, []uint64{10, 12}}} {
				page, err := store.ReadFollowEntries(t.Context(), sessionID, 0, test.kinds, true, NewFollowView(skip, 0, false))
				if err != nil || !slices.Equal(cursors(&historypb.ReadSessionEventsResponse{Entries: page.Entries}), test.want) || page.ThroughCursor != 12 {
					t.Errorf("follow kinds %v: %v through %d, %v, want %v", test.kinds, page.Entries, page.ThroughCursor, err, test.want)
				}
			}
		})
	}
}
