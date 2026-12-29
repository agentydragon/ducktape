package runtimeproxy

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

func TestAssignmentObserverAdmitsOnlyFreshAuthenticatedAssignments(t *testing.T) {
	f := newEnvironmentFixture(t)
	server := f.newServer(t)
	destination, _ := startProductionRuntime(t, f, server)
	uid := destination.Identity.Uid
	gateway, observer := assignedGateway(t, f, destination, "shared-runtime-boot")
	host, _, err := net.SplitHostPort(destination.Target)
	if err != nil {
		t.Fatal(err)
	}
	client := environmentruntimepb.NewGatewayLifecycleServiceClient(serveServer(t, server, gateway.RegisterGateway))
	ctx, cancel := context.WithTimeout(f.callerContext(peertls.EnvironmentControllerURI), 5*time.Second)
	defer cancel()
	pin := &environmentruntimepb.GatewayLifecycleServiceObserveRequest{
		EnvironmentUid: uid, IncarnationUid: destination.PodUID, ExpectedPeerUri: destination.PeerURI,
		Host: host, BootId: "old-boot",
	}
	stale, err := client.Observe(ctx, pin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stale.Recv(); err == nil {
		t.Fatal("gateway substituted its own boot for a stale binding")
	}
	pin.BootId = "shared-runtime-boot"
	stream, err := client.Observe(ctx, pin)
	if err != nil {
		t.Fatal(err)
	}
	observed, err := stream.Recv()
	if frame := observed.GetState(); err != nil || frame.GetEnvironmentRuntimeBootId() != pin.BootId || frame.GetFacts() == nil {
		t.Fatalf("gateway observation: %v, %v", frame, err)
	}
	cancel()
	// The gateway retains the last complete inventory on an interrupted refresh.
	if synced, err := observer.Follow(t.Context(), func() (*environmentpb.WatchRuntimeAssignmentsResponse, error) { return nil, io.EOF }); synced || err != io.EOF {
		t.Fatalf("interrupted refresh: synced=%t, error %v", synced, err)
	}
	if _, connected, _ := observer.Stats(); !observer.Synchronized() || connected != 1 {
		t.Fatal("truncated refresh lost the current Runtime")
	}
}
