package runtimeproxy

import (
	"context"
	"io"
	"maps"
	"net"
	"strconv"
	"testing"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/v1"
	environmentruntimepb "github.com/agentydragon/ducktape/agentplane/env/runtime/control/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestAssignmentObserverAdmitsOnlyFreshAuthenticatedAssignments(t *testing.T) {
	f := newSandboxFixture(t)
	server := f.newServer(t)
	destination, _ := startProductionRuntime(t, f, server)
	host, portText, err := net.SplitHostPort(destination.target)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(portText, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	assignment := &environmentpb.RuntimeAssignment{
		EnvironmentUid: string(f.sandbox.UID), EnvironmentName: f.sandbox.Name, Generation: 9,
		IncarnationUid: destination.podUID, Host: host, Port: uint32(port), ExpectedPeerUri: destination.peerURI,
		Admission: environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING, AcceptedBootId: "shared-runtime-boot",
	}
	observer, err := NewAssignmentObserver(AssignmentObserverConfig{
		RunnerSecurity:    peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		AssignmentTimeout: 5 * time.Second, LivenessTimeout: 5 * time.Second, MaxReconnectDelay: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	watchCtx, cancelWatch := context.WithCancel(t.Context())
	snapshotReady := make(chan struct{})
	followDone := make(chan struct{})
	t.Cleanup(func() {
		cancelWatch()
		<-followDone
		observer.Close()
	})
	frames := []*environmentpb.WatchRuntimeAssignmentsResponse{
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: []*environmentpb.RuntimeAssignment{assignment}}}},
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}},
	}
	go func() {
		defer close(followDone)
		index := 0
		_, _ = observer.Follow(watchCtx, func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
			if index < len(frames) {
				frame := frames[index]
				index++
				if index == len(frames) {
					close(snapshotReady)
				}
				return frame, nil
			}
			<-watchCtx.Done()
			return nil, watchCtx.Err()
		})
	}()
	<-snapshotReady

	deadline := time.Now().Add(5 * time.Second)
	uid := assignment.EnvironmentUid
	var live *runtimeConnection
	for time.Now().Before(deadline) {
		live, err = observer.admit(uid, assignment.IncarnationUid, false)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if live == nil || live.direct == nil {
		t.Fatalf("authenticated assignment: %v", err)
	}
	gateway := NewGatewayProxy(observer)
	client := environmentruntimepb.NewGatewayLifecycleClient(serveServer(t, server, gateway.RegisterGateway))
	ctx, cancel := context.WithTimeout(f.callerContext(peertls.SandboxControllerURI), 5*time.Second)
	defer cancel()
	pin := &environmentruntimepb.ObserveBoundRuntimeRequest{
		EnvironmentUid: uid, IncarnationUid: assignment.IncarnationUid, ExpectedPeerUri: assignment.ExpectedPeerUri,
		Host: host, BootId: "old-boot",
	}
	stale, err := client.Observe(ctx, pin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stale.Recv(); err == nil {
		t.Fatal("gateway substituted its own boot for a stale binding")
	}
	pin.BootId = assignment.AcceptedBootId
	stream, err := client.Observe(ctx, pin)
	if err != nil {
		t.Fatal(err)
	}
	frame, err := stream.Recv()
	if err != nil || frame.GetEnvironmentRuntimeBootId() != pin.BootId || frame.GetFacts() == nil {
		t.Fatalf("gateway observation: %v, %v", frame, err)
	}
	cancel()
	// The gateway retains the last complete inventory on an interrupted refresh.
	if synced, err := observer.Follow(watchCtx, func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) { return nil, io.EOF }); synced || err != io.EOF {
		t.Fatalf("interrupted refresh: synced=%t, error %v", synced, err)
	}
	if _, err := observer.admit(uid, "", false); err != nil {
		t.Fatal(err)
	}
	observer.mu.Lock()
	observer.expires = time.Now()
	observer.mu.Unlock()
	if _, err := observer.admit(uid, "", true); err == nil || observer.Synchronized() {
		t.Fatal("expired snapshot admitted a call")
	}
	assignment.Generation++
	assignment.Admission = environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING
	if err := observer.replaceSnapshot(watchCtx, map[string]*environmentpb.RuntimeAssignment{uid: assignment}); err != nil {
		t.Fatal(err)
	}
	if _, err := observer.admit(uid, "", false); err == nil {
		t.Fatal("admitted draining assignment")
	}
	if held, err := observer.admit(uid, assignment.IncarnationUid, true); err != nil || held != live {
		t.Fatalf("held session lost while draining: %v", err)
	}
}

func TestAssignmentObserverDoesNotApplyTruncatedSnapshot(t *testing.T) {
	f := newSandboxFixture(t)
	observer, err := NewAssignmentObserver(AssignmentObserverConfig{
		RunnerSecurity:    peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		AssignmentTimeout: 5 * time.Second, LivenessTimeout: time.Second, MaxReconnectDelay: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	frames := []*environmentpb.WatchRuntimeAssignmentsResponse{
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: []*environmentpb.RuntimeAssignment{{EnvironmentUid: "environment-a", Generation: 1}}}}},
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
	// A truncated snapshot must not reset the reconnect backoff either.
	if synced || err != io.EOF {
		t.Fatalf("Follow = synced %t, error %v; want unsynced EOF", synced, err)
	}
	if observer.Synchronized() {
		t.Fatal("truncated snapshot became visible")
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

func TestAssignmentObserverFollowsEitherReplicaShape(t *testing.T) {
	assignment := func(uid string, generation uint64) *environmentpb.RuntimeAssignment {
		return &environmentpb.RuntimeAssignment{EnvironmentUid: uid, Generation: generation}
	}
	upsert := func(uid string, generation uint64) *environmentpb.WatchRuntimeAssignmentsResponse {
		return &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Upsert{Upsert: assignment(uid, generation)}}
	}
	chunk := func(uid string, generation uint64) *environmentpb.WatchRuntimeAssignmentsResponse {
		return &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{
			Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: []*environmentpb.RuntimeAssignment{assignment(uid, generation)}},
		}}
	}
	removed := &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Removed{
		Removed: &environmentpb.RuntimeAssignmentRemoval{EnvironmentUid: "environment-b"},
	}}
	caughtUp := &environmentpb.WatchRuntimeAssignmentsResponse{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}
	for _, test := range []struct {
		name   string
		frames []*environmentpb.WatchRuntimeAssignmentsResponse
		want   map[string]uint64
	}{
		{
			name:   "opening upserts, then changes and a checkpoint",
			frames: []*environmentpb.WatchRuntimeAssignmentsResponse{upsert("environment-a", 1), upsert("environment-b", 1), caughtUp, upsert("environment-a", 2), removed, caughtUp},
			want:   map[string]uint64{"environment-a": 2},
		},
		{
			// A replica that repeats the whole set sends an empty one as caught_up alone.
			name:   "whole sets, the last one empty",
			frames: []*environmentpb.WatchRuntimeAssignmentsResponse{chunk("environment-a", 1), caughtUp, chunk("environment-b", 1), caughtUp, caughtUp},
			want:   map[string]uint64{},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			observer := &AssignmentObserver{config: AssignmentObserverConfig{AssignmentTimeout: time.Minute}}
			frames := test.frames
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
			if !maps.Equal(got, test.want) || !observer.Synchronized() {
				t.Fatalf("observer holds %v (synchronized %t), want %v", got, observer.Synchronized(), test.want)
			}
		})
	}
}
