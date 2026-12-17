package provisioning

import (
	"context"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Volume definitions are immutable; pinning and deletion are one-way transitions.
func desired(v recordstore.VolumeIntent) *pb.DesiredVolume {
	return &pb.DesiredVolume{
		VolumeUid: v.UID.String(), Purpose: string(v.Purpose), StorageClass: v.StorageClass,
		CapacityBytes: v.CapacityBytes, Layout: string(v.Layout.Type), Filesystem: v.Layout.Filesystem,
		ClaimNamespace: v.Pin.Namespace, ClaimName: v.Pin.Name, PinnedClaimUid: v.Pin.UID, Deleting: v.Deleting,
		Revision: fmt.Sprintf("%s:%t:%s", v.UID, v.Deleting, v.Pin.UID),
	}
}

// Volume changes need not touch a Sandbox row. Refresh independently of the
// Environment watch, including when the installation has no Environments.
func (s *Server) WatchDesiredVolumes(_ *pb.WatchDesiredVolumesRequest, stream grpc.ServerStreamingServer[pb.WatchDesiredVolumesResponse]) error {
	ctx := stream.Context()
	if err := s.authorize(ctx); err != nil {
		return err
	}
	if s.VolumeRefresh <= 0 || s.Namespace == "" {
		return status.Error(codes.FailedPrecondition, "volume watch not configured")
	}
	for {
		rows, err := s.Records.VolumeIntents(ctx, s.Namespace, nil)
		if err != nil {
			return status.Error(codes.Unavailable, "volume inventory unavailable")
		}
		for _, v := range rows {
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
			if err := stream.Send(&pb.WatchDesiredVolumesResponse{Frame: &pb.WatchDesiredVolumesResponse_Volume{Volume: desired(v)}}); err != nil {
				return err
			}
		}
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		if err := stream.Send(&pb.WatchDesiredVolumesResponse{Frame: &pb.WatchDesiredVolumesResponse_Complete{Complete: &pb.SnapshotComplete{}}}); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.VolumeRefresh):
		}
	}
}

func (s *Server) ReportPVC(ctx context.Context, r *pb.ReportPVCRequest) (*pb.ReportPVCResponse, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	id, err := uuid.Parse(r.GetVolumeUid())
	if err != nil || id == uuid.Nil || id.String() != r.GetVolumeUid() {
		return nil, status.Error(codes.InvalidArgument, "expected canonical volume UID")
	}
	if s.Namespace == "" || s.Namespace != r.GetClaimNamespace() {
		return nil, status.Error(codes.PermissionDenied, "wrong claim namespace")
	}
	rows, err := s.Records.VolumeIntents(ctx, s.Namespace, &id)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "volume read failed")
	}
	if len(rows) == 0 {
		return nil, status.Error(codes.NotFound, "volume not found")
	}
	v := desired(rows[0])
	if v.Revision != r.GetRevision() || v.ClaimName != r.GetClaimName() {
		return nil, status.Error(codes.FailedPrecondition, "stale volume or claim")
	}
	pvc := r.GetPresent()
	if r.GetMissing() == nil && (pvc.GetUid() == "" || pvc.GetPhase() < pb.ObservedPVC_PHASE_PENDING || pvc.GetPhase() > pb.ObservedPVC_PHASE_LOST) {
		return nil, status.Error(codes.InvalidArgument, "expected claim UID and phase or explicit absence")
	}
	var result pb.ReportPVCResponse_Comparison
	switch {
	case v.PinnedClaimUid == "":
		result = pb.ReportPVCResponse_COMPARISON_UNPINNED
	case r.GetMissing() != nil:
		result = pb.ReportPVCResponse_COMPARISON_MISSING
	case pvc.Uid != v.PinnedClaimUid:
		result = pb.ReportPVCResponse_COMPARISON_REPLACED
	default:
		result = pb.ReportPVCResponse_COMPARISON_MATCH
	}
	return &pb.ReportPVCResponse{Comparison: result}, nil
}
