package service

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxclaims"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestWatchRuntimeAssignmentsMapsRecordsForAppAndProxyOnly(t *testing.T) {
	first := sandboxObject(sandboxUID)
	first.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 7, IncarnationUID: "pod-uid", Host: "10.0.0.1", Port: 9191, ExpectedPeerURI: "spiffe://runner",
		Admission: sandboxapi.RuntimeServing, AcceptedBootID: "boot-1",
	}
	second := sandboxObject("00000000-0000-4000-8000-000000000002")
	second.Name = "workspace-2"
	second.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 8, Admission: sandboxapi.RuntimeDraining}
	objects := readerWithSandboxes(t, first, second)
	rpc := serveDiscovery(t, objects, runtimeconfig.Catalog{})
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.AppURI), 15*time.Second)
	defer cancel()
	stream, err := rpc.WatchRuntimeAssignments(ctx, &environmentpb.WatchRuntimeAssignmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	byUID := map[string]*environmentpb.RuntimeAssignment{}
	for _, assignment := range grpcstream.Opening(t, stream) {
		byUID[assignment.GetEnvironmentUid()] = assignment
	}
	assignment := byUID[string(first.UID)]
	if len(byUID) != 2 || assignment.GetEnvironmentName() != first.Name ||
		assignment.GetGeneration() != 7 || assignment.GetIncarnationUid() != "pod-uid" || assignment.GetHost() != "10.0.0.1" ||
		assignment.GetPort() != 9191 || assignment.GetExpectedPeerUri() != "spiffe://runner" ||
		assignment.GetAdmission() != environmentpb.RuntimeAdmission_RUNTIME_ADMISSION_SERVING || assignment.GetAcceptedBootId() != "boot-1" {
		t.Fatalf("mapped assignments = %v", byUID)
	}
	if withdrawn := byUID[string(second.UID)]; withdrawn.GetAdmission() != sandboxapi.RuntimeDraining || withdrawn.GetIncarnationUid() != "" {
		t.Fatalf("withdrawn assignment = %v", withdrawn)
	}
	denied, err := rpc.WatchRuntimeAssignments(serviceContext(t, peertls.ActionsURI), &environmentpb.WatchRuntimeAssignmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := denied.Recv(); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("non-App watch = %v", err)
	}
}

func TestWatchRuntimeAssignmentsSendsChangesAfterTheOpening(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod-1", Admission: sandboxapi.RuntimeServing}
	objects := readerWithSandboxes(t, sandbox)
	rpc := serveDiscovery(t, objects, runtimeconfig.Catalog{})
	ctx, cancel := context.WithTimeout(serviceContext(t, peertls.AppURI), 15*time.Second)
	defer cancel()
	stream, err := rpc.WatchRuntimeAssignments(ctx, &environmentpb.WatchRuntimeAssignmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	initial := grpcstream.Opening(t, stream)
	if len(initial) != 1 || initial[0].GetGeneration() != 1 || initial[0].GetIncarnationUid() != "pod-1" {
		t.Fatalf("opening = %v", initial)
	}
	changed := objects.sandbox(t, sandboxName)
	changed.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 2, Admission: sandboxapi.RuntimeDraining}
	objects.record(t, changed)
	updated := nextRuntimeAssignmentChange(t, stream).GetUpsert()
	if updated.GetGeneration() != 2 || updated.GetIncarnationUid() != "" || updated.GetAdmission() != sandboxapi.RuntimeDraining {
		t.Fatalf("change = %v, want the draining assignment", updated)
	}
	cleared := objects.sandbox(t, sandboxName)
	cleared.Status.RuntimeAssignment = nil
	objects.record(t, cleared)
	if removed := nextRuntimeAssignmentChange(t, stream).GetRemoved(); removed.GetEnvironmentUid() != sandboxUID {
		t.Fatalf("change = %v, want the assignment's removal", removed)
	}
}

// nextRuntimeAssignmentChange skips the checkpoints of reads that found nothing new.
func nextRuntimeAssignmentChange(t *testing.T, stream grpc.ServerStreamingClient[environmentpb.WatchRuntimeAssignmentsResponse]) *environmentpb.WatchRuntimeAssignmentsResponse {
	t.Helper()
	for {
		if frame := grpcstream.Recv(t, stream); frame.GetCaughtUp() == nil {
			return frame
		}
	}
}

func TestWatchRuntimeAssignmentsRefreshesQuietProxyInventory(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod-1", Admission: sandboxapi.RuntimeServing}
	objects := readerWithSandboxes(t, sandbox)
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
	stream, err := rpc.WatchRuntimeAssignments(ctx, &environmentpb.WatchRuntimeAssignmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if items := grpcstream.Opening(t, stream); len(items) != 1 || items[0].GetEnvironmentUid() != sandboxUID || items[0].GetGeneration() != 1 {
		t.Fatalf("opening = %v", items)
	}
	// Each quiet read sends caught_up alone: the proxy's proof that its view is still current.
	for sample := 0; sample < 2; sample++ {
		if frame := grpcstream.Recv(t, stream); frame.GetCaughtUp() == nil {
			t.Fatalf("quiet read %d sent %v, want caught_up alone", sample, frame)
		}
	}
}
