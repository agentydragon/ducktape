package provisioning

import (
	"io"
	"testing"

	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/v1"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
)

type inventoryPeer struct {
	pb.UnimplementedProvisioningServiceServer
	frames []*pb.WatchInventoryResponse
}

func (p inventoryPeer) WatchInventory(_ *pb.WatchInventoryRequest, stream grpc.ServerStreamingServer[pb.WatchInventoryResponse]) error {
	for _, frame := range p.frames {
		if err := stream.Send(frame); err != nil {
			return err
		}
	}
	return nil
}

func watch(t *testing.T, frames ...*pb.WatchInventoryResponse) grpc.ServerStreamingClient[pb.WatchInventoryResponse] {
	t.Helper()
	server := grpc.NewServer()
	pb.RegisterProvisioningServiceServer(server, inventoryPeer{frames: frames})
	client := pb.NewProvisioningServiceClient(grpcserver.ConnectInMemory(t, server))
	stream, err := client.WatchInventory(t.Context(), &pb.WatchInventoryRequest{})
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func TestSnapshotBoundaries(t *testing.T) {
	item := &pb.WatchInventoryResponse{Frame: &pb.WatchInventoryResponse_Item{Item: &pb.InventoryItem{
		EnvironmentUid: "first", ResourceVersion: "1",
	}}}
	end := &pb.WatchInventoryResponse{Frame: &pb.WatchInventoryResponse_Complete{Complete: &pb.SnapshotComplete{}}}
	stream := watch(t, item, end, end, item)
	first, err := ReadSnapshot(stream)
	if err != nil || first["first"] == nil {
		t.Fatalf("initial snapshot: %v, %v", first, err)
	}
	if empty, err := ReadSnapshot(stream); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("second snapshot: %v, %v", empty, err)
	}
	if partial, err := ReadSnapshot(stream); err != io.EOF || partial != nil {
		t.Fatalf("incomplete replacement: %v, %v", partial, err)
	}
	if empty, err := ReadSnapshot(watch(t, end)); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty replacement after reconnect: %v, %v", empty, err)
	}
	for _, invalid := range []*pb.WatchInventoryResponse{
		item,
		{},
		{Frame: &pb.WatchInventoryResponse_Item{Item: &pb.InventoryItem{ResourceVersion: "1"}}},
		{Frame: &pb.WatchInventoryResponse_Item{Item: &pb.InventoryItem{EnvironmentUid: "second"}}},
	} {
		if result, err := ReadSnapshot(watch(t, item, invalid, end)); err == nil || result != nil {
			t.Fatalf("accepted duplicate or unknown frame: %v", result)
		}
	}
}
