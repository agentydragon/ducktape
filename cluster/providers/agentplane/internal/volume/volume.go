// Package volume declares retained Environments Volumes through EnvironmentService.
package volume

import (
	"context"
	"fmt"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	volumepb "github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	ctrl "sigs.k8s.io/controller-runtime"
)

// EnvironmentService is the part of EnvironmentService the provider calls.
type EnvironmentService interface {
	GetVolume(context.Context, *pb.GetVolumeRequest, ...grpc.CallOption) (*pb.GetVolumeResponse, error)
	CreateVolume(context.Context, *pb.CreateVolumeRequest, ...grpc.CallOption) (*pb.CreateVolumeResponse, error)
}

type external struct{ service EnvironmentService }

func (e external) Connect(context.Context, *v1alpha1.Volume) (managed.TypedExternalClient[*v1alpha1.Volume], error) {
	return e, nil
}

func request(p v1alpha1.VolumeParameters) (*pb.CreateVolumeRequest, error) {
	r := &pb.CreateVolumeRequest{
		Uid: string(p.UID), PoolUid: string(p.PoolUID), IdentityUid: string(p.IdentityUID), CapacityBytes: p.CapacityBytes,
	}
	switch p.Purpose {
	case "Workspace":
		r.Purpose = volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE
	case "HarnessStore":
		r.Purpose = volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE
	default:
		return nil, fmt.Errorf("unknown Volume purpose %q", p.Purpose)
	}
	switch p.Layout {
	case "DirectoryTree":
		r.Layout = volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE
	case "RawDiskImage":
		r.Layout = volumepb.VolumeLayout_VOLUME_LAYOUT_RAW_DISK_IMAGE
	case "BlockFilesystem":
		r.Layout = volumepb.VolumeLayout_VOLUME_LAYOUT_BLOCK_FILESYSTEM
	default:
		return nil, fmt.Errorf("unknown Volume layout %q", p.Layout)
	}
	return r, nil
}

func (e external) Observe(ctx context.Context, cr *v1alpha1.Volume) (managed.ExternalObservation, error) {
	// A declaration's removal never calls the backend, even if its record is still provisioning.
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{}, nil
	}
	want, err := request(cr.Spec.ForProvider)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	response, err := e.service.GetVolume(ctx, &pb.GetVolumeRequest{Uid: want.Uid})
	if status.Code(err) == codes.NotFound && cr.Status.AtProvider.UID == "" {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, fmt.Errorf("get Volume %q: %w", want.Uid, err)
	}
	got := response.GetVolume()
	current := &pb.CreateVolumeRequest{
		Uid: got.GetUid(), PoolUid: got.GetPoolUid(), IdentityUid: got.GetIdentityUid(), CapacityBytes: got.GetCapacityBytes(),
		Purpose: got.GetPurpose(), Layout: got.GetLayout(),
	}
	if !proto.Equal(current, want) {
		return managed.ExternalObservation{}, fmt.Errorf("Volume %q does not match the declaration's immutable parameters", want.Uid)
	}
	if got.GetDeleting() {
		cr.SetConditions(xpv2.Unavailable().WithMessage("Agentplane Volume removal in progress"))
		return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}, nil
	}
	backing := got.GetKubernetes()
	if backing.GetState() == pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PROVISIONING && backing.GetClaimUid() == "" {
		// CreateVolume may have committed the row before confirming the claim. A create with the exact same UID
		// and parameters resumes allocation without charging the pool twice.
		return managed.ExternalObservation{}, nil
	}
	cr.Status.AtProvider.UID = got.GetUid()
	switch backing.GetState() {
	case pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_BOUND, pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PENDING:
		if backing.GetClaimUid() == "" {
			return managed.ExternalObservation{}, fmt.Errorf("Volume %q has no pinned claim UID", want.Uid)
		}
		// A storage class with WaitForFirstConsumer cannot bind until an Environment attaches the claim.
		cr.SetConditions(xpv2.Available())
	default:
		cr.SetConditions(xpv2.Unavailable().WithMessage("Agentplane Volume claim: " + backing.GetState().String()))
	}
	return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}, nil
}

func (e external) Create(ctx context.Context, cr *v1alpha1.Volume) (managed.ExternalCreation, error) {
	want, err := request(cr.Spec.ForProvider)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	_, err = e.service.CreateVolume(ctx, want)
	return managed.ExternalCreation{}, err
}

func (external) Update(context.Context, *v1alpha1.Volume) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, fmt.Errorf("Volume parameters are immutable")
}

func (external) Delete(context.Context, *v1alpha1.Volume) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (external) Disconnect(context.Context) error { return nil }

// Setup registers the Volume controller.
func Setup(mgr ctrl.Manager, service EnvironmentService) error {
	r := managed.NewReconciler(mgr, resource.ManagedKind(v1alpha1.VolumeGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.Volume](external{service}),
		managed.WithPollInterval(time.Minute),
		managed.WithDeterministicExternalName(true), // the Volume UID is explicit
		managed.WithCreationGracePeriod(0),
		managed.WithManagementPolicies(),
	)
	return ctrl.NewControllerManagedBy(mgr).Named("agentplane-volume").For(&v1alpha1.Volume{}).Complete(r)
}
