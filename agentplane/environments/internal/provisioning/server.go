// Package provisioning serves a read-only comparison stream. It is deliberately
// not registered on deployed listeners during protocol development.
package provisioning

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Server serves one existing controller namespace to one direct service peer.
type Server struct {
	pb.UnimplementedProvisioningServiceServer
	Records       *recordstore.Store
	VolumeRefresh time.Duration
	Namespace     string
	Caller        string
}

func (s *Server) authorize(ctx context.Context) error {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	if peer, ok := admitted.(auth.ServiceAdmission); !ok || s.Caller == "" || peer.Caller.SPIFFEID != s.Caller {
		return status.Error(codes.PermissionDenied, "provisioner required")
	}
	return nil
}

func (s *Server) WatchInventory(_ *pb.WatchInventoryRequest, stream grpc.ServerStreamingServer[pb.WatchInventoryResponse]) error {
	ctx := stream.Context()
	if err := s.authorize(ctx); err != nil {
		return err
	}
	// Subscribe before reading so changes during the scan or a blocked Send
	// leave a pending wakeup. A listener reconnect also triggers a full read.
	changed, stop, err := s.Records.Subscribe()
	if err != nil {
		return status.Error(codes.Unavailable, "inventory listener unavailable")
	}
	defer stop()
	for {
		rows, _, err := s.Records.List(ctx, s.Namespace, "", 0)
		if err != nil {
			return status.Error(codes.Unavailable, "inventory read failed")
		}
		for i := range rows {
			row := &rows[i]
			item := &pb.InventoryItem{
				EnvironmentUid:     string(row.UID),
				Name:               row.Name,
				ResourceVersion:    row.ResourceVersion,
				TemplateUid:        row.Spec.TemplateUID,
				HarnessStoreUid:    row.Spec.HarnessStoreUID,
				WorkspaceVolumeUid: row.Spec.WorkspaceVolumeUID,
				RunningRequested:   row.Spec.Running,
				WakeGeneration:     row.Spec.WakeGeneration,
				DeletionRequested:  row.DeletionTimestamp != nil,
			}
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
			if err := stream.Send(&pb.WatchInventoryResponse{Frame: &pb.WatchInventoryResponse_Item{Item: item}}); err != nil {
				return err
			}
		}
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		if err := stream.Send(&pb.WatchInventoryResponse{Frame: &pb.WatchInventoryResponse_Complete{Complete: &pb.SnapshotComplete{}}}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-changed:
			if !ok {
				return status.Error(codes.Unavailable, "inventory listener stopped")
			}
		}
	}
}
