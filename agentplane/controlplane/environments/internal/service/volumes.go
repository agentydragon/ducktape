package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (s *Service) volumeManager(ctx context.Context) error {
	a, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	switch caller := a.(type) {
	case auth.ServiceAdmission:
		return nil
	case auth.DelegatedServiceIdentityAdmission:
		method, _ := grpc.Method(ctx)
		switch method {
		case pb.EnvironmentService_GetVolume_FullMethodName, pb.EnvironmentService_ListVolumes_FullMethodName:
			if s.lifecycle.ActionAdmin(ctx, caller.EffectiveCaller.UID) {
				return nil
			}
		}
	}
	return status.Error(codes.PermissionDenied, "volume management requires a service or an Environments admin Action")
}

func volumeUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "volume UID required")
	}
	return id, nil
}

func (s *Service) CreateVolume(ctx context.Context, r *pb.CreateVolumeRequest) (*pb.CreateVolumeResponse, error) {
	caller, err := s.volumeMutationCaller(ctx)
	if err != nil {
		return nil, err
	}
	if caller != nil {
		if caller.GetUid() != r.GetIdentityUid() {
			return nil, status.Error(codes.PermissionDenied, "Volume create requires the caller's Identity UID")
		}
		if err := checkGrantedVolumeCreate(r); err != nil {
			return nil, err
		}
	}
	id, err := volumeUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	if r.Purpose != volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE && r.Purpose != volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE {
		return nil, status.Error(codes.InvalidArgument, "expected Workspace or HarnessStore")
	}
	v := recordstore.Volume{UID: id, Purpose: r.Purpose, CapacityBytes: r.CapacityBytes}
	if v.CapacityBytes <= 0 {
		return nil, status.Error(codes.InvalidArgument, "positive capacity required")
	}
	v.PoolUID, err = poolUID(r.GetPoolUid())
	if err != nil {
		return nil, err
	}
	if caller != nil {
		if err := s.lifecycle.CheckVolumeGrant(ctx, caller, resourcepb.VolumeAccess_OPERATION_CREATE, r.GetIdentityUid(), v.PoolUID.String()); err != nil {
			return nil, err
		}
		v.IdentityUID, err = volumeUID(caller.GetUid())
	} else {
		v.IdentityUID, err = s.volumeIdentity(ctx, r.GetIdentityUid())
	}
	if err != nil {
		return nil, err
	}
	switch r.Layout {
	case volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE:
		v.Layout.Type = environmentapi.DirectoryTree
	case volumepb.VolumeLayout_VOLUME_LAYOUT_RAW_DISK_IMAGE:
		v.Layout = environmentapi.VolumeLayout{Type: environmentapi.RawDiskImage, Filesystem: "ext4"}
	case volumepb.VolumeLayout_VOLUME_LAYOUT_BLOCK_FILESYSTEM:
		v.Layout = environmentapi.VolumeLayout{Type: environmentapi.BlockFilesystem, Filesystem: "ext4"}
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported volume layout")
	}
	v, err = s.records.CreateVolume(ctx, v)
	if errors.Is(err, recordstore.ErrVolumeConflict) {
		return nil, status.Error(codes.AlreadyExists, "volume UID already used")
	}
	if err != nil {
		return nil, poolError(ctx, err)
	}
	if _, err := volumebacking.Provision(ctx, s.records, s.objects, s.objects, s.namespace, v); err != nil {
		if errors.Is(err, recordstore.ErrVolumeConflict) {
			return nil, status.Error(codes.FailedPrecondition, "cannot establish volume claim ownership")
		}
		return nil, status.Error(codes.Unavailable, "PVC provisioning unconfirmed; retry with the same volume UID")
	}
	volume, err := s.readVolume(ctx, id)
	if err != nil {
		return nil, err
	}
	if caller != nil && volume.GetIdentityUid() != caller.GetUid() {
		return nil, status.Error(codes.PermissionDenied, "Volume no longer belongs to the caller's Identity")
	}
	return &pb.CreateVolumeResponse{Volume: volume}, nil
}

// volumeIdentity accepts only a live Identity. An Identity created just before the Volume may take a moment to reach
// this replica.
func (s *Service) volumeIdentity(ctx context.Context, raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.UUID{}, status.Error(codes.InvalidArgument, "Identity UID must be a UUID")
	}
	access, err := s.managementAccess()
	if err != nil {
		return uuid.UUID{}, err
	}
	if _, err := access.WaitForIdentityName(ctx, id.String()); err != nil {
		return uuid.UUID{}, managementError(ctx, err)
	}
	return id, nil
}

func (s *Service) GetVolume(ctx context.Context, r *pb.GetVolumeRequest) (*pb.GetVolumeResponse, error) {
	if err := s.volumeManager(ctx); err != nil {
		return nil, err
	}
	id, err := volumeUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	volume, err := s.readVolume(ctx, id)
	if err != nil {
		return nil, err
	}
	return &pb.GetVolumeResponse{Volume: volume}, nil
}

func (s *Service) readVolume(ctx context.Context, id uuid.UUID) (*pb.Volume, error) {
	v, pin, err := s.records.Volume(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "volume not found")
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "reading volume failed", err)
	}
	environmentUID, deleting, err := s.records.VolumeReservation(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "volume not found")
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "reading volume reservation failed", err)
	}
	return s.projectVolume(ctx, v, pin, environmentUID, deleting)
}

func (s *Service) projectVolume(ctx context.Context, v recordstore.Volume, pin *recordstore.ClaimPin, environmentUID string, deleting bool) (*pb.Volume, error) {
	id := v.UID.String()
	backing := &pb.KubernetesVolumeBacking{
		StorageClass: v.PoolStorageClass, Namespace: s.namespace, ClaimName: "volume-" + id,
		State: pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PROVISIONING,
	}
	out := &pb.Volume{
		Uid: id, PoolUid: v.PoolUID.String(), IdentityUid: v.IdentityUID.String(), Purpose: v.Purpose,
		EnvironmentUid: environmentUID, Deleting: deleting,
		CapacityBytes: v.CapacityBytes, Backing: &pb.Volume_Kubernetes{Kubernetes: backing},
	}
	switch v.Layout.Type {
	case environmentapi.DirectoryTree:
		out.Layout = volumepb.VolumeLayout_VOLUME_LAYOUT_DIRECTORY_TREE
	case environmentapi.RawDiskImage:
		out.Layout = volumepb.VolumeLayout_VOLUME_LAYOUT_RAW_DISK_IMAGE
	case environmentapi.BlockFilesystem:
		out.Layout = volumepb.VolumeLayout_VOLUME_LAYOUT_BLOCK_FILESYSTEM
	default:
		return nil, status.Error(codes.Internal, "unknown stored volume layout")
	}
	if pin != nil {
		if pin.Namespace != s.namespace {
			return nil, status.Error(codes.FailedPrecondition, "claim outside managed namespace")
		}
		backing.ClaimName = pin.Name
		backing.ClaimUid = pin.UID
		backing.State, _ = volumebacking.CheckClaim(ctx, s.objects, *pin)
	}
	return out, nil
}

func (s *Service) ListVolumes(ctx context.Context, r *pb.ListVolumesRequest) (*pb.ListVolumesResponse, error) {
	if err := s.volumeManager(ctx); err != nil {
		return nil, err
	}
	var after uuid.UUID
	if r.GetAfterUid() != "" {
		id, err := volumeUID(r.AfterUid)
		if err != nil {
			return nil, err
		}
		after = id
	}
	const page = 32
	rows, next, err := s.records.VolumePage(ctx, after, page)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "listing volumes failed", err)
	}
	out := &pb.ListVolumesResponse{NextAfterUid: next}
	for _, row := range rows {
		v, err := s.projectVolume(ctx, row.Volume, row.Claim, row.EnvironmentUID, row.Deleting)
		if err != nil {
			return nil, err
		}
		out.Volumes = append(out.Volumes, v)
	}
	return out, nil
}

func (s *Service) DeleteVolume(ctx context.Context, r *pb.DeleteVolumeRequest) (*pb.DeleteVolumeResponse, error) {
	caller, err := s.volumeMutationCaller(ctx)
	if err != nil {
		return nil, err
	}
	id, err := volumeUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	v, pin, err := s.records.Volume(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return &pb.DeleteVolumeResponse{}, nil
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "reading volume failed", err)
	}
	if caller != nil {
		if err := s.lifecycle.CheckVolumeGrant(ctx, caller, resourcepb.VolumeAccess_OPERATION_DELETE, v.IdentityUID.String(), v.PoolUID.String()); err != nil {
			return nil, err
		}
	}
	if pin == nil {
		started, err := s.records.ClaimProvisioningStarted(ctx, id)
		if err != nil {
			return nil, rpcerror.Fail(ctx, codes.Internal, "checking PVC allocation failed", err)
		}
		if !started {
			return nil, status.Error(codes.FailedPrecondition, "no confirmed PVC in managed namespace")
		}
		pin, err = volumebacking.Provision(ctx, s.records, s.objects, s.objects, s.namespace, v)
		if errors.Is(err, recordstore.ErrVolumeAllocationInProgress) {
			return nil, status.Error(codes.Unavailable, "PVC allocation is still in progress; retry deletion")
		}
		if err != nil {
			return nil, rpcerror.Fail(ctx, codes.Unavailable, "PVC allocation recovery unconfirmed; retry deletion", err)
		}
	}
	if pin.Namespace != s.namespace {
		return nil, status.Error(codes.FailedPrecondition, "no confirmed PVC in managed namespace")
	}
	// A claim with the pinned UID never comes back, so a missing one stays missing.
	state, err := volumebacking.CheckClaim(ctx, s.objects, *pin)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "PVC state unconfirmed", err)
	}
	claimMissing := state == pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING
	if caller != nil {
		err = s.records.BeginOwnedVolumeDeletion(ctx, id, v.IdentityUID, claimMissing)
	} else {
		err = s.records.BeginVolumeDeletion(ctx, id, claimMissing)
	}
	if err != nil {
		if errors.Is(err, recordstore.ErrVolumeIdentity) {
			return nil, status.Error(codes.PermissionDenied, "Volume no longer belongs to the caller's Identity")
		}
		if errors.Is(err, recordstore.ErrRetainedStore) {
			return nil, status.Error(codes.FailedPrecondition, "an open Session requires this HarnessStore; close or archive it first")
		}
		if errors.Is(err, recordstore.ErrHarnessStoreIndexUnavailable) {
			return nil, status.Error(codes.Unavailable, "retry HarnessStore deletion after Dispatcher migrations finish")
		}
		if errors.Is(err, recordstore.ErrVolumeConflict) {
			return nil, status.Error(codes.FailedPrecondition, "volume attached or retired")
		}
		if errors.Is(err, recordstore.ErrVolumeAllocationInProgress) {
			return nil, status.Error(codes.Unavailable, "PVC allocation is still in progress; retry deletion")
		}
		return nil, status.Error(codes.Internal, "reserving volume deletion failed")
	}
	switch state {
	case pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_REPLACED:
		return nil, status.Error(codes.FailedPrecondition, "PVC was replaced; original pin retained")
	case pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_TERMINATING, pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING:
	default:
		uid := types.UID(pin.UID)
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: pin.Name, Namespace: pin.Namespace}}
		if err := s.objects.Delete(ctx, pvc, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) {
			return nil, status.Error(codes.Unavailable, "PVC deletion unconfirmed")
		}
	}
	if state != pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING {
		// PVC protection can keep a detached claim visible briefly after DELETE.
		// Retry only the uncached read, never the destructive request.
		err := wait.ExponentialBackoffWithContext(ctx, retry.DefaultBackoff, func(ctx context.Context) (bool, error) {
			var readErr error
			state, readErr = volumebacking.CheckClaim(ctx, s.objects, *pin)
			return state == pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_MISSING || state == pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_REPLACED, readErr
		})
		if err != nil || state == pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_REPLACED {
			slog.WarnContext(ctx, "Volume claim removal unconfirmed", "volume_uid", id, "claim_uid", pin.UID, "state", state, "error", err)
			switch state {
			case pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_REPLACED:
				return nil, status.Error(codes.FailedPrecondition, "PVC was replaced; original pin retained")
			case pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_TERMINATING:
				return nil, status.Error(codes.Unavailable, "PVC still terminating; retry deletion")
			default:
				return nil, status.Error(codes.Unavailable, "PVC removal unconfirmed; retry deletion")
			}
		}
	}
	if err := s.records.RetireVolume(ctx, id); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "retiring volume failed", err)
	}
	return &pb.DeleteVolumeResponse{}, nil
}

// WatchVolumes subscribes before listing. Both sources are hints: always
// re-read the volume and its pinned claim before sending an update.
func (s *Service) WatchVolumes(_ *pb.WatchVolumesRequest, stream grpc.ServerStreamingServer[pb.WatchVolumesResponse]) error {
	ctx := stream.Context()
	if err := s.volumeManager(ctx); err != nil {
		return err
	}
	changed := newNameQueue()
	gap, stop, err := s.records.SubscribeVolumes(changed.add)
	if err != nil {
		return watchFailure(ctx, err)
	}
	defer stop()
	if err := s.records.Ready(); err != nil {
		return watchFailure(ctx, err)
	}
	claims, err := s.watchCollection(ctx, &corev1.PersistentVolumeClaimList{})
	if err != nil {
		return err
	}
	defer claims.Stop()
	send := func(frame *pb.WatchVolumesResponse) error {
		return sendEnvironmentWatch(ctx, s.watchWriteTimeout, stream.Send, frame)
	}
	seen := make(map[string]*pb.Volume)
	for after := ""; ; {
		page, err := s.ListVolumes(ctx, &pb.ListVolumesRequest{AfterUid: after})
		if err != nil {
			return err
		}
		for _, v := range page.Volumes {
			seen[v.Uid] = v
			if err := send(&pb.WatchVolumesResponse{Frame: &pb.WatchVolumesResponse_Upsert{Upsert: v}}); err != nil {
				return err
			}
		}
		after = page.NextAfterUid
		if after == "" {
			break
		}
	}
	if err := send(&pb.WatchVolumesResponse{Frame: &pb.WatchVolumesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}); err != nil {
		return err
	}
	recheck := time.NewTicker(s.collectionAuthInterval)
	defer recheck.Stop()
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-gap:
			return watchFailure(ctx, errors.New("volume notification gap"))
		case <-recheck.C:
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
			// A transient claim read failure need not produce a PVC event.
			// Retry only indeterminate rows; healthy inventory stays event-driven.
			for uid, v := range seen {
				if v.GetKubernetes().GetState() == pb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_UNKNOWN {
					changed.add(uid)
				}
			}
		case event, ok := <-claims.ResultChan():
			if !ok || event.Type == watch.Error {
				return watchFailure(ctx, errors.New("volume claim watch interrupted"))
			}
			if pvc, ok := event.Object.(*corev1.PersistentVolumeClaim); ok {
				if uid, found := strings.CutPrefix(pvc.Name, "volume-"); found {
					changed.add(uid)
				}
			}
		case <-changed.pending():
			for _, uid := range changed.take() {
				id, err := uuid.Parse(uid)
				if err != nil || id.String() != uid {
					continue
				}
				v, err := s.readVolume(ctx, id)
				frame := new(pb.WatchVolumesResponse)
				switch {
				case status.Code(err) == codes.NotFound:
					if seen[uid] == nil {
						continue
					}
					delete(seen, uid)
					frame.Frame = &pb.WatchVolumesResponse_Removed{Removed: &pb.VolumeRemoval{Uid: uid}}
				case err != nil:
					return err
				case proto.Equal(seen[uid], v):
					continue
				default:
					seen[uid] = v
					frame.Frame = &pb.WatchVolumesResponse_Upsert{Upsert: v}
				}
				if err := send(frame); err != nil {
					return err
				}
			}
		}
	}
}
