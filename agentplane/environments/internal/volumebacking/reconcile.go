package volumebacking

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func observation(namespace, uid string) *pb.Volume {
	return &pb.Volume{VolumeUid: uid, ClaimNamespace: namespace, ClaimName: "volume-" + uid}
}

func Get(ctx context.Context, reader client.Reader, namespace, uid string) (*pb.Volume, error) {
	result := observation(namespace, uid)
	var pvc corev1.PersistentVolumeClaim
	if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: result.ClaimName}, &pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return missingReport(result), nil
		}
		return nil, err
	}
	return presentReport(result, &pvc)
}

func Delete(ctx context.Context, objects client.Client, namespace, uid, expected string) error {
	var pvc corev1.PersistentVolumeClaim
	if err := objects.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "volume-" + uid}, &pvc); err != nil {
		return client.IgnoreNotFound(err)
	}
	if expected == "" || string(pvc.UID) != expected {
		return recordstore.ErrVolumeConflict
	}
	return client.IgnoreNotFound(objects.Delete(ctx, &pvc, client.Preconditions{UID: &pvc.UID}))
}

func Create(ctx context.Context, objects client.Client, namespace string, v *pb.DesiredVolume) (*pb.Volume, error) {
	if err := validateDesired(v); err != nil {
		return nil, err
	}
	expected, err := desiredPVC(namespace, v)
	if err != nil {
		return nil, err
	}
	pvc, err := createOrRecover(ctx, objects, objects, expected)
	if err != nil {
		return nil, err
	}
	return presentReport(observation(namespace, v.VolumeUid), pvc)
}

func validateDesired(v *pb.DesiredVolume) error {
	if v == nil {
		return fmt.Errorf("desired volume is required")
	}
	id, err := uuid.Parse(v.GetVolumeUid())
	if err != nil || id == uuid.Nil || id.String() != v.GetVolumeUid() {
		return fmt.Errorf("expected canonical volume UID")
	}
	if v.GetPurpose() != "Workspace" && v.GetPurpose() != "HarnessStore" {
		return fmt.Errorf("unsupported volume purpose %q", v.GetPurpose())
	}
	if len(validation.IsDNS1123Subdomain(v.GetStorageClass())) != 0 || v.GetCapacityBytes() <= 0 {
		return fmt.Errorf("storage class and positive capacity are required")
	}
	if v.GetLayout() != "DirectoryTree" && v.GetLayout() != "RawDiskImage" && v.GetLayout() != "BlockFilesystem" {
		return fmt.Errorf("unsupported volume layout %q", v.GetLayout())
	}
	return nil
}

func desiredPVC(namespace string, v *pb.DesiredVolume) (*corev1.PersistentVolumeClaim, error) {
	provisionID, err := uuid.Parse(v.GetProvisionId())
	if err != nil || provisionID == uuid.Nil || provisionID.String() != v.GetProvisionId() {
		return nil, fmt.Errorf("expected canonical PVC provision ID")
	}
	mode := corev1.PersistentVolumeFilesystem
	if v.GetLayout() == "BlockFilesystem" {
		mode = corev1.PersistentVolumeBlock
	}
	return provisionedPVC(namespace, "volume-"+v.VolumeUid, provisionID.String(), v.GetStorageClass(), v.GetCapacityBytes(), mode), nil
}

func provisionedPVC(namespace, name, provisionID, storageClass string, capacity int64, mode corev1.PersistentVolumeMode) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: namespace,
			Annotations: map[string]string{provisionAnnotation: provisionID},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			StorageClassName: &storageClass, VolumeMode: &mode,
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{
				corev1.ResourceStorage: *resource.NewQuantity(capacity, resource.BinarySI),
			}},
		},
	}
}

func createOrRecover(ctx context.Context, reader client.Reader, writer client.Writer, expected *corev1.PersistentVolumeClaim) (*corev1.PersistentVolumeClaim, error) {
	key := client.ObjectKeyFromObject(expected)
	want := expected.DeepCopy()
	if err := writer.Create(ctx, expected); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("create PVC %s: %w", key, err)
		}
		found := new(corev1.PersistentVolumeClaim)
		if err := reader.Get(ctx, key, found); err != nil {
			return nil, fmt.Errorf("recover PVC create %s: %w", key, err)
		}
		if !matchesProvision(found, want) {
			return nil, recordstore.ErrVolumeConflict
		}
		return found, nil
	}
	if !matchesProvision(expected, want) {
		return nil, recordstore.ErrVolumeConflict
	}
	return expected, nil
}

func matchesProvision(pvc, expected *corev1.PersistentVolumeClaim) bool {
	spec, want := pvc.Spec, expected.Spec
	if pvc.UID == "" || client.ObjectKeyFromObject(pvc) != client.ObjectKeyFromObject(expected) || !pvc.DeletionTimestamp.IsZero() || len(pvc.OwnerReferences) != 0 ||
		pvc.Annotations[provisionAnnotation] == "" || pvc.Annotations[provisionAnnotation] != expected.Annotations[provisionAnnotation] ||
		spec.StorageClassName == nil || want.StorageClassName == nil || *spec.StorageClassName != *want.StorageClassName ||
		spec.VolumeMode == nil || want.VolumeMode == nil || *spec.VolumeMode != *want.VolumeMode ||
		spec.Resources.Requests.Storage() == nil || want.Resources.Requests.Storage() == nil || !spec.Resources.Requests.Storage().Equal(*want.Resources.Requests.Storage()) ||
		len(spec.AccessModes) != 1 || len(want.AccessModes) != 1 || spec.AccessModes[0] != want.AccessModes[0] ||
		spec.Selector != nil || spec.VolumeName != "" || spec.DataSource != nil || spec.DataSourceRef != nil || spec.VolumeAttributesClassName != nil ||
		len(spec.Resources.Requests) != 1 || len(spec.Resources.Limits) != 0 ||
		len(want.Resources.Requests) != 1 || len(want.Resources.Limits) != 0 {
		return false
	}
	return true
}

func missingReport(report *pb.Volume) *pb.Volume {
	report.Observation = &pb.Volume_Missing{Missing: &pb.PVCNotFound{}}
	return report
}

func presentReport(report *pb.Volume, pvc *corev1.PersistentVolumeClaim) (*pb.Volume, error) {
	if pvc.UID == "" {
		return nil, fmt.Errorf("PVC %s/%s has no UID", pvc.Namespace, pvc.Name)
	}
	var phase pb.ObservedPVC_Phase
	switch pvc.Status.Phase {
	case "", corev1.ClaimPending:
		phase = pb.ObservedPVC_PHASE_PENDING
	case corev1.ClaimBound:
		phase = pb.ObservedPVC_PHASE_BOUND
	case corev1.ClaimLost:
		phase = pb.ObservedPVC_PHASE_LOST
	default:
		return nil, fmt.Errorf("PVC %s/%s has unrecognized phase %q", pvc.Namespace, pvc.Name, pvc.Status.Phase)
	}
	var capacity int64
	if quantity, ok := pvc.Status.Capacity[corev1.ResourceStorage]; ok {
		capacity = quantity.Value()
	}
	var created int64
	if !pvc.CreationTimestamp.IsZero() {
		created = pvc.CreationTimestamp.Time.UnixNano()
	}
	report.Observation = &pb.Volume_Present{Present: &pb.ObservedPVC{
		Uid: string(pvc.UID), Phase: phase, Terminating: !pvc.DeletionTimestamp.IsZero(),
		CreatedUnixNano: created, CapacityBytes: capacity,
	}}
	return report, nil
}
