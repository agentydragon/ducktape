package identitystore

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
)

func register(t *testing.T, store *Store, kind string, record Record, key string) {
	t.Helper()
	if _, err := store.RegisterClaim(t.Context(), kind, record.Name, record.UID, key); err != nil {
		t.Fatalf("register %s claim %q on %q: %v", kind, key, record.Name, err)
	}
}

func claimed(t *testing.T, err error) []Claim {
	t.Helper()
	var refusal *ClaimedError
	if !errors.As(err, &refusal) {
		t.Fatalf("error = %v, want *ClaimedError", err)
	}
	return refusal.Claims
}

// Registering and deleting race; whichever commits first decides, and a claim never names a deleted incarnation.
func TestConcurrentRegisterAndDeleteHaveExactlyOneWinner(t *testing.T) {
	store := openMigrated(t)
	const rounds = 40
	for round := range rounds {
		record := create(t, store, fmt.Sprintf("raced-%d", round))
		var registerErr, deleteErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			_, registerErr = store.RegisterClaim(t.Context(), "environment", record.Name, record.UID, "owner/object")
		})
		wg.Go(func() { _, deleteErr = store.Delete(t.Context(), record.Name, record.UID, false) })
		wg.Wait()
		registered, deleted := registerErr == nil, deleteErr == nil
		if registered == deleted {
			t.Fatalf("round %d: register = %v, delete = %v; want exactly one to win", round, registerErr, deleteErr)
		}
		if registered {
			claimed(t, deleteErr)
		} else if !errors.Is(registerErr, ErrNotFound) {
			t.Fatalf("round %d: losing register = %v, want ErrNotFound", round, registerErr)
		}
	}
	var orphans int
	if err := store.db.QueryRowContext(t.Context(), `SELECT count(*) FROM identity_claim c JOIN identity i ON i.uid = c.identity_uid WHERE i.deleted_at IS NOT NULL`).Scan(&orphans); err != nil || orphans != 0 {
		t.Fatalf("claims on deleted incarnations = %d, error %v", orphans, err)
	}
}

func TestRegisterIsFencedByTheIncarnationAndIsIdempotent(t *testing.T) {
	store := openMigrated(t)
	record := create(t, store, "claimed")
	if _, err := store.RegisterClaim(t.Context(), "environment", record.Name, uuid.New(), "key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("register on another UID = %v, want ErrNotFound", err)
	}
	if _, err := store.RegisterClaim(t.Context(), "environment", "other-name", record.UID, "key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("register on another name = %v, want ErrNotFound", err)
	}
	first, err := store.RegisterClaim(t.Context(), "environment", record.Name, record.UID, "key")
	if err != nil || first != revisionOf(t, store) {
		t.Fatalf("register = %d, %v; want the current revision %d", first, err, revisionOf(t, store))
	}
	register(t, store, "environment", record, "key")
	if err := store.ReleaseClaim(t.Context(), "environment", record.UID, "key"); err != nil {
		t.Fatal(err)
	}
	if err := store.ReleaseClaim(t.Context(), "environment", record.UID, "key"); err != nil {
		t.Fatalf("second release = %v, want OK", err)
	}
	if _, err := store.Delete(t.Context(), record.Name, record.UID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RegisterClaim(t.Context(), "environment", record.Name, record.UID, "key"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("register on a tombstoned UID = %v, want ErrNotFound", err)
	}
}

func TestDeleteAndWithdrawRefuseWhileClaimedAndValidateOnlyAgrees(t *testing.T) {
	store := openMigrated(t)
	plain := create(t, store, "plain")
	register(t, store, "session", plain, "s-2")
	register(t, store, "environment", plain, "ns/box/uid")
	register(t, store, "session", plain, "s-1")
	want := []Claim{{"environment", "ns/box/uid"}, {"session", "s-1"}, {"session", "s-2"}}
	before := revisionOf(t, store)
	for _, validateOnly := range []bool{true, false} {
		_, err := store.Delete(t.Context(), plain.Name, plain.UID, validateOnly)
		if got := claimed(t, err); !slices.Equal(got, want) {
			t.Fatalf("validateOnly=%t refusal names %v, want %v", validateOnly, got, want)
		}
	}
	if revisionOf(t, store) != before {
		t.Fatal("a refused delete bumped the revision")
	}
	for _, claim := range want {
		if _, err := store.Delete(t.Context(), plain.Name, plain.UID, true); err == nil {
			t.Fatal("validate-only passed while claims remain")
		}
		if err := store.ReleaseClaim(t.Context(), claim.OwnerKind, plain.UID, claim.Key); err != nil {
			t.Fatal(err)
		}
	}
	before = revisionOf(t, store)
	if revision, err := store.Delete(t.Context(), plain.Name, plain.UID, true); err != nil || revision != 0 || revisionOf(t, store) != before {
		t.Fatalf("validate-only after release = %d, %v (counter %d)", revision, err, revisionOf(t, store))
	}
	if _, err := store.Get(t.Context(), "plain"); err != nil {
		t.Fatalf("validate-only deleted the record: %v", err)
	}
	if _, err := store.Delete(t.Context(), plain.Name, plain.UID, false); err != nil {
		t.Fatal(err)
	}
}

func TestSyncReplacesOlderClaimsOfOneKindAndReportsDeadIncarnations(t *testing.T) {
	store := openMigrated(t)
	live, other := create(t, store, "live"), create(t, store, "other")
	register(t, store, "environment", live, "kept")
	register(t, store, "environment", live, "stray")
	register(t, store, "session", live, "other-kind")
	register(t, store, "environment", other, "stray-elsewhere")

	fence, err := store.ClaimFence(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	register(t, store, "environment", live, "registered-after-fence")
	dead := SyncClaim{Name: "live", UID: uuid.New(), Key: "dead-uid"}
	sent := []SyncClaim{{Name: "live", UID: live.UID, Key: "kept"}, {Name: "live", UID: live.UID, Key: "new"}, dead}
	gone, err := store.SyncClaims(t.Context(), "environment", fence, sent)
	if err != nil || len(gone) != 1 || gone[0] != dead {
		t.Fatalf("sync = %v, %v; want the dead incarnation reported", gone, err)
	}

	_, err = store.Delete(t.Context(), "live", live.UID, true)
	if got := claimed(t, err); !slices.Equal(got, []Claim{{"environment", "kept"}, {"environment", "new"}, {"environment", "registered-after-fence"}, {"session", "other-kind"}}) {
		t.Fatalf("claims after sync = %v", got)
	}
	if _, err := store.Delete(t.Context(), "other", other.UID, false); err != nil {
		t.Fatalf("the stray claim on another Identity survived the sync: %v", err)
	}
}

func TestEnvironmentClaimAcrossOwnerRename(t *testing.T) {
	store := openMigrated(t)
	record := create(t, store, "claimed")
	for _, kinds := range [][2]string{{"sandbox", "environment"}, {"environment", "sandbox"}} {
		writer, reader := kinds[0], kinds[1]
		register(t, store, writer, record, "key")
		uid, err := store.GetClaimedIdentityUID(t.Context(), reader, record.Name, "key")
		if err != nil || uid != record.UID.String() {
			t.Fatalf("%s lookup after %s registration: %q, %v", reader, writer, uid, err)
		}
		register(t, store, reader, record, "key")
		_, err = store.Delete(t.Context(), record.Name, record.UID, true)
		if got := claimed(t, err); !slices.Equal(got, []Claim{{"environment", "key"}}) {
			t.Fatalf("expected one Environment claim across owner rename, got: %v", got)
		}
		if err := store.ReleaseClaim(t.Context(), reader, record.UID, "key"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Delete(t.Context(), record.Name, record.UID, true); err != nil {
			t.Fatalf("%s release left a claim: %v", reader, err)
		}
	}
}
