package recordstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
)

func TestEnvironmentWriterExcludesBothLockGenerations(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	for _, name := range []string{"worker", ""} {
		tx, err := store.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := TryEnvironmentLock(ctx, tx, "ns", name); err != nil || !ok {
			t.Fatalf("writer lock %q: %v, %v", name, ok, err)
		}
		for _, key := range []string{"agentplane/sandbox/ns/" + name, "agentplane/environment/ns/" + name} {
			var acquired bool
			if err := store.db.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock_shared(hashtextextended($1, 0))", key).Scan(&acquired); err != nil || acquired {
				t.Fatalf("competing writer acquired %q: %v, %v", key, acquired, err)
			}
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestControllerCountsSeparateLocalAndFleetState(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	put(t, store, testEnvironment("first", firstUID, "1"))
	put(t, store, testEnvironment("second", secondUID, "2"))
	put(t, store, testEnvironment("third", thirdUID, "3"))
	if _, err := store.db.ExecContext(ctx, `UPDATE environment_record SET controller_owner='a',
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

	environment := launchable(t, store, "test-box")
	if err := records.Create(ctx, environment); err != nil {
		t.Fatal(err)
	}
	if err := records.Create(ctx, launchable(t, store, "test-box")); !errors.Is(err, ErrNameTaken) {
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

	read, err := records.Get(ctx, environment.Key())
	if err != nil {
		t.Fatal(err)
	}
	if read.Spec.Running || read.Spec.WakeOnSend || read.Revision != environment.Revision {
		t.Fatalf("read %+v, want the first spec write's record %s", read, environment.Revision)
	}
	if err := records.RequestDeletion(ctx, read); err != nil {
		t.Fatal(err)
	}
	if get(t, store, environment).DeletionTimestamp == nil {
		t.Fatal("the deletion request left the row undeleted")
	}
}

func TestEnvironmentRecordMixedWriters(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	const oldInsert = `INSERT INTO sandbox_record (uid, namespace, name, resource_version)
		VALUES ($1, 'ns', 'env', nextval('sandbox_record_version')) ON CONFLICT DO NOTHING RETURNING resource_version`
	var old, next, seen int64
	if err := store.db.QueryRowContext(ctx, oldInsert, firstUID).Scan(&old); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx, `UPDATE environment_record SET resource_version=next_environment_version()
		WHERE uid=$1 RETURNING resource_version`, firstUID).Scan(&next); err != nil || next <= old {
		t.Fatalf("revision after legacy insert: %d -> %d, %v", old, next, err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT resource_version FROM sandbox_record WHERE uid=$1`, firstUID).Scan(&seen); err != nil || seen != next {
		t.Fatalf("old reader saw %d, want %d: %v", seen, next, err)
	}
}
