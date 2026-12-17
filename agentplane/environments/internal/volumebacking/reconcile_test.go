package volumebacking

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	pb "github.com/agentydragon/ducktape/agentplane/environments/provisioning"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestReconcileCreatesRetriesAndReportsPVC(t *testing.T) {
	ctx := t.Context()
	kube := pvcClient(t)
	desired := desiredVolume()
	first, err := Create(ctx, kube, "managed", desired)
	if err != nil {
		t.Fatal(err)
	}
	got := first.GetPresent()
	created := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	if first.GetVolumeUid() != desired.GetVolumeUid() || got == nil ||
		got.GetUid() != "uid-"+"volume-"+desired.VolumeUid || got.GetPhase() != pb.ObservedPVC_PHASE_PENDING ||
		got.GetCreatedUnixNano() != created.UnixNano() || got.GetCapacityBytes() != 0 {
		t.Fatalf("create report = %v", first)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := kube.Get(ctx, client.ObjectKey{Namespace: "managed", Name: "volume-" + desired.VolumeUid}, &pvc); err != nil {
		t.Fatal(err)
	}
	if pvc.Annotations[provisionAnnotation] != desired.GetProvisionId() || pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != desired.GetStorageClass() {
		t.Fatalf("created PVC = %+v", pvc)
	}
	pvc.Status.Phase = corev1.ClaimBound
	pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("2Gi")}
	if err := kube.Status().Update(ctx, &pvc); err != nil {
		t.Fatal(err)
	}
	second, err := Create(ctx, kube, "managed", desired)
	if err != nil || second.GetPresent().GetUid() != got.GetUid() || second.GetPresent().GetPhase() != pb.ObservedPVC_PHASE_BOUND ||
		second.GetPresent().GetCapacityBytes() != 2<<30 {
		t.Fatalf("retry report = %v, %v", second, err)
	}
}

func TestReconcileRefusesForeignAllocationAndSkipsCreateForPins(t *testing.T) {
	ctx := t.Context()
	kube := pvcClient(t)
	desired := desiredVolume()
	foreign := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: "managed", Name: "volume-" + desired.VolumeUid, Annotations: map[string]string{provisionAnnotation: uuid.NewString()},
	}}
	if err := kube.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, kube, "managed", desired); !errors.Is(err, recordstore.ErrVolumeConflict) {
		t.Fatalf("foreign collision = %v", err)
	}

	missing, err := Get(ctx, kube, "managed", uuid.NewString())
	if err != nil || missing.GetMissing() == nil {
		t.Fatalf("missing: %v %v", missing, err)
	}
}

func TestReconcileDeletesOnlyPinnedUIDAndReportsTermination(t *testing.T) {
	ctx := t.Context()
	kube := pvcClient(t)
	desired := desiredVolume()

	created := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: "managed", Name: "volume-" + desired.VolumeUid, UID: types.UID("replacement-uid"),
		Finalizers: []string{"test.example/hold"}, CreationTimestamp: metav1.NewTime(created),
	}}
	pvc.Status.Phase = corev1.ClaimBound
	pvc.Status.Capacity = corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("3Gi")}
	if err := kube.Create(ctx, pvc); err != nil {
		t.Fatal(err)
	}
	if err := Delete(ctx, kube, "managed", desired.VolumeUid, "pinned-uid"); !errors.Is(err, recordstore.ErrVolumeConflict) {
		t.Fatalf("wrong uid: %v", err)
	}
	var unchanged corev1.PersistentVolumeClaim
	if err := kube.Get(ctx, client.ObjectKeyFromObject(pvc), &unchanged); err != nil || !unchanged.DeletionTimestamp.IsZero() {
		t.Fatalf("replacement was deleted: %v, %v", unchanged, err)
	}

	if err := Delete(ctx, kube, "managed", desired.VolumeUid, "replacement-uid"); err != nil {
		t.Fatal(err)
	}
	report, err := Get(ctx, kube, "managed", desired.VolumeUid)
	if err != nil || report.GetPresent().GetUid() != "replacement-uid" || !report.GetPresent().GetTerminating() ||
		report.GetPresent().GetCreatedUnixNano() != created.UnixNano() || report.GetPresent().GetCapacityBytes() != 3<<30 {
		t.Fatalf("pinned delete report = %v, %v", report, err)
	}
	if err := kube.Get(ctx, client.ObjectKeyFromObject(pvc), &unchanged); err != nil || unchanged.UID != pvc.UID || unchanged.DeletionTimestamp.IsZero() {
		t.Fatalf("guarded delete state = %v, %v", unchanged, err)
	}
}

func TestReconcileUIDPreconditionProtectsReplacementDuringDelete(t *testing.T) {
	ctx := t.Context()
	kube := pvcClient(t)
	desired := desiredVolume()
	original := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: "managed", Name: "volume-" + desired.VolumeUid, UID: types.UID("original-uid"),
	}}
	if err := kube.Create(ctx, original); err != nil {
		t.Fatal(err)
	}
	writer := &replacementOnDelete{Client: kube}
	if err := Delete(ctx, writer, "managed", desired.VolumeUid, "original-uid"); err == nil {
		t.Fatal("delete after a concurrent replacement succeeded")
	}
	var replacement corev1.PersistentVolumeClaim
	if err := kube.Get(ctx, client.ObjectKeyFromObject(original), &replacement); err != nil || replacement.UID != "replacement-uid" {
		t.Fatalf("replacement after guarded delete = %v, %v", &replacement, err)
	}
}

func desiredVolume() *pb.DesiredVolume {
	volumeID, provisionID := uuid.NewString(), uuid.NewString()
	return &pb.DesiredVolume{
		VolumeUid: volumeID, Purpose: "Workspace", StorageClass: "fast-ssd", CapacityBytes: 1 << 30,
		Layout:      "DirectoryTree",
		ProvisionId: provisionID,
	}
}

func pvcClient(t *testing.T) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	created := metav1.NewTime(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	return fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&corev1.PersistentVolumeClaim{}).
		WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, next client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if pvc, ok := obj.(*corev1.PersistentVolumeClaim); ok {
				if pvc.UID == "" {
					pvc.UID = types.UID("uid-" + pvc.Name)
				}
				if pvc.CreationTimestamp.IsZero() {
					pvc.CreationTimestamp = created
				}
			}
			return next.Create(ctx, obj, opts...)
		}}).Build()
}

type replacementOnDelete struct {
	client.Client
	done bool
}

func (c *replacementOnDelete) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if !c.done {
		c.done = true
		key := client.ObjectKeyFromObject(obj)
		var current corev1.PersistentVolumeClaim
		if err := c.Client.Get(ctx, key, &current); err != nil {
			return err
		}
		if err := c.Client.Delete(ctx, &current); err != nil {
			return err
		}
		replacement := current.DeepCopy()
		replacement.UID = "replacement-uid"
		replacement.ResourceVersion = ""
		replacement.DeletionTimestamp = nil
		if err := c.Client.Create(ctx, replacement); err != nil {
			return err
		}
		var uid *types.UID
		for _, opt := range opts {
			if preconditions, ok := opt.(client.Preconditions); ok {
				uid = preconditions.UID
			}
		}
		if uid == nil {
			return c.Client.Delete(ctx, replacement)
		}
		if *uid != replacement.UID {
			return errors.New("PVC UID precondition rejected concurrent replacement")
		}
	}
	return c.Client.Delete(ctx, obj, opts...)
}
