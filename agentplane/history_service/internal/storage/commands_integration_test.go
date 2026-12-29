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

func readCommands(t *testing.T, store *Store, sessionID uuid.UUID, limit int, after uint64, kinds []historypb.EventKind, ids ...string) (*historypb.ReadSessionEventsResponse, error) {
	t.Helper()
	return store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
		Select: &historypb.ReadSessionEventsRequest_Commands{Commands: &historypb.CommandIds{CommandIds: ids, AfterCursor: after}},
		Limit:  uint32(limit), Kinds: kinds,
	})
}

func TestCommandReadsTakeEachCommandsAdmissionAndSettlingEntries(t *testing.T) {
	failedKind := []historypb.EventKind{historypb.EventKind_EVENT_KIND_COMMAND_FAILED}
	nativeKind := []historypb.EventKind{historypb.EventKind_EVENT_KIND_NATIVE}
	for name, options := range map[string]Options{"singleton rows": {FollowLimits: testFollowLimits}, "packed blocks": {FollowLimits: testFollowLimits, EventPackers: historytesting.EventPackers(t, 2)}} {
		t.Run(name, func(t *testing.T) {
			store := NewStore(testDB(t), options)
			sessionID := opened(t, store)
			confirmed := confirmedInput(2, "command-turn")
			confirmed.Event.GetHarnessUserMessageConfirmed().OriginCommandIds = []string{"input-command"}
			interrupted := turnCompleted(6, "command-turn", eventpb.TurnStatus_TURN_STATUS_INTERRUPTED)
			interrupted.Event.GetTurnCompleted().InterruptedByCommandId = "interrupt-command"
			for _, journal := range []*eventlogpb.EventEntry{
				admitted(1, "input-command", "first input"), confirmed, turnStarted(3, "command-turn"),
				admitted(4, "interrupt-command", ""), itemStarted(5, "command-item"), interrupted,
				admitted(7, "refused-command", "second input"), commandFailed(8, "refused-command"),
				// A failure after confirmation is evidence about a command already settled.
				commandFailed(9, "input-command"),
				nativeEntry(10, compressible),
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
				{[]string{"input-command"}, 100, 0, nil, []uint64{1, 2, 9}},
				{[]string{"interrupt-command"}, 100, 0, nil, []uint64{4, 6}},
				{[]string{"interrupt-command", "input-command"}, 100, 0, nil, []uint64{1, 2, 4, 6, 9}},
				// A cut page continues after its last entry.
				{[]string{"input-command"}, 2, 0, nil, []uint64{1, 2}},
				{[]string{"input-command"}, 2, 2, nil, []uint64{9}},
				// A queued command has no admission yet.
				{[]string{"queued-command"}, 100, 0, nil, nil},
				{[]string{"queued-command", "refused-command"}, 100, 0, nil, []uint64{7, 8}},
				{[]string{"input-command", "refused-command"}, 100, 0, failedKind, []uint64{8, 9}},
				{[]string{"input-command"}, 100, 0, nativeKind, nil},
			} {
				page, err := readCommands(t, store, sessionID, test.limit, test.after, test.kinds, test.ids...)
				if err != nil || !slices.Equal(cursors(page), test.want) || page.GetLastCursor() != 10 {
					t.Errorf("commands %v limit %d after %d kinds %v: %v, %v, want %v", test.ids, test.limit, test.after, test.kinds, page, err, test.want)
				}
			}
		})
	}
}

func TestCommandReadsRejectBadSelections(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, admitted(1, "only-command", "input"))
	tooMany := make([]string, SelectedCommandsLimit+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("command-%d", i)
	}
	for _, ids := range [][]string{nil, tooMany, {""}} {
		_, err := readCommands(t, store, sessionID, 10, 0, nil, ids...)
		assertError(t, err, ErrInvalidArgument)
	}
	_, err := readCommands(t, store, sessionID, 10, 2, nil, "only-command")
	assertError(t, err, ErrInvalidArgument)
}
