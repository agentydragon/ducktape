package recordstore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Records refuse a write with the API server's error, so callers' conflict retries and name checks work unchanged.
func TestControllerCountsSeparateLocalAndFleetState(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	put(t, store, testSandbox("first", firstUID, "pod", "1"))
	put(t, store, testSandbox("second", secondUID, "pod", "2"))
	put(t, store, testSandbox("third", thirdUID, "pod", "3"))
	if _, err := store.db.ExecContext(ctx, `UPDATE sandbox_record SET controller_owner='a',
 controller_until=clock_timestamp()+CASE name WHEN 'first' THEN interval '1 hour' ELSE interval '-10 seconds' END
 WHERE name != 'third'`); err != nil {
		t.Fatal(err)
	}
	for holder, local := range map[string]int64{"a": 1, "b": 0} {
		counts, err := store.ControllerCounts(ctx, testNamespace, holder)
		if err != nil || counts.Local != local || counts.Expired != 1 || counts.Unclaimed != 1 || counts.OldestExpiredSeconds < 10 {
			t.Fatalf("counts for %q: %+v, %v", holder, counts, err)
		}
	}
	if empty, err := store.ControllerCounts(ctx, "other", "a"); err != nil || empty != (ControllerCounts{}) {
		t.Fatalf("empty namespace: %+v, %v", empty, err)
	}
}

func TestRecordsRefuseWritesAsTheAPIServerWould(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	records := Records{Store: store}

	sandbox := testSandbox("test-box", "", "test-template", "")
	if err := records.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if err := records.Create(ctx, testSandbox("test-box", "", "test-template", "")); !apierrors.IsAlreadyExists(err) {
		t.Fatalf("creating a taken name returned %v, want AlreadyExists", err)
	}
	stale := sandbox.DeepCopy()
	if err := records.WriteSpec(ctx, sandbox, func(spec *sandboxapi.SandboxSpec) { spec.Running = false }); err != nil {
		t.Fatal(err)
	}
	if err := records.WriteSpec(ctx, stale.DeepCopy(), func(spec *sandboxapi.SandboxSpec) { spec.WakeOnSend = true }); !apierrors.IsConflict(err) {
		t.Fatalf("a spec write at a stale version returned %v, want Conflict", err)
	}
	if err := records.RequestDeletion(ctx, stale); !apierrors.IsConflict(err) {
		t.Fatalf("a deletion request at a stale version returned %v, want Conflict", err)
	}

	var read sandboxapi.Sandbox
	if err := records.Reader().Get(ctx, client.ObjectKeyFromObject(sandbox), &read); err != nil {
		t.Fatal(err)
	}
	if read.Spec.Running || read.Spec.WakeOnSend || read.ResourceVersion != sandbox.ResourceVersion {
		t.Fatalf("read %+v, want the first spec write's record %s", read, sandbox.ResourceVersion)
	}
	if err := records.RequestDeletion(ctx, &read); err != nil {
		t.Fatal(err)
	}
	if get(t, store, sandbox).DeletionTimestamp == nil {
		t.Fatal("the deletion request left the row undeleted")
	}
}
