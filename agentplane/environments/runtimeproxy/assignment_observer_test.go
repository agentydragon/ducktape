package runtimeproxy

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestAssignmentObserverReportsAuthenticatedEnvironmentWorkloadAndBoot(t *testing.T) {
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
		RunnerSecurity:  peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		LivenessTimeout: 5 * time.Second, ReconnectDelay: 50 * time.Millisecond,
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
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_SnapshotComplete{SnapshotComplete: &emptypb.Empty{}}},
	}
	go func() {
		defer close(followDone)
		index := 0
		_ = observer.Follow(watchCtx, func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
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
	var report *environmentpb.RuntimeReport
	for time.Now().Before(deadline) {
		report = observer.Report("gateway-test", "test", 1)
		if report.GetSynchronized() && len(report.GetObservations()) == 1 && report.GetObservations()[0].GetState() == environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(report.GetObservations()) != 1 {
		t.Fatalf("Runtime report did not contain its assignment: %v", report)
	}
	got := report.GetObservations()[0]
	if got.GetState() != environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED {
		t.Fatalf("Runtime was not authenticated: %v", got)
	}
	if got.GetEnvironmentUid() != assignment.GetEnvironmentUid() || got.GetAssignmentGeneration() != assignment.GetGeneration() ||
		got.GetIncarnationUid() != assignment.GetIncarnationUid() || got.GetPeerUri() != assignment.GetExpectedPeerUri() ||
		got.GetBootId() != assignment.GetAcceptedBootId() || got.GetEndpoint() != destination.target || !got.GetLastContact().IsValid() {
		t.Fatalf("observation did not match the controller assignment and authenticated Runtime: %v", got)
	}
	if report.GetReplicaId() != "gateway-test" || report.GetStreamGeneration() != 1 || !report.GetSynchronized() {
		t.Fatalf("invalid report envelope: %v", report)
	}
	uid := assignment.EnvironmentUid
	live, err := observer.admit(assignment, uid, assignment.IncarnationUid, false)
	if err != nil || live.direct == nil {
		t.Fatalf("authenticated assignment: %v", err)
	}
	assignment.Generation++
	assignment.Admission = environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_DRAINING
	if _, err := observer.admit(assignment, uid, "", false); err == nil {
		t.Fatal("admitted draining assignment")
	}
	if err := observer.replaceSnapshot(watchCtx, map[string]*environmentpb.RuntimeAssignment{uid: assignment}); err != nil {
		t.Fatal(err)
	}
	if held, err := observer.admit(assignment, uid, assignment.IncarnationUid, true); err != nil || held != live {
		t.Fatalf("held session lost while draining: %v", err)
	}
}

func TestAssignmentObserverDoesNotApplyTruncatedSnapshot(t *testing.T) {
	f := newSandboxFixture(t)
	observer, err := NewAssignmentObserver(AssignmentObserverConfig{
		RunnerSecurity:  peertls.Security{Mode: peertls.MutualTLS, TLS: &f.serverTLS},
		LivenessTimeout: time.Second, ReconnectDelay: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer observer.Close()
	frames := []*environmentpb.WatchRuntimeAssignmentsResponse{
		{Frame: &environmentpb.WatchRuntimeAssignmentsResponse_Snapshot{Snapshot: &environmentpb.RuntimeAssignmentsSnapshot{Assignments: []*environmentpb.RuntimeAssignment{{EnvironmentUid: "environment-a", Generation: 1}}}}},
	}
	index := 0
	err = observer.Follow(t.Context(), func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) {
		if index < len(frames) {
			frame := frames[index]
			index++
			return frame, nil
		}
		return nil, io.EOF
	})
	if err != io.EOF {
		t.Fatalf("Follow error = %v, want EOF", err)
	}
	report := observer.Report("gateway-test", "test", 1)
	if report.GetSynchronized() || len(report.GetObservations()) != 0 {
		t.Fatalf("truncated snapshot became visible: %v", report)
	}
}
