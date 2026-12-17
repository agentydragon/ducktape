package runtimeproxy

import (
	"io"
	"testing"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestShadowStagesReplacementUntilComplete(t *testing.T) {
	var inventory ShadowInventory
	proxy := &Server{connections: newConnections()}
	chunk := func(uid string) *environmentpb.WatchRuntimeAssignmentsResponse {
		return &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: []*environmentpb.RuntimeAssignment{{EnvironmentUid: uid, Generation: 1}}}}}
	}
	end := &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}}
	follow := func(frames ...*environmentpb.WatchRuntimeAssignmentsResponse) {
		err := inventory.Follow(func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
			if len(frames) == 0 {
				return nil, io.EOF
			}
			frame := frames[0]
			frames = frames[1:]
			return frame, nil
		})
		if err != io.EOF {
			t.Fatalf("Follow: %v", err)
		}
	}
	follow(chunk("old"), end, chunk("partial"))
	if got := proxy.ShadowReport(&inventory); got.Synchronized || len(got.Observations) != 1 || got.Observations[0].EnvironmentUid != "old" {
		t.Fatalf("partial snapshot: %v", got)
	}
	follow(end)
	if got := proxy.ShadowReport(&inventory); len(got.Observations) != 0 {
		t.Fatalf("withdrawal: %v", got)
	}
}
