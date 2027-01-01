package forwarding

import (
	"io"
	"maps"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func testConnection() *Connection {
	return &Connection{
		Destination: Destination{
			Identity: &identitypb.EnvironmentTarget{Namespace: "test", Name: "box", Uid: "uid"},
			PodUID:   "pod", PeerURI: "spiffe://agentplane/test/box/test-peer", Target: "localhost:9090",
		},
		BootID: "boot", Ended: make(chan struct{}),
	}
}

func assignedGateway(c *Connection) *Gateway {
	uid := c.Identity.Uid
	a := &environmentpb.RuntimeAssignment{
		EnvironmentUid: uid, EnvironmentName: c.Identity.Name, IncarnationUid: c.PodUID, ExpectedPeerUri: c.PeerURI,
		Host: "localhost", Port: 9090, AcceptedBootId: c.BootID, Generation: 1, Admission: environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING,
	}
	return NewGatewayProxy(&AssignmentObserver{
		config: AssignmentObserverConfig{LivenessTimeout: 10 * time.Second, AssignmentTimeout: time.Minute}, expires: time.Now().Add(time.Minute),
		assignments: map[string]*environmentpb.RuntimeAssignment{uid: a}, live: map[string]*Connection{uid: c},
	})
}

func TestAssignmentExpiryAndDrain(t *testing.T) {
	live := testConnection()
	observer := assignedGateway(live).observer
	uid := live.Identity.Uid
	assignment := observer.assignments[uid]
	observer.expires = time.Now()
	if _, err := observer.admit(uid, "", true); err == nil || observer.Synchronized() {
		t.Fatal("expired snapshot admitted a call")
	}
	observer.workers = map[string]assignmentWorker{uid: {assignment: assignment}}
	assignment = proto.CloneOf(assignment)
	assignment.Generation++
	assignment.Admission = environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING
	if err := observer.replaceSnapshot(t.Context(), map[string]*environmentpb.RuntimeAssignment{uid: assignment}); err != nil {
		t.Fatal(err)
	}
	if _, err := observer.admit(uid, "", false); err == nil {
		t.Fatal("admitted draining assignment")
	}
	if held, err := observer.admit(uid, assignment.IncarnationUid, true); err != nil || held != live {
		t.Fatalf("lifecycle connection lost while draining: %v", err)
	}
}

func TestAssignmentObserverDoesNotApplyTruncatedSnapshot(t *testing.T) {
	observer := &AssignmentObserver{config: AssignmentObserverConfig{AssignmentTimeout: time.Minute}}
	frames := []*environmentpb.WatchRuntimeAssignmentsResponse{
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Upsert{Upsert: &environmentpb.RuntimeAssignment{EnvironmentUid: "environment-a", Generation: 1}}},
	}
	index := 0
	synced, err := observer.Follow(t.Context(), func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
		if index < len(frames) {
			frame := frames[index]
			index++
			return frame, nil
		}
		return nil, io.EOF
	})
	// A truncated opening must not reset the reconnect backoff either.
	if synced || err != io.EOF {
		t.Fatalf("Follow = synced %t, error %v; want unsynced EOF", synced, err)
	}
	if observer.Synchronized() {
		t.Fatal("truncated opening became visible")
	}
}

func TestRejectStaleSnapshotsAcrossWithdrawal(t *testing.T) {
	o := &AssignmentObserver{config: AssignmentObserverConfig{AssignmentTimeout: time.Minute}}
	snapshot := func(generation uint64, boot string) error {
		return o.replaceSnapshot(t.Context(), map[string]*environmentpb.RuntimeAssignment{"a": {EnvironmentUid: "a", Generation: generation, AcceptedBootId: boot}})
	}
	if err := snapshot(5, "current"); err != nil {
		t.Fatal(err)
	}
	deadline := o.expires
	if snapshot(4, "prior") == nil || snapshot(5, "different") == nil {
		t.Fatal("accepted stale or conflicting assignment")
	}
	if o.expires != deadline || o.assignments["a"].AcceptedBootId != "current" {
		t.Fatal("rejected snapshot changed inventory or freshness")
	}
	if err := o.replaceSnapshot(t.Context(), map[string]*environmentpb.RuntimeAssignment{}); err != nil {
		t.Fatal(err)
	}
	if snapshot(5, "current") == nil {
		t.Fatal("stale snapshot resurrected removed assignment")
	}
	if err := snapshot(6, "successor"); err != nil {
		t.Fatal(err)
	}
}

func TestAssignmentObserverFollowsUpsertsRemovalsAndCheckpoints(t *testing.T) {
	upsert := func(uid string, generation uint64) *environmentpb.WatchRuntimeAssignmentsResponse {
		return &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Upsert{
			Upsert: &environmentpb.RuntimeAssignment{EnvironmentUid: uid, Generation: generation},
		}}
	}
	removed := &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Removed{
		Removed: &environmentpb.RuntimeAssignmentRemoval{EnvironmentUid: "environment-b"},
	}}
	caughtUp := &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}
	frames := []*environmentpb.WatchRuntimeAssignmentsResponse{upsert("environment-a", 1), upsert("environment-b", 1), caughtUp, upsert("environment-a", 2), removed, caughtUp}
	observer := &AssignmentObserver{config: AssignmentObserverConfig{AssignmentTimeout: time.Minute}}
	synced, err := observer.Follow(t.Context(), func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
		if len(frames) == 0 {
			return nil, io.EOF
		}
		frame := frames[0]
		frames = frames[1:]
		return frame, nil
	})
	if !synced || err != io.EOF {
		t.Fatalf("Follow = synced %t, error %v; want a synced stream that ended", synced, err)
	}
	got := map[string]uint64{}
	for uid, held := range observer.assignments {
		got[uid] = held.GetGeneration()
	}
	if want := map[string]uint64{"environment-a": 2}; !maps.Equal(got, want) || !observer.Synchronized() {
		t.Fatalf("observer holds %v (synchronized %t), want %v", got, observer.Synchronized(), want)
	}
}
