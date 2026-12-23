package storage

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
)

// Repetitive text lets small blocks compress below their rows, so packing keeps them.
var compressible = strings.Repeat("compressible-", 40)

func turnStarted(cursor uint64, turnID string) *eventlogpb.EventEntry {
	started := entry(cursor)
	started.Event.Observation = &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: turnID, Model: compressible}}
	return started
}

func turnCompleted(cursor uint64, turnID string, status eventpb.TurnStatus) *eventlogpb.EventEntry {
	completed := entry(cursor)
	completed.Event.Observation = &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{TurnId: turnID, Status: status, Error: compressible}}
	return completed
}

func listTurns(t *testing.T, store *Store, sessionID uuid.UUID, limit int, before string) *historypb.ListSessionTurnsResponse {
	t.Helper()
	response, err := store.ListTurns(t.Context(), sessionID, limit, before)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func counts(pairs ...any) []*historypb.KindCount {
	var result []*historypb.KindCount
	for i := 0; i < len(pairs); i += 2 {
		result = append(result, &historypb.KindCount{Kind: pairs[i].(historypb.EventKind), Count: uint64(pairs[i+1].(int))})
	}
	return result
}

func turnIDs(response *historypb.ListSessionTurnsResponse) []string {
	var ids []string
	for _, turn := range response.GetTurns() {
		ids = append(ids, turn.GetTurnId())
	}
	return ids
}

func TestListTurnsReportsCompletionsAndCountsNewestFirst(t *testing.T) {
	const (
		started   = historypb.EventKind_EVENT_KIND_TURN_STARTED
		completed = historypb.EventKind_EVENT_KIND_TURN_COMPLETED
		native    = historypb.EventKind_EVENT_KIND_NATIVE
	)
	for name, options := range map[string]Options{"singleton rows": {}, "packed blocks": {EventPackers: historytesting.EventPackers(t, 2)}} {
		t.Run(name, func(t *testing.T) {
			store := NewStore(testDB(t), options)
			sessionID := opened(t, store)
			for _, journal := range []*eventlogpb.EventEntry{
				turnStarted(1, "completed-turn"), nativeEntry(2, compressible), nativeEntry(3, compressible),
				turnCompleted(4, "completed-turn", eventpb.TurnStatus_TURN_STATUS_COMPLETED),
				nativeEntry(5, compressible),
				turnStarted(6, "interrupted-turn"),
				turnCompleted(7, "interrupted-turn", eventpb.TurnStatus_TURN_STATUS_INTERRUPTED),
				// Never completed: it ends where the next turn starts.
				turnStarted(8, "abandoned-turn"), nativeEntry(9, compressible),
				turnStarted(10, "running-turn"), nativeEntry(11, compressible), nativeEntry(12, compressible),
			} {
				// One entry per commit, as a live journal arrives, so earlier rows join blocks.
				appendEntries(t, store, sessionID, journal)
			}
			if name == "packed blocks" {
				if raw, blocks := packedRows(t, store, sessionID); blocks < 4 || raw > 4 {
					t.Fatalf("%d rows and %d blocks: too little was packed", raw, blocks)
				}
			}
			want := &historypb.ListSessionTurnsResponse{ThroughCursor: 12, Turns: []*historypb.SessionTurn{
				{TurnId: "running-turn", FirstCursor: 10, Counts: counts(started, 1, native, 2)},
				{TurnId: "abandoned-turn", FirstCursor: 8, Counts: counts(started, 1, native, 1)},
				{
					TurnId: "interrupted-turn", FirstCursor: 6, CompletedCursor: proto.Uint64(7),
					Status: eventpb.TurnStatus_TURN_STATUS_INTERRUPTED, Counts: counts(started, 1, completed, 1),
				},
				{
					TurnId: "completed-turn", FirstCursor: 1, CompletedCursor: proto.Uint64(4),
					Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED, Counts: counts(started, 1, completed, 1, native, 2),
				},
			}}
			if got := listTurns(t, store, sessionID, 10, ""); !proto.Equal(got, want) {
				t.Fatalf("turns:\n%s\nwant:\n%s", prototext.Format(got), prototext.Format(want))
			}
			if got := turnIDs(listTurns(t, store, sessionID, 2, "")); !slices.Equal(got, []string{"running-turn", "abandoned-turn"}) {
				t.Fatalf("first page %v", got)
			}
			second := listTurns(t, store, sessionID, 2, "abandoned-turn")
			if wantSecond := (&historypb.ListSessionTurnsResponse{ThroughCursor: 12, Turns: want.Turns[2:]}); !proto.Equal(second, wantSecond) {
				t.Fatalf("second page:\n%s\nwant:\n%s", prototext.Format(second), prototext.Format(wantSecond))
			}
			if page := listTurns(t, store, sessionID, 2, "completed-turn"); len(page.GetTurns()) != 0 || page.GetThroughCursor() != 12 {
				t.Fatalf("page past the oldest turn: %v", page)
			}
		})
	}
}

func TestListTurnsPagesBackThroughManyTurns(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	var batch []*eventlogpb.EventEntry
	for turn := range 300 {
		id := fmt.Sprintf("turn-%d", turn)
		batch = append(batch, turnStarted(uint64(2*turn+1), id), turnCompleted(uint64(2*turn+2), id, eventpb.TurnStatus_TURN_STATUS_COMPLETED))
	}
	appendEntries(t, store, sessionID, batch...)
	page := listTurns(t, store, sessionID, 3, "turn-10")
	if got := turnIDs(page); !slices.Equal(got, []string{"turn-9", "turn-8", "turn-7"}) {
		t.Fatalf("turns %v", got)
	}
	for _, turn := range page.GetTurns() {
		if turn.GetCompletedCursor() != turn.GetFirstCursor()+1 {
			t.Fatalf("turn %s completed at %d", turn.GetTurnId(), turn.GetCompletedCursor())
		}
	}
	if newest := listTurns(t, store, sessionID, SessionTurnsLimit, ""); len(newest.GetTurns()) != SessionTurnsLimit || newest.GetTurns()[0].GetTurnId() != "turn-299" {
		t.Fatalf("newest page: %v", turnIDs(newest))
	}
}

func TestListTurnsRejectsBadLimitsAndUnknownTurnsAndSessions(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, turnStarted(1, "known-turn"))
	for _, limit := range []int{0, SessionTurnsLimit + 1} {
		_, err := store.ListTurns(t.Context(), sessionID, limit, "")
		assertError(t, err, ErrInvalidArgument)
	}
	_, err := store.ListTurns(t.Context(), sessionID, 1, "unknown-turn")
	assertError(t, err, ErrNotFound)
	_, err = store.ListTurns(t.Context(), uuid.New(), 1, "")
	assertError(t, err, ErrNotFound)
}
