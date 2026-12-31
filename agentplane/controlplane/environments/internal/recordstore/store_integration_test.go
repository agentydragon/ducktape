package recordstore

import (
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/types"
)

const (
	testNamespace = "test-environments"
	firstUID      = types.UID("00000000-0000-0000-0000-000000000001")
	secondUID     = types.UID("00000000-0000-0000-0000-000000000002")
	thirdUID      = types.UID("00000000-0000-0000-0000-000000000003")
)

func openMigrated(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.Context(), integrationDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func TestRenewalBlockedAcrossExpiryFencesOldObservation(t *testing.T) {
	ctx := t.Context()
	store := openMigrated(t)
	environment := testEnvironment("locked", firstUID, "1")
	put(t, store, environment)
	if ok, err := store.ClaimController(ctx, environment, "same", time.Minute); err != nil || !ok {
		t.Fatalf("initial claim: %v %v", ok, err)
	}
	next := environment.DeepCopy()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var pid int
	if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid() FROM environment_record WHERE uid=$1 FOR UPDATE", environment.UID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		ok, err := store.ClaimController(ctx, next, "same", time.Minute)
		if err == nil && !ok {
			err = errors.New("renewal refused")
		}
		done <- err
	}()
	// Expire the claim after the renewal statement starts, without relying
	// on a particular scheduling delay or a short wall-clock deadline.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		if err := store.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("renewal did not wait for the row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE environment_record SET controller_until=clock_timestamp() WHERE uid=$1", environment.UID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CheckController(ctx, environment, "same"); err != nil || ok {
		t.Fatalf("stale observation after expiry: authorized=%v err=%v", ok, err)
	}
	if ok, err := store.CheckController(ctx, next, "same"); err != nil || !ok {
		t.Fatalf("fresh observation: authorized=%v err=%v", ok, err)
	}
}

func testEnvironment(name string, uid types.UID, resourceVersion string) *environmentapi.Environment {
	return &environmentapi.Environment{
		Namespace: testNamespace, Name: name, UID: uid, Revision: resourceVersion,
		Spec: environmentapi.EnvironmentSpec{Running: true},
	}
}

// testPool records an unlimited storage pool of class.
func testPool(t *testing.T, store *Store, class string) uuid.UUID {
	t.Helper()
	key := uuid.NewString()
	pool, err := store.CreateStoragePool(t.Context(), StoragePool{Name: "test-pool-" + key, Kubernetes: KubernetesPool{StorageClass: class}}, "test-caller", key)
	if err != nil {
		t.Fatal(err)
	}
	return pool.UID
}

// attachable records a Volume of identity whose claim is ready in testNamespace.
func attachable(t *testing.T, store *Store, identity uuid.UUID, purpose volumepb.VolumePurpose, layout environmentapi.VolumeLayout) uuid.UUID {
	t.Helper()
	uid := uuid.New()
	if _, err := store.CreateVolume(t.Context(), Volume{
		UID: uid, PoolUID: testPool(t, store, "fast"), IdentityUID: identity, Purpose: purpose, Layout: layout, CapacityBytes: 1 << 30,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.PinClaim(t.Context(), uid, ClaimPin{Namespace: testNamespace, Name: uid.String(), UID: uid.String()}); err != nil {
		t.Fatal(err)
	}
	return uid
}

// testIdentity is the Identity of every launchable Environment and its Volumes.
var testIdentity = uuid.MustParse("00000000-0000-4000-8000-00000000fa4e")

// launchableOn is an Environment of testIdentity on backend with new Volumes, which Create accepts.
func launchableOn(t *testing.T, store *Store, name string, backend *environmentapi.Backend) *environmentapi.Environment {
	t.Helper()
	environment := testEnvironment(name, "", "")
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: testIdentity.String(), ClaimID: "test-claim"}
	environment.Spec.Backend = backend
	environment.Spec.HarnessStoreUID = attachable(t, store, testIdentity, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, backend.StateLayout()).String()
	environment.Spec.WorkspaceVolumeUID = attachable(t, store, testIdentity, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, backend.WorkspaceLayout()).String()
	return environment
}

func podBackend() *environmentapi.Backend {
	return &environmentapi.Backend{KubernetesPod: &environmentapi.KubernetesPod{Resources: corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("1Gi"),
			corev1.ResourceEphemeralStorage: resource.MustParse("2Gi"),
		},
		Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("8Gi")},
	}}}
}

func launchable(t *testing.T, store *Store, name string) *environmentapi.Environment {
	t.Helper()
	return launchableOn(t, store, name, podBackend())
}

// put preserves the exact UID and revision required by fencing tests.
func put(t *testing.T, store *Store, environment *environmentapi.Environment) {
	t.Helper()
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO environment_record (uid, namespace, name, resource_version)
		VALUES ($1, $2, $3, $4)`, environment.UID, environment.Namespace, environment.Name, environment.Revision); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFields(t.Context(), tx, environment); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
