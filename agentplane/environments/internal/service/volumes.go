package service

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/volumebacking"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	pb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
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

func (s *Service) CreateVolume(ctx context.Context, r *pb.CreateVolumeRequest) (*pb.Volume, error) {
	if err := s.volumeManager(ctx); err != nil {
		return nil, err
	}
	id, err := volumeUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	v := recordstore.Volume{UID: id, Purpose: recordstore.VolumePurpose(r.Purpose), StorageClass: r.StorageClass, CapacityBytes: r.CapacityBytes, Layout: templatespec.VolumeLayout{Type: templatespec.VolumeLayoutType(r.Layout)}}
	if v.Purpose != recordstore.Workspace && v.Purpose != recordstore.HarnessStore {
		return nil, status.Error(codes.InvalidArgument, "expected Workspace or HarnessStore")
	}
	if len(validation.IsDNS1123Subdomain(v.StorageClass)) != 0 || v.CapacityBytes <= 0 {
		return nil, status.Error(codes.InvalidArgument, "storage class and positive capacity required")
	}
	mode := corev1.PersistentVolumeFilesystem
	switch v.Layout.Type {
	case templatespec.DirectoryTree:
	case templatespec.RawDiskImage, templatespec.BlockFilesystem:
		v.Layout.Filesystem = "ext4"
		if v.Layout.Type == templatespec.BlockFilesystem {
			mode = corev1.PersistentVolumeBlock
		}
	default:
		return nil, status.Error(codes.InvalidArgument, "unsupported volume layout")
	}
	created, err := s.records.CreateVolume(ctx, v)
	if errors.Is(err, recordstore.ErrVolumeConflict) {
		return nil, status.Error(codes.AlreadyExists, "volume UID already used")
	}
	if err != nil {
		return nil, status.Error(codes.Internal, "recording volume failed")
	}
	if created {
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "volume-" + id.String(), Namespace: s.namespace}, Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &v.StorageClass, VolumeMode: &mode, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: *resource.NewQuantity(v.CapacityBytes, resource.BinarySI)}},
		}}
		if err := s.objects.Create(ctx, pvc); err != nil {
			return nil, status.Error(codes.Unavailable, "PVC creation unconfirmed; inspect the volume before retrying")
		}
		pin := recordstore.ClaimPin{Namespace: pvc.Namespace, Name: pvc.Name, UID: string(pvc.UID)}
		if err := s.records.PinClaim(ctx, id, pin); err != nil {
			return nil, status.Error(codes.Internal, "PVC created but pin unconfirmed")
		}
	}
	return s.readVolume(ctx, id)
}

func (s *Service) GetVolume(ctx context.Context, r *pb.GetVolumeRequest) (*pb.Volume, error) {
	if err := s.volumeManager(ctx); err != nil {
		return nil, err
	}
	id, err := volumeUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	return s.readVolume(ctx, id)
}

func (s *Service) readVolume(ctx context.Context, id uuid.UUID) (*pb.Volume, error) {
	v, pin, err := s.records.Volume(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, status.Error(codes.NotFound, "volume not found")
	}
	if err != nil {
		return nil, status.Error(codes.Internal, "reading volume failed")
	}
	out := &pb.Volume{Request: &pb.CreateVolumeRequest{Uid: id.String(), Purpose: string(v.Purpose), Layout: string(v.Layout.Type), StorageClass: v.StorageClass, CapacityBytes: v.CapacityBytes}, Namespace: s.namespace, ClaimName: "volume-" + id.String(), BackingState: string(volumebacking.Provisioning)}
	if pin != nil {
		if pin.Namespace != s.namespace {
			return nil, status.Error(codes.FailedPrecondition, "claim outside managed namespace")
		}
		out.ClaimName = pin.Name
		out.ClaimUid = pin.UID
		state, _ := volumebacking.CheckClaim(ctx, s.objects, *pin)
		out.BackingState = string(state)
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
	ids, err := s.records.VolumeIDs(ctx, after, page+1)
	if err != nil {
		return nil, status.Error(codes.Internal, "listing volumes failed")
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

func (s *Service) DeleteVolume(ctx context.Context, r *pb.DeleteVolumeRequest) (*emptypb.Empty, error) {
	if err := s.volumeManager(ctx); err != nil {
		return nil, err
	}
	id, err := volumeUID(r.GetUid())
	if err != nil {
		return nil, err
	}
	_, pin, err := s.records.Volume(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return &emptypb.Empty{}, nil
	}
	if err != nil {
		return nil, status.Error(codes.Internal, "reading volume failed")
	}
	if pin == nil || pin.Namespace != s.namespace {
		return nil, status.Error(codes.FailedPrecondition, "no confirmed PVC in managed namespace")
	}
	if err := s.records.BeginVolumeDeletion(ctx, id); err != nil {
		if errors.Is(err, recordstore.ErrVolumeConflict) {
			return nil, status.Error(codes.FailedPrecondition, "volume attached or retired")
		}
		return nil, status.Error(codes.Internal, "reserving volume deletion failed")
	}
	state, err := volumebacking.CheckClaim(ctx, s.objects, *pin)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "PVC state unconfirmed")
	}
	switch state {
	case volumebacking.Replaced:
		return nil, status.Error(codes.FailedPrecondition, "PVC was replaced; original pin retained")
	case volumebacking.Terminating:
		return nil, status.Error(codes.Unavailable, "PVC still terminating; retry deletion")
	case volumebacking.Missing:
	default:
		uid := types.UID(pin.UID)
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: pin.Name, Namespace: pin.Namespace}}
		if err := s.objects.Delete(ctx, pvc, client.Preconditions{UID: &uid}); err != nil && !apierrors.IsNotFound(err) {
			return nil, status.Error(codes.Unavailable, "PVC deletion unconfirmed")
		}
		if state, err := volumebacking.CheckClaim(ctx, s.objects, *pin); err != nil || state != volumebacking.Missing {
			return nil, status.Error(codes.Unavailable, "PVC removal unconfirmed; retry deletion")
		}
	}
	if err := s.records.RetireVolume(ctx, id); err != nil {
		return nil, status.Error(codes.Internal, "retiring volume failed")
	}
	return &emptypb.Empty{}, nil
}
