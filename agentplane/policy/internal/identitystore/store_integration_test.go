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
		if err := store.db.QueryRowContext(ctx, `SELECT expires_at IS NOT DISTINCT FROM
			CASE WHEN $2::boolean THEN '2026-12-12T00:00:00Z'::timestamptz END FROM policy_binding WHERE uid=$1`,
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

func httpSet(name string) *PolicyRecord {
	return &PolicyRecord{Kind: Set, Name: name, UID: uuid.New(), Proto: &recordspb.PolicySet{Generation: 1, Spec: &resourcepb.PolicySetSpec{
		Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"test.example.org"}}}}},
	}}}
}

func everyoneBinding(name string, sets ...uuid.UUID) *PolicyRecord {
	binding := &recordspb.PolicyBinding{Generation: 1, Spec: &resourcepb.PolicyBindingSpec{
		Subject: &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}},
	}}
	for _, set := range sets {
		binding.Spec.PolicySetRefs = append(binding.Spec.PolicySetRefs, &resourcepb.SetReference{Uid: set.String()})
	}
	return &PolicyRecord{Kind: Binding, Name: name, UID: uuid.New(), Proto: binding}
}

func TestPolicyTablesRefuseConflictingWrites(t *testing.T) {
	store := openMigrated(t)
	write := func(f func(*PolicyTx) error) error { return store.PolicyTransaction(t.Context(), f) }
	set := httpSet("test-set")
	if err := write(func(tx *PolicyTx) error {
		if err := tx.Insert(set); err != nil {
			return err
		}
		return tx.Insert(everyoneBinding("test-binding", set.UID))
	}); err != nil {
		t.Fatal(err)
	}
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
	for _, query := range []string{
		"INSERT INTO policy_set (uid, name, revision, generation, spec) VALUES (gen_random_uuid(), 'test-set', 1, 1, '')",
		"UPDATE policy_binding SET identity_uid = gen_random_uuid(), all_identities = false",
		"UPDATE policy_binding_set SET set_uid = gen_random_uuid()",
		"DELETE FROM policy_set",
	} {
		postgres.RejectWrite(t, store.db, query)
	}
}
