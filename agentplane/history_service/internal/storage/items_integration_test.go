package storage

import (
	"fmt"
	"slices"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

func itemEntry(cursor uint64, event *eventpb.Event) *eventlogpb.EventEntry {
	item := entry(cursor)
	item.Event.Observation = event.Observation
	return item
}

func itemStarted(cursor uint64, itemID string) *eventlogpb.EventEntry {
	return itemEntry(cursor, &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: itemID, ToolName: compressible}}})
}

func itemText(cursor uint64, itemID string) *eventlogpb.EventEntry {
	return itemEntry(cursor, &eventpb.Event{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{ItemId: itemID, Text: compressible}}})
}

func itemCompleted(cursor uint64, itemID string) *eventlogpb.EventEntry {
	return itemEntry(cursor, &eventpb.Event{Observation: &eventpb.Event_ItemCompleted{ItemCompleted: &eventpb.ItemCompleted{
		ItemId: itemID, Outcome: &eventpb.ItemCompleted_Text{Text: compressible},
	}}})
}

func reconciled(cursor uint64, itemIDs ...string) *eventlogpb.EventEntry {
	var items []*eventpb.ItemRecovery
	for _, id := range itemIDs {
		items = append(items, &eventpb.ItemRecovery{ItemId: id, Reason: compressible})
	}
	return itemEntry(cursor, &eventpb.Event{Observation: &eventpb.Event_ConversationReconciled{ConversationReconciled: &eventpb.ConversationReconciled{Items: items}}})
}

func readItems(t *testing.T, store *Store, sessionID uuid.UUID, limit int, after uint64, kinds []historypb.EventKind, ids ...string) (*historypb.ReadSessionEventsResponse, error) {
	t.Helper()
	return store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
		Select: &historypb.ReadSessionEventsRequest_Items{Items: &historypb.ItemIds{ItemIds: ids, AfterCursor: after}},
		Limit:  uint32(limit), Kinds: kinds,
	})
}

func TestItemReadsTakeEachItemsEntriesAndLaterReconciliations(t *testing.T) {
	completedKind := []historypb.EventKind{historypb.EventKind_EVENT_KIND_ITEM_COMPLETED}
	reconciledKind := []historypb.EventKind{historypb.EventKind_EVENT_KIND_CONVERSATION_RECONCILED}
	nativeKind := []historypb.EventKind{historypb.EventKind_EVENT_KIND_NATIVE}
	for name, options := range map[string]Options{"singleton rows": {FollowLimits: testFollowLimits}, "packed blocks": {FollowLimits: testFollowLimits, EventPackers: historytesting.EventPackers(t, 2)}} {
		t.Run(name, func(t *testing.T) {
			store := NewStore(testDB(t), options)
			sessionID := opened(t, store)
			for _, journal := range []*eventlogpb.EventEntry{
				turnStarted(1, "item-turn"),
				// Two items stream at once.
				itemStarted(2, "first-item"), itemStarted(3, "second-item"),
				itemText(4, "first-item"), itemText(5, "second-item"), itemText(6, "first-item"),
				itemCompleted(7, "first-item"),
				nativeEntry(8, compressible), itemText(9, "second-item"), itemCompleted(10, "second-item"),
				itemStarted(11, "running-item"), itemText(12, "running-item"),
				reconciled(13, "first-item"),
				itemText(14, "running-item"),
			} {
				appendEntries(t, store, sessionID, journal)
			}
			for _, test := range []struct {
				ids   []string
				limit int
				after uint64
				kinds []historypb.EventKind
				want  []uint64
			}{
				{[]string{"first-item"}, 100, 0, nil, []uint64{2, 4, 6, 7, 13}},
				{[]string{"second-item"}, 100, 0, nil, []uint64{3, 5, 9, 10}},
				{[]string{"running-item", "first-item"}, 100, 0, nil, []uint64{2, 4, 6, 7, 11, 12, 13, 14}},
				{[]string{"first-item"}, 2, 0, nil, []uint64{2, 4}},
				// A cut page continues after its last entry.
				{[]string{"first-item"}, 2, 4, nil, []uint64{6, 7}},
				{[]string{"first-item"}, 2, 7, nil, []uint64{13}},
				{[]string{"first-item", "second-item"}, 100, 0, completedKind, []uint64{7, 10}},
				{[]string{"first-item"}, 100, 0, reconciledKind, []uint64{13}},
				{[]string{"first-item"}, 100, 0, nativeKind, nil},
			} {
				page, err := readItems(t, store, sessionID, test.limit, test.after, test.kinds, test.ids...)
				if err != nil || !slices.Equal(cursors(page), test.want) || page.GetLastCursor() != 14 {
					t.Errorf("items %v limit %d after %d kinds %v: %v, %v, want %v", test.ids, test.limit, test.after, test.kinds, page, err, test.want)
				}
			}
		})
	}
}

func TestItemReadsReportTheirItemsSettlements(t *testing.T) {
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, SettleDeltas: true})
	sessionID := opened(t, store)
	span := textSpan("Hel", "lo").Entries
	appendEntries(t, store, sessionID, span...)
	page, err := readItems(t, store, sessionID, 100, 0, nil, "msg_test#0")
	if err != nil || !slices.Equal(cursors(page), []uint64{2, uint64(len(span))}) || len(page.GetSettlements()) != 1 {
		t.Fatalf("settled item: %v, %v", page, err)
	}
}

func TestItemReadsRejectUnknownItemsAndBadSelections(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, itemStarted(1, "only-item"))
	_, err := readItems(t, store, sessionID, 10, 0, nil, "only-item", "missing-item")
	assertError(t, err, ErrNotFound)
	tooMany := make([]string, SelectedItemsLimit+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("item-%d", i)
	}
	for _, ids := range [][]string{nil, tooMany, {""}} {
		_, err := readItems(t, store, sessionID, 10, 0, nil, ids...)
		assertError(t, err, ErrInvalidArgument)
	}
	_, err = readItems(t, store, sessionID, 10, 2, nil, "only-item")
	assertError(t, err, ErrInvalidArgument)
}
