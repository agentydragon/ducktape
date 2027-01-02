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
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protopath"
	"google.golang.org/protobuf/reflect/protorange"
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
	if request.GetSpec().GetKubernetesPod() == nil {
		return status.Error(codes.PermissionDenied, "an Environment create grant permits the Kubernetes Pod backend")
	}
	if err := protorange.Range(request.ProtoReflect(), func(path protopath.Values) error {
		if path.Index(-1).Step.Kind() == protopath.UnknownAccessStep {
			return status.Error(codes.PermissionDenied, "grant-backed create cannot use unknown launch fields")
		}
		return nil
	}); err != nil {
		return err
	}

	// Remove only fields this grant authorizes. Keep any other fields, including
	// fields added to these messages in the future.
	extra := proto.CloneOf(request)
	extra.Name, extra.ActingIdentityUid = "", ""
	spec := extra.GetSpec()
	spec.HarnessStoreUid = ""
	if workspace := spec.GetWorkspace(); workspace != nil {
		if _, ok := workspace.GetSource().(*environmentpb.WorkspaceSource_VolumeUid); ok {
			workspace.Source = nil
		}
		if proto.Equal(workspace, &environmentpb.WorkspaceSource{}) {
			spec.Workspace = nil
		}
	}
	pod := spec.GetKubernetesPod()
	pod.Resources = nil
	pod.NodeSelector = nil // Checked against the deployment allowlist for every caller.
	if proto.Equal(pod, &environmentpb.KubernetesPod{}) {
		spec.Backend = nil
	}
	if proto.Equal(spec, &environmentpb.EnvironmentSpec{}) {
		extra.Spec = nil
	}
	if !proto.Equal(extra, &environmentpb.CreateEnvironmentRequest{}) {
		return status.Error(codes.PermissionDenied, "grant-backed create permits only the name, Identity UID, Volume UIDs, Pod resources and an allowed node selector")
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
