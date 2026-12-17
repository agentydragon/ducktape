// Package provisioning consumes the comparison inventory without Kubernetes access.
package provisioning

import (
	"fmt"

	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/v1"
	"google.golang.org/grpc"
)

// ReadSnapshot returns one complete replacement keyed by Environment UID.
// On error retain the last successful result and open a fresh watch. Never
// continue reading a failed snapshot: its remaining frames are not a snapshot.
func ReadSnapshot(stream grpc.ServerStreamingClient[pb.WatchInventoryResponse]) (map[string]*pb.InventoryItem, error) {
	items := make(map[string]*pb.InventoryItem)
	for {
		frame, err := stream.Recv()
		if err != nil {
			return nil, err
		}
		if frame.GetComplete() != nil {
			return items, nil
		}
		item := frame.GetItem()
		uid := item.GetEnvironmentUid()
		if uid == "" || item.GetResourceVersion() == "" {
			return nil, fmt.Errorf("missing provisioning item identity or version")
		}
		if _, exists := items[uid]; exists {
			return nil, fmt.Errorf("duplicate provisioning item %q", uid)
		}
		items[uid] = item
	}
}
