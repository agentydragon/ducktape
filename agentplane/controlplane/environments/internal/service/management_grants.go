package service

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// environmentMutationCaller returns the creation actor and, for a grant-backed call, the
// effective Identity to check. Service and admin Action paths keep the existing authority.
func (s *Service) environmentMutationCaller(ctx context.Context) (recordstore.CreateActor, *identitypb.Identity, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return recordstore.CreateActor{}, nil, err
	}
	switch caller := admission.(type) {
	case auth.ServiceAdmission:
		return recordstore.CreateActor{ServiceSPIFFEID: caller.Caller.SPIFFEID}, nil, nil
	case auth.IdentityAdmission:
		uid := caller.Caller.Identity.UID
		return recordstore.CreateActor{IdentityUID: uid}, &identitypb.Identity{Uid: uid}, nil
	case auth.DelegatedServiceIdentityAdmission:
		uid := caller.EffectiveCaller.UID
		actor := recordstore.CreateActor{ServiceSPIFFEID: caller.Actor.SPIFFEID, IdentityUID: uid}
		if s.lifecycle.ActionAdmin(ctx, uid) {
			return actor, nil, nil
		}
		return actor, &identitypb.Identity{Uid: uid}, nil
	default:
		return recordstore.CreateActor{}, nil, status.Error(codes.PermissionDenied, "environment management requires a service or an Identity")
	}
}

func checkGrantedCreateSpec(request *environmentpb.CreateEnvironmentRequest) error {
	if request == nil || len(request.ProtoReflect().GetUnknown()) != 0 || request.Preset != nil {
		return status.Error(codes.PermissionDenied, "grant-backed create cannot select a preset or unsupported launch fields")
	}
	if request.GetSpec().GetKubernetesPod() == nil {
		return status.Error(codes.PermissionDenied, "an Environment create grant permits the Kubernetes Pod backend")
	}
	if request.GetWakeOnSend() || request.GetIdleSuspendAfter() != nil {
		return status.Error(codes.PermissionDenied, "grant-backed create cannot configure wake or idle suspend at launch")
	}
	return nil
}

// grantedCreateError hides the ownership and attachment state of the supplied Volumes. The
// record store checks both constraints in the same transaction as the Environment insert.
func grantedCreateError(err error) error {
	if errors.Is(err, recordstore.ErrVolumeIdentity) || errors.Is(err, recordstore.ErrVolumeConflict) {
		return status.Error(codes.PermissionDenied, "create requires two free Volumes belonging to the caller's Identity")
	}
	return err
}
