package service

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"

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
	if err != nil || current.GetAssignment().GetEnvironmentUid() != string(first.UID) {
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
		Claims:             sandboxclaims.Disabled(),
		assignmentInterval: 20 * time.Millisecond,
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
