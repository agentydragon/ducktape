package recordstore

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const testFinalizer = "test.example/finalizer"

func create(t *testing.T, store *Store, name string, uid types.UID, finalizers ...string) *sandboxapi.Sandbox {
	t.Helper()
	sandbox := testSandbox(name, uid, "test-template", "")
	sandbox.Finalizers = finalizers
	if err := store.Create(t.Context(), sandbox, anchoredAs(uid)); err != nil {
		t.Fatal(err)
	}
	return sandbox
}

// anchoredAs is an anchor that gives the Sandbox uid.
func anchoredAs(uid types.UID) func(context.Context) (types.UID, error) {
	return func(context.Context) (types.UID, error) { return uid, nil }
}

func get(t *testing.T, store *Store, sandbox *sandboxapi.Sandbox) *sandboxapi.Sandbox {
	t.Helper()
	current, err := store.Get(t.Context(), client.ObjectKeyFromObject(sandbox))
	if err != nil {
		t.Fatal(err)
	}
	return current
}

func version(t *testing.T, sandbox *sandboxapi.Sandbox) uint64 {
	t.Helper()
	parsed, err := strconv.ParseUint(sandbox.ResourceVersion, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestCreateRecordsANewSandbox(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	sandbox := testSandbox("test-box", secondUID, "test-template", "")
	sandbox.Generation = 5
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.Create(ctx, sandbox, anchoredAs(firstUID)); err != nil {
		t.Fatal(err)
	}
	if sandbox.Generation != 1 || sandbox.CreationTimestamp.IsZero() || sandbox.Status.OperatingMode != "" || sandbox.ResourceVersion == "" {
		t.Fatalf("created %+v, want generation 1, a creation time, a resource version and no status", sandbox)
	}
	if got := get(t, store, sandbox); got.ResourceVersion != sandbox.ResourceVersion ||
		!got.CreationTimestamp.Equal(&sandbox.CreationTimestamp) || got.UID != firstUID {
		t.Fatalf("read %+v after creating %+v", got, sandbox)
	}

	for _, refused := range []struct {
		name    string
		sandbox *sandboxapi.Sandbox
		is      func(error) bool
	}{
		{"taken name", testSandbox("test-box", "", "test-template", ""), apierrors.IsAlreadyExists},
		{"resource version", testSandbox("test-box-versioned", "", "test-template", "1"), apierrors.IsBadRequest},
		{"invalid name", testSandbox("Test_Box", "", "test-template", ""), apierrors.IsInvalid},
	} {
		unanchored := func(context.Context) (types.UID, error) {
			t.Errorf("%s: anchored a refused create", refused.name)
			return secondUID, nil
		}
		if err := store.Create(ctx, refused.sandbox, unanchored); !refused.is(err) {
			t.Errorf("%s: create returned %v", refused.name, err)
		}
	}

	failed := testSandbox("test-box-unanchored", "", "test-template", "")
	anchorErr := errors.New("test anchor failure")
	if err := store.Create(ctx, failed, func(context.Context) (types.UID, error) { return "", anchorErr }); !errors.Is(err, anchorErr) {
		t.Fatalf("a create whose anchor failed returned %v", err)
	}
	if _, err := store.Get(ctx, client.ObjectKeyFromObject(failed)); !apierrors.IsNotFound(err) {
		t.Fatalf("a create whose anchor failed recorded a row: %v", err)
	}
}

func TestUnrecordedWaitsForACreateOfTheName(t *testing.T) {
	store, db := openMigrated(t)
	ctx := t.Context()
	sandbox := testSandbox("test-box", "", "test-template", "")
	anchoring, release := make(chan struct{}), make(chan struct{})
	created := make(chan error, 1)
	go func() {
		created <- store.Create(ctx, sandbox, func(context.Context) (types.UID, error) {
			close(anchoring)
			<-release
			return firstUID, nil
		})
	}()
	<-anchoring
	checked := make(chan bool, 1)
	go func() {
		ran := false
		err := store.Unrecorded(ctx, client.ObjectKeyFromObject(sandbox), func(context.Context) error {
			ran = true
			return nil
		})
		if err != nil {
			t.Error(err)
		}
		checked <- ran
	}()
	// Unrecorded waits for the name once a lock request is pending.
	for waiting := false; !waiting; {
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_locks WHERE locktype = 'advisory' AND NOT granted)`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	if err := <-created; err != nil {
		t.Fatal(err)
	}
	if <-checked {
		t.Fatal("Unrecorded ran during a create of the name")
	}

	if err := store.Delete(ctx, client.ObjectKeyFromObject(sandbox), metav1.Preconditions{}); err != nil {
		t.Fatal(err)
	}
	ran := false
	if err := store.Unrecorded(ctx, client.ObjectKeyFromObject(sandbox), func(context.Context) error {
		ran = true
		return nil
	}); err != nil || !ran {
		t.Fatalf("Unrecorded of a removed Sandbox ran %v, returned %v", ran, err)
	}
}

func TestUpdateWritesTheCurrentVersionAndKeepsTheStatus(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	sandbox := create(t, store, "test-box", firstUID)
	stale := sandbox.DeepCopy()
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.UpdateStatus(ctx, sandbox); err != nil {
		t.Fatal(err)
	}

	unversioned := sandbox.DeepCopy()
	unversioned.ResourceVersion = ""
	otherUID := sandbox.DeepCopy()
	otherUID.UID = secondUID
	missing := testSandbox("test-box-missing", thirdUID, "test-template", "1")
	for _, refused := range []struct {
		name    string
		sandbox *sandboxapi.Sandbox
		is      func(error) bool
	}{
		{"stale version", stale, apierrors.IsConflict},
		{"no version", unversioned, apierrors.IsInvalid},
		{"other UID", otherUID, apierrors.IsConflict},
		{"no row", missing, apierrors.IsNotFound},
	} {
		if err := store.Update(ctx, refused.sandbox); !refused.is(err) {
			t.Errorf("%s: update returned %v", refused.name, err)
		}
	}

	before := version(t, sandbox)
	labelled := sandbox.DeepCopy()
	labelled.Labels = map[string]string{"test.example/label": "x"}
	labelled.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	if err := store.Update(ctx, labelled); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, sandbox)
	if got.Labels["test.example/label"] != "x" || got.Generation != 1 || got.Status.OperatingMode != sandboxapi.OperatingModeRunning ||
		version(t, got) <= before || got.ResourceVersion != labelled.ResourceVersion {
		t.Fatalf("after a label change read %+v, want the label, generation 1, the stored status and a newer version", got)
	}

	stopped := got.DeepCopy()
	stopped.Spec.Running = false
	if err := store.Update(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, sandbox); got.Generation != 2 || got.Spec.Running {
		t.Fatalf("after a spec change read %+v, want generation 2", got)
	}

	unchanged := stopped.DeepCopy()
	if err := store.Update(ctx, unchanged); err != nil {
		t.Fatal(err)
	}
	if unchanged.ResourceVersion != stopped.ResourceVersion {
		t.Fatalf("an update that changed nothing moved the version from %s to %s", stopped.ResourceVersion, unchanged.ResourceVersion)
	}
}

func TestWritesMoveAVersionPastTheMirroredOne(t *testing.T) {
	store, _ := openMigrated(t)
	put(t, store, testSandbox("test-box", firstUID, "test-template", "900000"))
	sandbox := get(t, store, testSandbox("test-box", firstUID, "", ""))
	sandbox.Labels = map[string]string{"test.example/label": "x"}
	if err := store.Update(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	if version(t, sandbox) <= 900000 {
		t.Fatalf("version %s does not follow the mirrored 900000", sandbox.ResourceVersion)
	}
}

func TestUpdateStatusChangesOnlyTheStatus(t *testing.T) {
	store, _ := openMigrated(t)
	sandbox := create(t, store, "test-box", firstUID)
	changed := sandbox.DeepCopy()
	changed.Spec.Template = "test-template-other"
	changed.Labels = map[string]string{"test.example/label": "x"}
	changed.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.UpdateStatus(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, sandbox)
	if got.Spec.Template != "test-template" || len(got.Labels) != 0 || got.Generation != 1 ||
		got.Status.OperatingMode != sandboxapi.OperatingModeRunning {
		t.Fatalf("after a status update read %+v, want only the status changed", got)
	}
}

func TestDeleteMarksASandboxUntilItsLastFinalizerGoes(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	sandbox := create(t, store, "test-box", firstUID, testFinalizer)
	name := client.ObjectKeyFromObject(sandbox)
	if err := store.Delete(ctx, name, metav1.Preconditions{}); err != nil {
		t.Fatal(err)
	}
	marked := get(t, store, sandbox)
	if marked.DeletionTimestamp == nil || marked.DeletionGracePeriodSeconds == nil || *marked.DeletionGracePeriodSeconds != 0 ||
		marked.Generation != 2 {
		t.Fatalf("deleted Sandbox with a finalizer read %+v, want it marked with the next generation", marked)
	}
	if err := store.Delete(ctx, name, metav1.Preconditions{}); err != nil {
		t.Fatal(err)
	}
	if again := get(t, store, sandbox); again.ResourceVersion != marked.ResourceVersion {
		t.Fatal("deleting a marked Sandbox again changed it")
	}

	finalized := marked.DeepCopy()
	finalized.Finalizers = append(finalized.Finalizers, "test.example/added")
	if err := store.Update(ctx, finalized); !apierrors.IsInvalid(err) {
		t.Fatalf("adding a finalizer to a deleted Sandbox returned %v", err)
	}
	finalized.Finalizers = nil
	if err := store.Update(ctx, finalized); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, name); !apierrors.IsNotFound(err) {
		t.Fatalf("after its last finalizer went, read %v", err)
	}
}

func TestDeleteChecksPreconditions(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	sandbox := create(t, store, "test-box", firstUID)
	name := client.ObjectKeyFromObject(sandbox)
	otherUID, staleVersion := secondUID, "0"
	for _, preconditions := range []metav1.Preconditions{{UID: &otherUID}, {ResourceVersion: &staleVersion}} {
		if err := store.Delete(ctx, name, preconditions); !apierrors.IsConflict(err) {
			t.Errorf("delete with preconditions %+v returned %v", preconditions, err)
		}
	}
	uid, currentVersion := sandbox.UID, sandbox.ResourceVersion
	if err := store.Delete(ctx, name, metav1.Preconditions{UID: &uid, ResourceVersion: &currentVersion}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, name); !apierrors.IsNotFound(err) {
		t.Fatalf("a deleted Sandbox without finalizers read %v", err)
	}
	if err := store.Delete(ctx, name, metav1.Preconditions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("deleting it again returned %v", err)
	}
}

func TestWritesNotifyTheirName(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store, _ := openMigrated(t)
	if err := store.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	names := make(chan types.NamespacedName, 8)
	_, stop, err := store.SubscribeNames(func(name types.NamespacedName) { names <- name })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	sandbox := create(t, store, "test-box", firstUID)
	if got := received(t, ctx, names, "create"); got.Name != "test-box" {
		t.Fatalf("create named %v", got)
	}
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.UpdateStatus(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if got := received(t, ctx, names, "status update"); got.Name != "test-box" {
		t.Fatalf("status update named %v", got)
	}
	// An update that changes nothing writes nothing, so the next name is the next write's.
	if err := store.Update(ctx, sandbox.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	create(t, store, "test-box-other", secondUID)
	if got := received(t, ctx, names, "second create"); got.Name != "test-box-other" {
		t.Fatalf("after an update that changed nothing, the next change named %v", got)
	}
	if err := store.Delete(ctx, client.ObjectKeyFromObject(sandbox), metav1.Preconditions{}); err != nil {
		t.Fatal(err)
	}
	if got := received(t, ctx, names, "delete"); got.Name != "test-box" {
		t.Fatalf("delete named %v", got)
	}
}

func TestWritesFollowTheSandboxCRD(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	quickIdle := testSandbox("test-box-quick-idle", secondUID, "test-template", "")
	quickIdle.Spec.IdleSuspendAfter = &metav1.Duration{Duration: 30 * time.Second}
	if err := store.Create(ctx, quickIdle, anchoredAs(secondUID)); !apierrors.IsInvalid(err) {
		t.Fatalf("creating a Sandbox that idles for under a minute returned %v", err)
	}

	sandbox := create(t, store, "test-box", firstUID)
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	requested := sandboxapi.SuspendedByRequested
	generation := int64(3)
	mismatched := sandbox.DeepCopy()
	mismatched.Status.SuspendedBy, mismatched.Status.SuspendedAtWakeGeneration = &requested, &generation
	if err := store.UpdateStatus(ctx, mismatched); !apierrors.IsInvalid(err) {
		t.Fatalf("a wake generation on a Sandbox not suspended for idleness returned %v", err)
	}
	if err := store.UpdateStatus(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: "test-identity"}
	if err := store.Update(ctx, sandbox); !apierrors.IsInvalid(err) {
		t.Fatalf("changing the Identity of a running Sandbox returned %v", err)
	}
}
