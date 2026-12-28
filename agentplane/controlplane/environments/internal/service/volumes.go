package service

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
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
	"k8s.io/apimachinery/pkg/util/validation"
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
	caller, ok := a.(auth.ServiceAdmission)
	if !ok || !s.serviceManagers.Has(caller.Caller.SPIFFEID) {
		return status.Error(codes.PermissionDenied, "environment manager required")
	}
	return nil
}

func volumeUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "volume UID required")
	}
	return id, nil
}

func (s *Service) CreateVolume(ctx context.Context, r *pb.CreateVolumeRequest) (*pb.CreateVolumeResponse, error) {
	if err := s.volumeManager(ctx); err != nil {
		return nil, err
	}
	id, err := volumeUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	v := recordstore.Volume{UID: id, Purpose: recordstore.VolumePurpose(r.Purpose), Kubernetes: recordstore.KubernetesVolume{StorageClass: r.StorageClass}, CapacityBytes: r.CapacityBytes, Layout: templatespec.VolumeLayout{Type: templatespec.VolumeLayoutType(r.Layout)}}
	if v.Purpose != recordstore.Workspace && v.Purpose != recordstore.HarnessStore {
		return nil, status.Error(codes.InvalidArgument, "expected Workspace or HarnessStore")
	}
	if v.CapacityBytes <= 0 {
		return nil, status.Error(codes.InvalidArgument, "positive capacity required")
	}
	if r.PoolUid != nil {
		if r.StorageClass != "" {
			return nil, status.Error(codes.InvalidArgument, "storage class comes from the pool")
		}
		v.PoolUID, err = poolUID(*r.PoolUid)
		if err != nil {
			return nil, err
		}
	} else if len(validation.IsDNS1123Subdomain(v.Kubernetes.StorageClass)) != 0 {
		return nil, status.Error(codes.InvalidArgument, "storage pool or storage class required")
	}
	switch v.Layout.Type {
	case templatespec.DirectoryTree:
	case templatespec.RawDiskImage, templatespec.BlockFilesystem:
		v.Layout.Filesystem = "ext4"
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported volume layout")
	}
	if r.PoolUid != nil {
		v, err = s.records.CreatePoolVolume(ctx, v, s.kubernetesStorageCluster)
	} else {
		v, err = s.records.CreateVolume(ctx, v)
	}
	if errors.Is(err, recordstore.ErrVolumeConflict) {
		return nil, status.Error(codes.AlreadyExists, "volume UID already used")
	}
	if err != nil {
		if r.PoolUid != nil {
			return nil, poolError(ctx, err)
		}
		return nil, rpcerror.Fail(ctx, codes.Internal, "recording volume failed", err)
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
	return &pb.CreateVolumeResponse{Volume: volume}, nil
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
	out := &pb.Volume{Request: &pb.CreateVolumeRequest{Uid: id.String(), Purpose: string(v.Purpose), Layout: string(v.Layout.Type), StorageClass: v.Kubernetes.StorageClass, CapacityBytes: v.CapacityBytes}, Namespace: s.namespace, ClaimName: "volume-" + id.String(), BackingState: string(volumebacking.Provisioning)}
	out.EnvironmentUid, out.EnvironmentName, out.Deleting, err = s.records.VolumeReservation(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "volume not found")
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "reading volume reservation failed", err)
	}
	if pin != nil {
		if pin.Namespace != s.namespace {
			return nil, status.Error(codes.FailedPrecondition, "claim outside managed namespace")
		}
		out.ClaimName = pin.Name
		out.ClaimUid = pin.UID
		state, _ := volumebacking.CheckClaim(ctx, s.objects, *pin)
		out.BackingState = string(state)
	}
	if v.PoolUID != uuid.Nil {
		out.PoolUid = new(v.PoolUID.String())
		if !v.LegacyPoolAssignment {
			out.Request.PoolUid = out.PoolUid
		}
	}
	out.Backing = &pb.Volume_Kubernetes{Kubernetes: &pb.KubernetesVolumeBacking{StorageClass: v.Kubernetes.StorageClass, Namespace: out.Namespace, ClaimName: out.ClaimName, ClaimUid: out.ClaimUid, State: out.BackingState}}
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
	ids, err := s.records.VolumeIDs(ctx, after, page+1)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "listing volumes failed", err)
	}
	out := new(pb.ListVolumesResponse)
	if len(ids) > page {
		ids = ids[:page]
		out.NextAfterUid = ids[page-1].String()
	}
	for _, id := range ids {
		v, err := s.readVolume(ctx, id)
		if status.Code(err) == codes.NotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		out.Volumes = append(out.Volumes, v)
	}
	return out, nil
}

func (s *Service) DeleteVolume(ctx context.Context, r *pb.DeleteVolumeRequest) (*pb.DeleteVolumeResponse, error) {
	if err := s.volumeManager(ctx); err != nil {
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
	if err := s.records.BeginVolumeDeletion(ctx, id); err != nil {
		if errors.Is(err, recordstore.ErrRetainedStore) {
			return nil, status.Error(codes.FailedPrecondition, "a retained Session requires this HarnessStore")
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
	state, err := volumebacking.CheckClaim(ctx, s.objects, *pin)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "PVC state unconfirmed", err)
	}
	switch state {
	case volumebacking.Replaced:
		return nil, status.Error(codes.FailedPrecondition, "PVC was replaced; original pin retained")
	case volumebacking.Terminating, volumebacking.Missing:
	default:
		uid := types.UID(pin.UID)
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: pin.Name, Namespace: pin.Namespace}}
		if err := s.objects.Delete(ctx, pvc, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) {
			return nil, status.Error(codes.Unavailable, "PVC deletion unconfirmed")
		}
	}
	if state != volumebacking.Missing {
		// PVC protection can keep a detached claim visible briefly after DELETE.
		// Retry only the uncached read, never the destructive request.
		err := wait.ExponentialBackoffWithContext(ctx, retry.DefaultBackoff, func(ctx context.Context) (bool, error) {
			var readErr error
			state, readErr = volumebacking.CheckClaim(ctx, s.objects, *pin)
			return state == volumebacking.Missing || state == volumebacking.Replaced, readErr
		})
		if err != nil || state == volumebacking.Replaced {
			slog.WarnContext(ctx, "Volume claim removal unconfirmed", "volume_uid", id, "claim_uid", pin.UID, "state", state, "error", err)
			switch state {
			case volumebacking.Replaced:
				return nil, status.Error(codes.FailedPrecondition, "PVC was replaced; original pin retained")
			case volumebacking.Terminating:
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
		return sendEnvironmentWatch(ctx, stream.Send, frame)
	}
	seen := make(map[string]*pb.Volume)
	for after := ""; ; {
		page, err := s.ListVolumes(ctx, &pb.ListVolumesRequest{AfterUid: after})
		if err != nil {
			return err
		}
		for _, v := range page.Volumes {
			seen[v.Request.Uid] = v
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
				if v.BackingState == string(volumebacking.Unknown) {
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

func (s *Service) AssignVolumePool(ctx context.Context, r *pb.AssignVolumePoolRequest) (*pb.AssignVolumePoolResponse, error) {
	if err := s.volumeManager(ctx); err != nil {
		return nil, err
	}
	id, err := volumeUID(r.GetVolumeUid())
	if err != nil {
		return nil, err
	}
	pool, err := poolUID(r.PoolUid)
	if err != nil {
		return nil, err
	}
	v, pin, err := s.records.Volume(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "volume not found")
	}
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Internal, "reading volume failed", err)
	}
	if pin == nil || pin.Namespace != s.namespace {
		return nil, status.Error(codes.FailedPrecondition, "no confirmed PVC in managed namespace")
	}
	var pvc corev1.PersistentVolumeClaim
	if err := s.objects.Get(ctx, client.ObjectKey{Namespace: pin.Namespace, Name: pin.Name}, &pvc); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "cannot verify pinned PVC", err)
	}
	if string(pvc.UID) != pin.UID || pvc.DeletionTimestamp != nil || pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != v.Kubernetes.StorageClass || pvc.Spec.Resources.Requests.Storage().Value() != v.CapacityBytes {
		return nil, status.Error(codes.FailedPrecondition, "PVC does not match active volume pin and request")
	}
	if err := s.records.AssignVolumePool(ctx, id, pool, s.kubernetesStorageCluster); err != nil {
		if errors.Is(err, recordstore.ErrVolumeConflict) {
			return nil, status.Error(codes.FailedPrecondition, "volume already assigned or deleting")
		}
		return nil, poolError(ctx, err)
	}
	out, err := s.readVolume(ctx, id)
	if err != nil {
		return nil, err
	}
	return &pb.AssignVolumePoolResponse{Volume: out}, nil
}
