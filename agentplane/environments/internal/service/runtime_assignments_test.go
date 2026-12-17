package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestRuntimeAssignmentListAndGetAreAppOnlyAndBounded(t *testing.T) {
	first := sandboxObject(sandboxUID)
	first.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 7, IncarnationUID: "pod-uid", Host: "10.0.0.1", Port: 9191, ExpectedPeerURI: "spiffe://runner",
		Admission: sandboxapi.RuntimeServing, AcceptedBootID: "boot-1",
	}
	second := sandboxObject("00000000-0000-4000-8000-000000000002")
	second.Name = "workspace-2"
	second.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 8, Admission: sandboxapi.RuntimeDraining}
	objects := readerWithObjects(t, first, second)
	rpc := serveDiscovery(t, objects, runtimeconfig.Catalog{})
	app := serviceContext(t, peertls.AppURI)

	page, err := rpc.ListRuntimeAssignments(app, &environmentpb.ListRuntimeAssignmentsRequest{Limit: 1})
	if err != nil || len(page.GetItems()) != 1 || page.GetNextPageToken() != first.Name {
		t.Fatalf("first page = %v, %v", page, err)
	}
	assignment := page.GetItems()[0]
	if assignment.GetEnvironmentUid() != string(first.UID) || assignment.GetEnvironmentName() != first.Name ||
		assignment.GetGeneration() != 7 || assignment.GetIncarnationUid() != "pod-uid" || assignment.GetHost() != "10.0.0.1" ||
		assignment.GetPort() != 9191 || assignment.GetExpectedPeerUri() != "spiffe://runner" ||
		assignment.GetAdmission() != environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING || assignment.GetAcceptedBootId() != "boot-1" {
		t.Fatalf("mapped assignment = %v", assignment)
	}
	last, err := rpc.ListRuntimeAssignments(app, &environmentpb.ListRuntimeAssignmentsRequest{Limit: 1, PageToken: page.GetNextPageToken()})
	if err != nil || len(last.GetItems()) != 1 || last.GetNextPageToken() != "" || last.GetItems()[0].GetIncarnationUid() != "" {
		t.Fatalf("withdrawal page = %v, %v", last, err)
	}
	got, err := rpc.GetRuntimeAssignment(app, &environmentpb.GetRuntimeAssignmentRequest{EnvironmentUid: string(second.UID)})
	if err != nil || got.GetAssignment().GetAdmission() != sandboxapi.RuntimeDraining || got.GetAssignment().GetIncarnationUid() != "" {
		t.Fatalf("get withdrawn assignment = %v, %v", got, err)
	}
	if _, err := rpc.ListRuntimeAssignments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListRuntimeAssignmentsRequest{Limit: 1}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-App list = %v", err)
	}
	current, err := rpc.GetRuntimeAssignment(serviceContext(t, peertls.RuntimeProxyURI), &environmentpb.GetRuntimeAssignmentRequest{EnvironmentUid: string(first.UID)})
	if err != nil || current.GetAssignment().GetEnvironmentUid() != string(first.UID) || len(current.GetAssignment().GetComparisons()) != 0 {
		t.Fatalf("proxy assignment = %v, %v", current, err)
	}
	if _, err := rpc.GetRuntimeAssignment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetRuntimeAssignmentRequest{EnvironmentUid: string(first.UID)}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("workload get = %v", err)
	}
	if _, err := rpc.ListRuntimeAssignments(app, &environmentpb.ListRuntimeAssignmentsRequest{Limit: maxLimit + 1}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("oversized list = %v", err)
	}
	if _, err := rpc.GetRuntimeAssignment(app, &environmentpb.GetRuntimeAssignmentRequest{EnvironmentUid: "bad-uid"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("malformed UID = %v", err)
	}
}

func TestWatchRuntimeAssignmentsSendsInitialAndChangedSnapshots(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod-1", Admission: sandboxapi.RuntimeServing}
	objects := readerWithObjects(t, sandbox)
	rpc := serveDiscovery(t, objects, runtimeconfig.Catalog{})
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.AppURI), 15*time.Second)
	defer cancel()
	stream, err := rpc.WatchRuntimeAssignments(ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	initial := receiveRuntimeAssignmentSnapshot(t, stream)
	if len(initial) != 1 || initial[0].GetGeneration() != 1 || initial[0].GetIncarnationUid() != "pod-1" {
		t.Fatalf("initial snapshot = %v", initial)
	}
	changed := objects.sandbox(t, sandboxName)
	changed.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 2, Admission: sandboxapi.RuntimeDraining}
	objects.record(t, changed)
	updated := receiveRuntimeAssignmentSnapshot(t, stream)
	if len(updated) != 1 || updated[0].GetGeneration() != 2 || updated[0].GetIncarnationUid() != "" || updated[0].GetAdmission() != sandboxapi.RuntimeDraining {
		t.Fatalf("updated snapshot = %v", updated)
	}
}

func TestWatchRuntimeAssignmentsRefreshesQuietProxyInventory(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod-1", Admission: sandboxapi.RuntimeServing}
	objects := readerWithObjects(t, sandbox)
	policy := newPolicy(t)
	service := newService(t, policy, objects, runtimeconfig.Catalog{}, Options{
		Claims: sandboxclaims.Disabled(),
		ReportTiming: recordstore.ReportTiming{
			Interval: 20 * time.Millisecond, Timeout: 100 * time.Millisecond, Retention: time.Second,
		},
	})
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, fixtureMethods(t), func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}))
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.RuntimeProxyURI), time.Second)
	defer cancel()
	stream, err := rpc.WatchRuntimeAssignments(ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	for sample := 0; sample < 2; sample++ {
		items := receiveRuntimeAssignmentSnapshot(t, stream)
		if len(items) != 1 || items[0].GetEnvironmentUid() != sandboxUID || items[0].GetGeneration() != 1 {
			t.Fatalf("quiet proxy snapshot %d = %v", sample, items)
		}
	}
}

func receiveRuntimeAssignmentSnapshot(t *testing.T, stream grpc.ServerStreamingClient[environmentpb.WatchRuntimeAssignmentsResponse]) []*environmentpb.RuntimeAssignment {
	t.Helper()
	var assignments []*environmentpb.RuntimeAssignment
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		switch value := frame.GetFrame().(type) {
		case *environmentpb.WatchRuntimeAssignmentsResponse_Snapshot:
			assignments = append(assignments, value.Snapshot.GetAssignments()...)
		case *environmentpb.WatchRuntimeAssignmentsResponse_SnapshotComplete:
			return assignments
		default:
			t.Fatalf("unexpected frame %v", frame)
		}
	}
}

func TestGatewayDisagreementAcrossSuspendResume(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	first := &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod-a", Host: "10.0.0.1", ExpectedPeerURI: "spiffe://first", AcceptedBootID: "a", Admission: sandboxapi.RuntimeServing}
	sandbox.Status.RuntimeAssignment = first
	uid := string(sandbox.UID)
	objects := readerWithObjects(t, sandbox)
	rpc := serveDiscovery(t, objects, runtimeconfig.Catalog{})
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.AppURI), 15*time.Second)
	defer cancel()
	stream, err := rpc.WatchRuntimeAssignments(ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if initial := receiveRuntimeAssignmentSnapshot(t, stream); len(initial) != 1 || len(initial[0].Comparisons) != 0 {
		t.Fatalf("initial: %v", initial)
	}
	change := func(a *sandboxapi.RuntimeAssignment) {
		t.Helper()
		changed := objects.sandbox(t, sandboxName)
		changed.Status.RuntimeAssignment = a
		objects.record(t, changed)
	}
	publish := func(id string, firstFrame, synced bool, o *environmentpb.RuntimeObservation) {
		t.Helper()
		frame := &environmentpb.RuntimeReport{ReplicaId: id, StreamGeneration: 1, Synchronized: synced, Observations: []*environmentpb.RuntimeObservation{o}}
		if _, _, err := indexReport(frame); err != nil {
			t.Fatal(err)
		}
		data, err := proto.Marshal(frame)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := objects.rows.WriteReport(ctx, id, 1, firstFrame, data, recordstore.DefaultReportTiming()); err != nil || !ok {
			t.Fatalf("publish %s: %v, %v", id, ok, err)
		}
	}
	contact := func(a *sandboxapi.RuntimeAssignment) *environmentpb.RuntimeObservation {
		return &environmentpb.RuntimeObservation{
			EnvironmentUid: uid, AssignmentGeneration: uint64(a.Generation),
			IncarnationUid: a.IncarnationUID, PeerUri: a.ExpectedPeerURI, BootId: a.AcceptedBootID,
			Endpoint: fmt.Sprintf("%s:%d", a.Host, sandboxapi.EnvironmentRuntimeServicePort),
			State:    environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_CONNECTED, ConnectionGeneration: 1, LastContact: timestamppb.Now(),
		}
	}
	check := func(want *sandboxapi.RuntimeAssignment, left, right environmentpb.RuntimeDiagnostic) {
		t.Helper()
		got, err := rpc.GetRuntimeAssignment(ctx, &environmentpb.GetRuntimeAssignmentRequest{EnvironmentUid: uid})
		if err != nil {
			t.Fatal(err)
		}
		a := got.Assignment
		if a.Generation != uint64(want.Generation) || a.IncarnationUid != want.IncarnationUID || a.AcceptedBootId != want.AcceptedBootID || a.Admission != want.Admission {
			t.Fatalf("reports changed assignment: %v", a)
		}
		c := a.Comparisons
		if len(c) != 2 || c[0].ReplicaId != "left" || c[0].Diagnostic != left || c[1].ReplicaId != "right" || c[1].Diagnostic != right {
			t.Fatalf("want left=%v right=%v, got %v", left, right, c)
		}
		page, err := rpc.ListRuntimeAssignments(ctx, &environmentpb.ListRuntimeAssignmentsRequest{Limit: 1})
		if err != nil || len(page.Items) != 1 || !proto.Equal(a, page.Items[0]) || len(page.Gateways) != 2 {
			t.Fatalf("list disagrees: %v, %v", page, err)
		}
		// Changes to the two replicas can produce intermediate snapshots.
		for {
			snapshot := receiveRuntimeAssignmentSnapshot(t, stream)
			if len(snapshot) == 1 && proto.Equal(a, snapshot[0]) {
				break
			}
		}
	}
	const connected = environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_CONNECTED
	old := contact(first)
	publish("left", true, true, old)
	publish("right", true, true, old)
	check(first, connected, connected)

	withdrawn := &sandboxapi.RuntimeAssignment{Generation: 2, Admission: sandboxapi.RuntimeDraining}
	change(withdrawn)
	publish("left", false, false, old)
	old.AssignmentGeneration = 2
	publish("right", false, true, old)
	check(withdrawn, environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_UNSYNCHRONIZED, environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_STILL_OBSERVING_WITHDRAWN_ENDPOINT)
	stopped := &environmentpb.RuntimeObservation{EnvironmentUid: uid, AssignmentGeneration: 2, State: environmentpb.RuntimeConnectionState_RUNTIME_CONNECTION_STATE_UNAVAILABLE}
	publish("left", false, true, stopped)
	publish("right", false, true, stopped)
	const gone = environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_WITHDRAWN
	check(withdrawn, gone, gone)

	resumed := &sandboxapi.RuntimeAssignment{Generation: 3, IncarnationUID: "pod-b", Host: "10.0.0.2", ExpectedPeerURI: "spiffe://second", AcceptedBootID: "b", Admission: sandboxapi.RuntimeServing}
	change(resumed)
	current := contact(resumed)
	publish("right", false, true, current)
	check(resumed, environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_ASSIGNMENT_CHANGED, connected)
	old.AssignmentGeneration = 3
	publish("left", false, true, old)
	check(resumed, environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_INCARNATION_MISMATCH, connected)
	old.IncarnationUid = current.IncarnationUid
	publish("left", false, true, old)
	check(resumed, environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_ENDPOINT_MISMATCH, connected)
	old.Endpoint = current.Endpoint
	publish("left", false, true, old)
	check(resumed, environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_PEER_MISMATCH, connected)
	old.PeerUri = current.PeerUri
	publish("left", false, true, old)
	check(resumed, environmentpb.RuntimeDiagnostic_RUNTIME_DIAGNOSTIC_BOOT_MISMATCH, connected)
	publish("left", false, true, current)
	check(resumed, connected, connected)

	// A gateway consuming assignments must never receive other gateways' reports.
	proxyCtx, stop := context.WithTimeout(serviceContext(t, peertls.RuntimeProxyURI), 5*time.Second)
	defer stop()
	proxy, err := rpc.WatchRuntimeAssignments(proxyCtx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := proxy.Recv()
	if err != nil || len(frame.GetSnapshot().GetAssignments()) != 1 || len(frame.GetSnapshot().Assignments[0].Comparisons) != 0 || len(frame.Gateways) != 0 {
		t.Fatalf("gateway snapshot: %v, %v", frame, err)
	}
	end, err := proxy.Recv()
	if err != nil || end.GetSnapshotComplete() == nil || len(end.Gateways) != 0 {
		t.Fatalf("gateway completion: %v, %v", end, err)
	}
}
