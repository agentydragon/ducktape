package rpc

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func frames(sent ...*operator_action_servicepb.WatchActionBoxesResponse) []*operator_action_servicepb.WatchActionBoxesResponse {
	return sent
}

func testBox(group, caller, callerUID, template string) *operator_action_servicepb.ActionBox {
	return &operator_action_servicepb.ActionBox{
		Key: &operator_action_servicepb.ActionBoxKey{
			Group: group, Caller: &identitypb.Identity{Name: caller, Uid: callerUID}, Name: "test-box",
		},
		Template: template,
	}
}

func held(boxes ...*operator_action_servicepb.ActionBox) map[boxKey]*operator_action_servicepb.ActionBox {
	byKey := map[boxKey]*operator_action_servicepb.ActionBox{}
	for _, box := range boxes {
		byKey[boxKey{group: box.GetKey().GetGroup(), callerUID: box.GetKey().GetCaller().GetUid(), name: box.GetKey().GetName()}] = box
	}
	return byKey
}

func upsert(box *operator_action_servicepb.ActionBox) *operator_action_servicepb.WatchActionBoxesResponse {
	return &operator_action_servicepb.WatchActionBoxesResponse{Frame: &operator_action_servicepb.WatchActionBoxesResponse_Upsert{Upsert: box}}
}

func removed(box *operator_action_servicepb.ActionBox) *operator_action_servicepb.WatchActionBoxesResponse {
	return &operator_action_servicepb.WatchActionBoxesResponse{Frame: &operator_action_servicepb.WatchActionBoxesResponse_Removed{Removed: box.GetKey()}}
}

// The opening is every box, by group, caller and name, then caught_up; after it, only what changed. A box of a
// successor incarnation under the same name is another box.
func TestBoxFramesSendTheBoxesThenWhatChanged(t *testing.T) {
	caughtUp := &operator_action_servicepb.WatchActionBoxesResponse{
		Frame: &operator_action_servicepb.WatchActionBoxesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}},
	}
	first := testBox("test-group-a", "test-caller-b", "test-uid-1", "test-template")
	second := testBox("test-group-a", "test-caller-a", "test-uid-2", "test-template")
	third := testBox("test-group-b", "test-caller-a", "test-uid-2", "test-template")
	changed := testBox("test-group-b", "test-caller-a", "test-uid-2", "test-changed-template")
	successor := testBox("test-group-a", "test-caller-b", "test-uid-3", "test-template")
	for _, step := range []struct {
		name           string
		shown, current map[boxKey]*operator_action_servicepb.ActionBox
		want           []*operator_action_servicepb.WatchActionBoxesResponse
	}{
		{"an empty opening", nil, held(), frames(caughtUp)},
		{"an opening", nil, held(first, second, third), frames(upsert(second), upsert(first), upsert(third), caughtUp)},
		{"no change", held(first, second), held(first, second), nil},
		{
			"a change, a successor and a removal", held(first, second, third), held(second, changed, successor),
			frames(upsert(successor), upsert(changed), removed(first)),
		},
	} {
		got := boxFrames(step.shown, step.current)
		if len(got) != len(step.want) {
			t.Errorf("%s: frames = %v; want %v", step.name, got, step.want)
			continue
		}
		for n := range got {
			if !proto.Equal(got[n], step.want[n]) {
				t.Errorf("%s: frame %d = %v; want %v", step.name, n, got[n], step.want[n])
			}
		}
	}
}
