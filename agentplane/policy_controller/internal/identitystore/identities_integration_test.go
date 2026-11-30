package identitystore

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func create(t *testing.T, store *Store, name string) Record {
	t.Helper()
	record, err := store.Create(t.Context(), name, "test "+name, nil)
	if err != nil {
		t.Fatalf("create %q: %v", name, err)
	}
	return record
}

func revisionOf(t *testing.T, store *Store) int64 {
	t.Helper()
	revision, err := store.Revision(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return revision
}

func TestCreateAssignsAUUIDAndBumpsTheRevisionPerChange(t *testing.T) {
	store, _ := openMigrated(t)
	first, second := create(t, store, "first"), create(t, store, "second")
	if first.UID == uuid.Nil || first.UID == second.UID || first.Revision != 1 || second.Revision != 2 || revisionOf(t, store) != 2 {
		t.Fatalf("first %+v, second %+v, counter %d", first, second, revisionOf(t, store))
	}
	got, err := store.Get(t.Context(), "first")
	if err != nil || got != first {
		t.Fatalf("Get = %+v, %v; want %+v", got, err, first)
	}
	if _, err := store.Create(t.Context(), "first", "again", nil); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("second create of one name: %v", err)
	}
	if revisionOf(t, store) != 2 {
		t.Fatal("a refused create bumped the revision")
	}
}

func TestConcurrentCreatesOfOneNameHaveOneWinner(t *testing.T) {
	store, _ := openMigrated(t)
	const callers = 8
	results := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			_, err := store.Create(t.Context(), "contested", "test", nil)
			results <- err
		})
	}
	wg.Wait()
	close(results)
	winners := 0
	for err := range results {
		switch {
		case err == nil:
			winners++
		case !errors.Is(err, ErrNameTaken):
			t.Errorf("loser failed with %v, want ErrNameTaken", err)
		}
	}
	if winners != 1 || revisionOf(t, store) != 1 {
		t.Fatalf("winners = %d, revision = %d; want 1 and 1", winners, revisionOf(t, store))
	}
}

func TestIdempotentCreateReturnsTheFirstIdentityAndRefusesAnotherRequest(t *testing.T) {
	store, _ := openMigrated(t)
	keyed := &Keyed{Key: "launch-1", Digest: "digest-a"}
	first, err := store.Create(t.Context(), "keyed", "test", keyed)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := store.Create(t.Context(), "keyed", "test", keyed)
	if err != nil || retry != first || revisionOf(t, store) != 1 {
		t.Fatalf("retry = %+v, %v (counter %d); want %+v", retry, err, revisionOf(t, store), first)
	}
	if _, err := store.Create(t.Context(), "keyed", "other", &Keyed{Key: "launch-1", Digest: "digest-b"}); !errors.Is(err, ErrKeyConflict) {
		t.Fatalf("same key, other digest: %v", err)
	}
	if _, err := store.Create(t.Context(), "keyed", "test", &Keyed{Key: "launch-2", Digest: "digest-a"}); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("other key, taken name: %v", err)
	}
	if _, err := store.Delete(t.Context(), "keyed", first.UID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(t.Context(), "keyed", "test", keyed); !errors.Is(err, ErrKeyDeleted) {
		t.Fatalf("retry after deletion: %v", err)
	}
}

func TestConcurrentKeyedRetriesCreateOneIdentity(t *testing.T) {
	store, _ := openMigrated(t)
	keyed := &Keyed{Key: "launch-1", Digest: "digest"}
	uids := make(chan uuid.UUID, 6)
	var wg sync.WaitGroup
	for range cap(uids) {
		wg.Go(func() {
			record, err := store.Create(t.Context(), "keyed", "test", keyed)
			if err != nil {
				t.Error(err)
				return
			}
			uids <- record.UID
		})
	}
	wg.Wait()
	close(uids)
	var seen uuid.UUID
	for uid := range uids {
		if seen != uuid.Nil && uid != seen {
			t.Fatalf("retries returned two Identities: %s and %s", seen, uid)
		}
		seen = uid
	}
}

func TestDeleteLeavesATombstoneAndRevisionsSurviveARestart(t *testing.T) {
	url := integrationDatabase.Clone(t)
	first, err := Open(t.Context(), url, 4)
	if err != nil {
		t.Fatal(err)
	}
	record := create(t, first, "gone")
	deletedAt, err := first.Delete(t.Context(), "gone", record.UID, false)
	if err != nil || deletedAt != 2 {
		t.Fatalf("Delete = %d, %v; want revision 2", deletedAt, err)
	}
	if _, err := first.Get(t.Context(), "gone"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get of a deleted Identity: %v", err)
	}
	if _, err := first.Delete(t.Context(), "gone", record.UID, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete: %v", err)
	}
	successor := create(t, first, "gone")
	if successor.UID == record.UID || successor.Revision != 3 {
		t.Fatalf("successor = %+v", successor)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := Open(t.Context(), url, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	next := create(t, second, "after-restart")
	if next.Revision != 4 {
		t.Fatalf("revision after a restart = %d, want 4", next.Revision)
	}
	snapshot, err := second.Snapshot(t.Context(), []uuid.UUID{record.UID, successor.UID})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Revision != 4 || len(snapshot.Live) != 2 || snapshot.Deleted[record.UID] != 2 || len(snapshot.Deleted) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
}

func TestDeleteRefusesAnotherIncarnationAndADeclaredIdentity(t *testing.T) {
	store, _ := openMigrated(t)
	plain := create(t, store, "plain")
	if _, err := store.Delete(t.Context(), "plain", uuid.New(), false); !errors.Is(err, ErrChanged) {
		t.Fatalf("Delete of another incarnation: %v", err)
	}
	declared, err := store.Declare(t.Context(), "declared", "test", "declaration-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Delete(t.Context(), "declared", declared.UID, false); !errors.Is(err, ErrDeclared) {
		t.Fatalf("Delete of a declared Identity: %v", err)
	}
	if revisionOf(t, store) != 2 {
		t.Fatalf("refused deletes bumped the revision to %d", revisionOf(t, store))
	}
	if _, err := store.Get(t.Context(), plain.Name); err != nil {
		t.Fatal(err)
	}
}

func TestDeclareCreatesUpdatesAndNeverTakesOver(t *testing.T) {
	store, _ := openMigrated(t)
	declared, err := store.Declare(t.Context(), "agent", "first", "declaration-a")
	if err != nil || declared.Declaration == nil || *declared.Declaration != "declaration-a" || declared.Revision != 1 {
		t.Fatalf("Declare = %+v, %v", declared, err)
	}
	same, err := store.Declare(t.Context(), "agent", "first", "declaration-a")
	if err != nil || !reflect.DeepEqual(same, declared) || revisionOf(t, store) != 1 {
		t.Fatalf("unchanged Declare = %+v, %v (counter %d)", same, err, revisionOf(t, store))
	}
	updated, err := store.Declare(t.Context(), "agent", "second", "declaration-a")
	if err != nil || updated.UID != declared.UID || updated.Description != "second" || updated.Revision != 2 {
		t.Fatalf("description update = %+v, %v", updated, err)
	}
	if _, err := store.Declare(t.Context(), "agent", "taken", "declaration-b"); !errors.Is(err, ErrNotDeclaredBy) {
		t.Fatalf("Declare under another declaration: %v", err)
	}
	create(t, store, "plain")
	if _, err := store.Declare(t.Context(), "plain", "taken", "declaration-a"); !errors.Is(err, ErrNotDeclaredBy) {
		t.Fatalf("Declare over an undeclared Identity: %v", err)
	}
}

func TestWithdrawDeletesOnlyTheDeclaredIncarnation(t *testing.T) {
	store, _ := openMigrated(t)
	declared, err := store.Declare(t.Context(), "agent", "test", "declaration-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Withdraw(t.Context(), "agent", declared.UID, "declaration-b"); !errors.Is(err, ErrNotDeclaredBy) {
		t.Fatalf("Withdraw by another declaration: %v", err)
	}
	if _, err := store.Withdraw(t.Context(), "agent", uuid.New(), "declaration-a"); !errors.Is(err, ErrChanged) {
		t.Fatalf("Withdraw of another incarnation: %v", err)
	}
	revision, err := store.Withdraw(t.Context(), "agent", declared.UID, "declaration-a")
	if err != nil || revision == nil || *revision != 2 {
		t.Fatalf("Withdraw = %v, %v; want revision 2", revision, err)
	}
	if _, err := store.Get(t.Context(), "agent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("withdrawn Identity remains: %v", err)
	}
	if revision, err := store.Withdraw(t.Context(), "agent", declared.UID, "declaration-a"); err != nil || revision != nil || revisionOf(t, store) != 2 {
		t.Fatalf("Withdraw of an absent Identity = %v, %v", revision, err)
	}
	plain := create(t, store, "plain")
	if _, err := store.Withdraw(t.Context(), "plain", plain.UID, "declaration-a"); !errors.Is(err, ErrNotDeclaredBy) {
		t.Fatalf("Withdraw of an undeclared Identity: %v", err)
	}
}
