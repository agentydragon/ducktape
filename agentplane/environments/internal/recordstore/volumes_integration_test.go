package recordstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestVolumeRetryCannotRebindRecreatedClaim(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	v := Volume{UID: uuid.New(), StorageClass: "piraeus-ssd-local", CapacityBytes: 10 << 30, Purpose: HarnessStore, Layout: templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"}}
	if _, err := s.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}
	if got, pin, err := s.Volume(ctx, v.UID); err != nil || got != v || pin != nil {
		t.Fatalf("before binding: %+v %+v %v", got, pin, err)
	}
	p := ClaimPin{Namespace: "dev", Name: "data", UID: "first"}
	if err := s.PinClaim(ctx, v.UID, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := s.PinClaim(ctx, v.UID, p); err != nil {
		t.Fatal(err)
	}
	other := v
	other.Purpose = Workspace
	if _, err := s.CreateVolume(ctx, other); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("changed purpose: %v", err)
	}
	replacement := p
	replacement.UID = "second"
	if err := s.PinClaim(ctx, v.UID, replacement); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("replacement PVC: %v", err)
	}
	other = v
	other.StorageClass = "piraeus-hdd-local"
	if _, err := s.CreateVolume(ctx, other); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("changed class: %v", err)
	}
	other.UID = uuid.New()
	other.Purpose = Workspace
	other.CapacityBytes = 100 << 30
	if _, err := s.CreateVolume(ctx, other); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.Volume(ctx, other.UID); err != nil || got != other {
		t.Fatalf("workspace request: %+v %v", got, err)
	}
	if err := s.PinClaim(ctx, other.UID, p); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("duplicate claim: %v", err)
	}
	if err := s.PinClaim(ctx, other.UID, replacement); err != nil {
		t.Fatal(err)
	}
	if got, pin, err := s.Volume(ctx, v.UID); err != nil || got != v || pin == nil || *pin != p {
		t.Fatalf("original binding: %+v %+v %v", got, pin, err)
	}
}

func TestVolumeRejectsInconsistentLayout(t *testing.T) {
	s := openMigrated(t)
	for _, layout := range []templatespec.VolumeLayout{{Type: templatespec.DirectoryTree, Filesystem: "ext4"}, {Type: templatespec.BlockFilesystem}} {
		if _, err := s.CreateVolume(t.Context(), Volume{UID: uuid.New(), StorageClass: "piraeus-ssd-local", CapacityBytes: 10 << 30, Purpose: Workspace, Layout: layout}); err == nil {
			t.Fatalf("accepted %+v", layout)
		}
	}
}

func TestVolumeReservationsFollowSandboxLifetime(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	spec := templateSpec("state")
	spec.Pod = &corev1.PodTemplateSpec{}
	if _, err := s.CreateTemplate(ctx, testTemplate, spec, nil); err != nil {
		t.Fatal(err)
	}
	volume := Volume{UID: uuid.New(), Purpose: HarnessStore, Layout: spec.StateVolume.Layout, StorageClass: "fast", CapacityBytes: 1 << 30}
	if _, err := s.CreateVolume(ctx, volume); err != nil {
		t.Fatal(err)
	}
	pin := ClaimPin{Namespace: testNamespace, Name: "data", UID: "original"}
	if err := s.PinClaim(ctx, volume.UID, pin); err != nil {
		t.Fatal(err)
	}
	box := testSandbox("first", "", testTemplate, "")
	box.Spec.HarnessStoreUID = volume.UID.String()
	// This template has no workspace. Both the Sandbox and the first reservation must roll back.
	box.Spec.WorkspaceVolumeUID = uuid.NewString()
	if err := s.Create(ctx, box); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("unsupported workspace: %v", err)
	}
	box.Spec.WorkspaceVolumeUID = ""
	if err := s.Create(ctx, box); err != nil {
		t.Fatal(err)
	}
	if !get(t, s, box).Spec.ScopeRuntimeState {
		t.Fatal("new attachment would reload the prior Environment's runtime records")
	}
	if got := get(t, s, box).Status.Volumes.State; got.Name != pin.Name || got.UID != pin.UID {
		t.Fatal(got)
	}
	another := testSandbox("second", "", testTemplate, "")
	another.Spec.HarnessStoreUID = volume.UID.String()
	if err := s.Create(ctx, another); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("concurrent host: %v", err)
	}
	if err := s.RequestDeletion(ctx, box); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginVolumeDeletion(ctx, volume.UID); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("deletion before teardown: %v", err)
	}
	if err := s.Remove(ctx, box); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginVolumeDeletion(ctx, volume.UID); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, another); !errors.Is(err, ErrVolumeConflict) {
		t.Fatalf("attached during deletion: %v", err)
	}
}

func TestDefaultVolumesReservedWithSandbox(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	spec := templateSpec("state")
	spec.Pod = &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "runner", VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}}}}}}
	claim := func(class, size string) corev1.PersistentVolumeClaimSpec {
		return corev1.PersistentVolumeClaimSpec{StorageClassName: &class, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(size)}}}
	}
	spec.StateVolume.Claim = claim("ssd", "10Gi")
	spec.WorkspaceVolume = &templatespec.WorkspaceVolume{Name: "workspace", Layout: spec.StateVolume.Layout, Claim: claim("hdd", "100Gi")}
	if _, err := s.CreateTemplate(ctx, testTemplate, spec, nil); err != nil {
		t.Fatal(err)
	}
	box := testSandbox("defaults", "", testTemplate, "")
	if err := s.create(ctx, box, true); err != nil {
		t.Fatal(err)
	}
	got := get(t, s, box)
	for _, want := range []Volume{
		{UID: uuid.MustParse(got.Spec.HarnessStoreUID), Purpose: HarnessStore, Layout: spec.StateVolume.Layout, StorageClass: "ssd", CapacityBytes: 10 << 30},
		{UID: uuid.MustParse(got.Spec.WorkspaceVolumeUID), Purpose: Workspace, Layout: spec.StateVolume.Layout, StorageClass: "hdd", CapacityBytes: 100 << 30},
	} {
		if v, pin, err := s.Volume(ctx, want.UID); err != nil || pin != nil || v != want {
			t.Fatalf("default: %+v %v %v", v, pin, err)
		}
		if err := s.BeginVolumeDeletion(ctx, want.UID); !errors.Is(err, ErrVolumeConflict) {
			t.Fatalf("reservation: %v", err)
		}
	}
}

func TestEnsureClaimRunsOutsideTransactionAndRecoversLostCreateReplyBeforeDeletion(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	v := Volume{UID: uuid.New(), Purpose: Workspace, Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}, StorageClass: "fast", CapacityBytes: 1 << 30}
	if _, err := s.CreateVolume(ctx, v); err != nil {
		t.Fatal(err)
	}

	var provisionID uuid.UUID
	externalClaims := map[uuid.UUID]ClaimPin{}
	claim := ClaimPin{Namespace: testNamespace, Name: "volume-" + v.UID.String(), UID: "claim-uid"}
	lostReply := errors.New("PVC create reply lost")
	_, err := s.EnsureClaim(ctx, v.UID, func(token uuid.UUID) (ClaimPin, error) {
		provisionID = token
		// Deletion can read the committed attempt while provider I/O is in flight;
		// it must refuse to retire until the attempt is resolved.
		if err := s.BeginVolumeDeletion(ctx, v.UID); !errors.Is(err, ErrVolumeAllocationInProgress) {
			return ClaimPin{}, errors.New("allocation attempt was not durably visible outside the transaction")
		}
		externalClaims[token] = claim
		return ClaimPin{}, lostReply
	})
	if !errors.Is(err, lostReply) {
		t.Fatalf("first allocation = %v, want lost reply", err)
	}
	if started, err := s.ClaimProvisioningStarted(ctx, v.UID); err != nil || !started {
		t.Fatalf("allocation attempt state = %t, %v; want started", started, err)
	}
	if err := s.BeginVolumeDeletion(ctx, v.UID); !errors.Is(err, ErrVolumeAllocationInProgress) {
		t.Fatalf("deletion during uncertain allocation = %v", err)
	}
	got, err := s.EnsureClaim(ctx, v.UID, func(token uuid.UUID) (ClaimPin, error) {
		if token != provisionID {
			t.Fatalf("recovery token = %s, want original %s", token, provisionID)
		}
		return externalClaims[token], nil
	})
	if err != nil || got == nil || *got != claim {
		t.Fatalf("recovered claim = %+v, %v; want %+v", got, err, claim)
	}
	if started, err := s.ClaimProvisioningStarted(ctx, v.UID); err != nil || started {
		t.Fatalf("completed allocation state = %t, %v; want complete", started, err)
	}
	if err := s.BeginVolumeDeletion(ctx, v.UID); err != nil {
		t.Fatal(err)
	}
	if err := s.RetireVolume(ctx, v.UID); err != nil {
		t.Fatalf("retire after recovered and pinned allocation: %v", err)
	}
}

func TestHarnessStoreKeptAfterHostRelease(t *testing.T) {
	s := openMigrated(t)
	ctx := t.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE public.session (harness_store_uid uuid, native_continuation bytea)`); err != nil {
		t.Fatal(err)
	}
	uid := uuid.New()
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.session VALUES ($1,NULL)`, uid); err != nil {
		t.Fatal(err)
	}
	if err := checkSessionReferences(ctx, tx, uid); !errors.Is(err, ErrRetainedStore) {
		t.Fatalf("retained reference: %v", err)
	}
	if err := checkSessionReferences(ctx, tx, uuid.New()); err != nil {
		t.Fatalf("unrelated store: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.session VALUES (NULL,'')`); err != nil {
		t.Fatal(err)
	}
	if err := checkSessionReferences(ctx, tx, uuid.New()); !errors.Is(err, ErrRetainedStore) {
		t.Fatalf("unresolved continuation: %v", err)
	}
}
