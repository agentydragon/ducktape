package service

import (
	"context"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// volumeMutationCaller returns the effective Identity that must be checked for a grant.
// A directly admitted service and a delegated admin Action keep their existing authority.
func (s *Service) volumeMutationCaller(ctx context.Context) (*identitypb.Identity, error) {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	switch caller := admitted.(type) {
	case auth.ServiceAdmission:
		return nil, nil
	case auth.IdentityAdmission:
		return &identitypb.Identity{Uid: caller.Caller.Identity.UID}, nil
	case auth.DelegatedServiceIdentityAdmission:
		uid := caller.EffectiveCaller.UID
		if s.lifecycle.ActionAdmin(ctx, uid) {
			return nil, nil
		}
		return &identitypb.Identity{Uid: uid}, nil
	default:
		return nil, status.Error(codes.PermissionDenied, "Volume mutations require an admitted service or Identity")
	}
}

func checkGrantedVolumeCreate(request *pb.CreateVolumeRequest) error {
	// Clear only fields covered by the grant. Other known and unknown fields stay
	// in the clone, so future request fields require an explicit review.
	extra := proto.CloneOf(request)
	extra.Uid, extra.PoolUid, extra.IdentityUid = "", "", ""
	extra.CapacityBytes, extra.Purpose, extra.Layout = 0, 0, 0
	if !proto.Equal(extra, &pb.CreateVolumeRequest{}) {
		return status.Error(codes.PermissionDenied, "Volume create grant permits only UID, Identity, pool, capacity, purpose and layout")
	}
	return nil
}
