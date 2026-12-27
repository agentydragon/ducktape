package recordstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestControllerCountsSeparateLocalAndFleetState(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	put(t, store, testEnvironment("first", firstUID, "pod", "1"))
	put(t, store, testEnvironment("second", secondUID, "pod", "2"))
	put(t, store, testEnvironment("third", thirdUID, "pod", "3"))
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

func TestRecordsRefuseTakenNamesAndStaleWrites(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	records := Records{Store: store}

	environment := testEnvironment("test-box", "", "test-template", "")
	if err := records.Create(ctx, environment); err != nil {
		t.Fatal(err)
	}
	if err := records.Create(ctx, testEnvironment("test-box", "", "test-template", "")); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("creating a taken name returned %v, want AlreadyExists", err)
	}
	stale := environment.DeepCopy()
	if err := records.WriteSpec(ctx, environment, func(spec *environmentapi.EnvironmentSpec) { spec.Running = false }); err != nil {
		t.Fatal(err)
	}
	if err := records.WriteSpec(ctx, stale.DeepCopy(), func(spec *environmentapi.EnvironmentSpec) { spec.WakeOnSend = true }); !errors.Is(err, ErrChanged) {
		t.Fatalf("a spec write at a stale version returned %v, want Conflict", err)
	}
	if err := records.RequestDeletion(ctx, stale); !errors.Is(err, ErrChanged) {
		t.Fatalf("a deletion request at a stale version returned %v, want Conflict", err)
	}

	read, err := records.Get(ctx, client.ObjectKeyFromObject(environment))
	if err != nil {
		t.Fatal(err)
	}
	if read.Spec.Running || read.Spec.WakeOnSend || read.ResourceVersion != environment.ResourceVersion {
		t.Fatalf("read %+v, want the first spec write's record %s", read, environment.ResourceVersion)
	}
	if err := records.RequestDeletion(ctx, read); err != nil {
		t.Fatal(err)
	}
	if get(t, store, environment).DeletionTimestamp == nil {
		t.Fatal("the deletion request left the row undeleted")
	}
}
