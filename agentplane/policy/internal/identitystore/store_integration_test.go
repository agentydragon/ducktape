package identitystore

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	firstUID  = "00000000-0000-0000-0000-000000000001"
	secondUID = "00000000-0000-0000-0000-000000000002"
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

func exec(t *testing.T, db *sql.DB, query string, args ...any) error {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	return err
}

func constraintViolation(t *testing.T, err error, code string) {
	t.Helper()
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) || string(pqErr.Code) != code {
		t.Fatalf("error = %v, want PostgreSQL code %s", err, code)
	}
}

func insertIdentity(t *testing.T, db *sql.DB, uid, name string, key any) error {
	t.Helper()
	digest := any(nil)
	if key != nil {
		digest = "digest"
	}
	return exec(t, db, `INSERT INTO identity (uid, name, description, idempotency_key, request_digest, revision, created_at)
		VALUES ($1, $2, 'test', $3, $4, 1, now())`, uid, name, key, digest)
}

func TestOpenMigratesAndServesConnections(t *testing.T) {
	store := openMigrated(t)
	if err := store.db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	var revision int64
	if err := store.db.QueryRowContext(t.Context(), `SELECT revision FROM identity_revision`).Scan(&revision); err != nil || revision != 0 {
		t.Fatalf("initial revision = %d, error %v", revision, err)
	}
}

func TestRetiredAccountCannotBeCreatedByAnOlderWriter(t *testing.T) {
	store := openMigrated(t)
	err := exec(t, store.db, `INSERT INTO policy_object (kind, name, uid, revision, record)
		VALUES ('ManagedServiceAccount', 'temporary', $1, 1, '')`, firstUID)
	constraintViolation(t, err, "23514")
}

func TestOpenAgainKeepsMigratedData(t *testing.T) {
	url := integrationDatabase.Clone(t)
	first, err := Open(t.Context(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := insertIdentity(t, first.db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(t.Context(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	var count int
	if err := second.db.QueryRowContext(t.Context(), `SELECT count(*) FROM identity`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("identity rows after restart = %d, error %v", count, err)
	}
}

func TestIdentityNameIsUniqueAmongLiveRowsOnly(t *testing.T) {
	db := openMigrated(t).db
	if err := insertIdentity(t, db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, insertIdentity(t, db, secondUID, "agent", nil), "23505")
	postgres.Exec(t, db, `UPDATE identity SET deleted_at = now() WHERE uid = $1`, firstUID)
	if err := insertIdentity(t, db, secondUID, "agent", nil); err != nil {
		t.Fatalf("successor of a tombstoned name: %v", err)
	}
}

func TestIdempotencyKeyIsUniqueAndNeedsDigest(t *testing.T) {
	db := openMigrated(t).db
	if err := insertIdentity(t, db, firstUID, "one", "key"); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, insertIdentity(t, db, secondUID, "two", "key"), "23505")
	constraintViolation(t, exec(t, db, `INSERT INTO identity (uid, name, description, idempotency_key, revision, created_at)
		VALUES ($1, 'three', 'test', 'other', 1, now())`, secondUID), "23514")
}

func TestClaimsNeedAnIdentityAndAKnownOwnerKind(t *testing.T) {
	db := openMigrated(t).db
	claim := `INSERT INTO identity_claim (identity_uid, owner_kind, claim_key, registered_at) VALUES ($1, $2, 'k', now())`
	constraintViolation(t, exec(t, db, claim, firstUID, "environment"), "23503")
	if err := insertIdentity(t, db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, exec(t, db, claim, firstUID, "other"), "23514")
	constraintViolation(t, exec(t, db, claim, firstUID, "sandbox"), "23514")
	postgres.Exec(t, db, claim, firstUID, "environment")
	constraintViolation(t, exec(t, db, claim, firstUID, "environment"), "23505")
}

func TestBindingWritesProjectExpiry(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	set := httpSet("test-set")
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Insert(set) }); err != nil {
		t.Fatal(err)
	}
	binding := &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: set.UID.String()}},
		ExpiresAt:     timestamppb.New(time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)),
	}}
	record := PolicyRecord{Kind: Binding, Name: "test-binding", UID: uuid.New(), Proto: &recordspb.PolicySet{}}
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Insert(&record) }); err == nil {
		t.Fatal("stored a PolicyBinding with a PolicySet record proto")
	}
	record.Proto = binding
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Insert(&record) }); err != nil {
		t.Fatal(err)
	}
	check := func(wantExpiry bool) {
		t.Helper()
		got, err := store.Policy(ctx, record.Kind, record.Name)
		if err != nil || !proto.Equal(got.Proto, record.Proto) {
			t.Fatalf("read binding = %v, %v; want %v", got.Proto, err, record.Proto)
		}
		var matches bool
		if err := store.db.QueryRowContext(ctx, `SELECT binding_expires_at IS NOT DISTINCT FROM
			CASE WHEN $2::boolean THEN '2026-12-12T00:00:00Z'::timestamptz END FROM policy_object WHERE uid=$1`,
			record.UID, wantExpiry).Scan(&matches); err != nil || !matches {
			t.Fatalf("projected expiry matches = %t, %v; want present=%t", matches, err, wantExpiry)
		}
	}
	check(true)
	binding.Spec.ExpiresAt = nil
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Update(&record) }); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestRetireClaimTranslationPreservesOwner(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 47); err != nil {
		t.Fatal(err)
	}
	if err := insertIdentity(t, db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, "INSERT INTO identity_claim (identity_uid, owner_kind, claim_key, registered_at) VALUES ($1, stored_claim_kind('sandbox'), 'key', now())", firstUID)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM identity_claim WHERE identity_uid=$1 AND owner_kind='environment' AND claim_key='key'", firstUID) != 1 {
		t.Fatal("lost Environment claim")
	}
	if postgres.Count(t, db, "SELECT count(*) WHERE to_regprocedure('public.stored_claim_kind(text)') IS NOT NULL") != 0 {
		t.Fatal("retained claim translation")
	}
}

// The next release stops writing policy_object, so the tables alone must decide which writes conflict.
func TestWritesCheckTheTablesNotPolicyObject(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	write := func(f func(*PolicyTx) error) error { return store.PolicyTransaction(ctx, f) }
	set := httpSet("test-set")
	if err := write(func(tx *PolicyTx) error { return tx.Insert(set) }); err != nil {
		t.Fatal(err)
	}
	// What the next release leaves: no row for a record it created, and the row of one it deleted.
	postgres.Exec(t, store.db, "DELETE FROM policy_object")
	postgres.Exec(t, store.db, "INSERT INTO policy_object (kind, name, uid, revision, record) VALUES ('PolicySet', 'test-deleted', $1, 1, '')", uuid.New())

	if err := write(func(tx *PolicyTx) error { return tx.Insert(httpSet("test-set")) }); !errors.Is(err, ErrPolicyExists) {
		t.Fatalf("insert over a live name: %v, want ErrPolicyExists", err)
	}
	replaced := *set
	replaced.UID = uuid.New()
	if err := write(func(tx *PolicyTx) error { return tx.Update(&replaced) }); !errors.Is(err, ErrPolicyChanged) {
		t.Fatalf("update under another UID: %v, want ErrPolicyChanged", err)
	}
	if err := write(func(tx *PolicyTx) error { return tx.Delete(replaced) }); !errors.Is(err, ErrPolicyChanged) {
		t.Fatalf("delete under another UID: %v, want ErrPolicyChanged", err)
	}
	set.Proto.(*recordspb.PolicySet).Generation = 2
	for _, step := range []struct {
		name  string
		write func(*PolicyTx) error
	}{
		{"update a record without a policy_object row", func(tx *PolicyTx) error { return tx.Update(set) }},
		{"reuse a name whose policy_object row is stale", func(tx *PolicyTx) error { return tx.Insert(httpSet("test-deleted")) }},
		{"delete a record without a policy_object row", func(tx *PolicyTx) error { return tx.Delete(*set) }},
	} {
		if err := write(step.write); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
	}
}
