package identitystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

const (
	firstUID  = "00000000-0000-0000-0000-000000000001"
	secondUID = "00000000-0000-0000-0000-000000000002"
)

func openMigrated(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	url := integrationDatabase.Clone(t)
	store, err := Open(t.Context(), url, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store, postgres.Open(t, url)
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

func insertIdentity(t *testing.T, db *sql.DB, uid, name string, deleted bool, key any) error {
	t.Helper()
	digest := any(nil)
	if key != nil {
		digest = "digest"
	}
	var deletedAt any
	if deleted {
		deletedAt = "2026-01-01T00:00:00Z"
	}
	return exec(t, db, `INSERT INTO identity (uid, name, description, idempotency_key, request_digest, revision, created_at, deleted_at)
		VALUES ($1, $2, 'test', $3, $4, 1, now(), $5)`, uid, name, key, digest, deletedAt)
}

func TestOpenMigratesAndServesConnections(t *testing.T) {
	store, db := openMigrated(t)
	if err := store.db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	var revision int64
	if err := db.QueryRowContext(t.Context(), `SELECT revision FROM identity_revision`).Scan(&revision); err != nil || revision != 0 {
		t.Fatalf("initial revision = %d, error %v", revision, err)
	}
}

func TestOpenAgainKeepsMigratedData(t *testing.T) {
	url := integrationDatabase.Clone(t)
	first, err := Open(t.Context(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	db := postgres.Open(t, url)
	if err := insertIdentity(t, db, firstUID, "agent", false, nil); err != nil {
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
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM identity`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("identity rows after restart = %d, error %v", count, err)
	}
}

func TestIdentityNameIsUniqueAmongLiveRowsOnly(t *testing.T) {
	_, db := openMigrated(t)
	if err := insertIdentity(t, db, firstUID, "agent", false, nil); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, insertIdentity(t, db, secondUID, "agent", false, nil), "23505")
	if err := exec(t, db, `UPDATE identity SET deleted_at = now() WHERE uid = $1`, firstUID); err != nil {
		t.Fatal(err)
	}
	if err := insertIdentity(t, db, secondUID, "agent", false, nil); err != nil {
		t.Fatalf("successor of a tombstoned name: %v", err)
	}
}

func TestIdempotencyKeyIsUniqueAndNeedsDigest(t *testing.T) {
	_, db := openMigrated(t)
	if err := insertIdentity(t, db, firstUID, "one", false, "key"); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, insertIdentity(t, db, secondUID, "two", false, "key"), "23505")
	constraintViolation(t, exec(t, db, `INSERT INTO identity (uid, name, description, idempotency_key, revision, created_at)
		VALUES ($1, 'three', 'test', 'other', 1, now())`, secondUID), "23514")
}

func TestClaimsNeedAnIdentityAndAKnownOwnerKind(t *testing.T) {
	_, db := openMigrated(t)
	claim := `INSERT INTO identity_claim (identity_uid, owner_kind, claim_key, registered_at) VALUES ($1, $2, 'k', now())`
	constraintViolation(t, exec(t, db, claim, firstUID, "sandbox"), "23503")
	if err := insertIdentity(t, db, firstUID, "agent", false, nil); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, exec(t, db, claim, firstUID, "other"), "23514")
	if err := exec(t, db, claim, firstUID, "sandbox"); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, exec(t, db, claim, firstUID, "sandbox"), "23505")
}

func TestRetireEgressReadyMigration(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 5); err != nil {
		t.Fatal(err)
	}
	const (
		legacy       = `{"spec":{"policySets":["base"]},"status":{"expiresAt":"2026-12-01T00:00:00Z","conditions":[{"type":"ActionsReady","status":"True"},{"type":"EgressReady","status":"False"},{"type":"KubernetesReady","status":"False"}]}}`
		clean        = `{"spec":{"policySets":["base"]},"status":{"expiresAt":"2026-12-01T00:00:00Z","conditions":[{"type":"ActionsReady","status":"True"},{"type":"KubernetesReady","status":"False"}]}}`
		noConditions = `{"status":{"conditions":null}}`
	)
	insert := func(kind, name, uid, object string) {
		t.Helper()
		if err := exec(t, db, `INSERT INTO policy_object (kind, name, uid, revision, object) VALUES ($1, $2, $3, 7, $4)`,
			kind, name, uid, object); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec(t, db, `UPDATE policy_revision SET revision = 7`); err != nil {
		t.Fatal(err)
	}
	insert("PolicyBinding", "mixed", firstUID, legacy)
	insert("PolicyBinding", "untouched", secondUID, noConditions)
	insert("PolicySet", "mixed", "00000000-0000-0000-0000-000000000003", legacy)
	if _, err := provider.UpTo(t.Context(), 6); err != nil {
		t.Fatal(err)
	}
	check := func(kind, name, object string, revision int) {
		t.Helper()
		var equal bool
		var got int
		err := db.QueryRowContext(t.Context(), `SELECT object = $3::jsonb, revision FROM policy_object WHERE kind=$1 AND name=$2`, kind, name, object).Scan(&equal, &got)
		if err != nil || !equal || got != revision {
			t.Fatalf("%s %s: object matched=%t, revision=%d, error=%v", kind, name, equal, got, err)
		}
	}
	check("PolicyBinding", "mixed", clean, 8)
	check("PolicyBinding", "untouched", noConditions, 7)
	check("PolicySet", "mixed", legacy, 7)

	const update = `UPDATE policy_object SET object=$1 WHERE kind='PolicyBinding' AND name='mixed'`
	constraintViolation(t, exec(t, db, update, legacy), "23514")
	if err := exec(t, db, update, `{"status":{"conditions":[{"type":"ActionsReady","status":"False"}]}}`); err != nil {
		t.Fatalf("ActionsReady remains available until the Action writer cutover: %v", err)
	}
}

func TestRetireActionsReadyMigration(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	const (
		legacy       = `{"spec":{"policySets":["base"]},"status":{"expiresAt":"2026-12-01T00:00:00Z","conditions":[{"type":"ActionsReady","status":"True"},{"type":"EnvironmentReady","status":"False"},{"type":"KubernetesReady","status":"False"}]}}`
		clean        = `{"spec":{"policySets":["base"]},"status":{"expiresAt":"2026-12-01T00:00:00Z","conditions":[{"type":"EnvironmentReady","status":"False"},{"type":"KubernetesReady","status":"False"}]}}`
		noConditions = `{"status":{"conditions":null}}`
	)
	insert := func(kind, name, uid, object string) {
		t.Helper()
		if err := exec(t, db, `INSERT INTO policy_object (kind, name, uid, revision, object) VALUES ($1, $2, $3, 7, $4)`,
			kind, name, uid, object); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec(t, db, `UPDATE policy_revision SET revision = 7`); err != nil {
		t.Fatal(err)
	}
	insert("PolicyBinding", "mixed", firstUID, legacy)
	insert("PolicyBinding", "untouched", secondUID, noConditions)
	insert("PolicySet", "mixed", "00000000-0000-0000-0000-000000000003", legacy)
	if _, err := provider.UpTo(t.Context(), 9); err != nil {
		t.Fatal(err)
	}
	check := func(kind, name, object string, revision int) {
		t.Helper()
		var equal bool
		var got int
		err := db.QueryRowContext(t.Context(), `SELECT object = $3::jsonb, revision FROM policy_object WHERE kind=$1 AND name=$2`, kind, name, object).Scan(&equal, &got)
		if err != nil || !equal || got != revision {
			t.Fatalf("%s %s: object matched=%t, revision=%d, error=%v", kind, name, equal, got, err)
		}
	}
	check("PolicyBinding", "mixed", clean, 8)
	check("PolicyBinding", "untouched", noConditions, 7)
	check("PolicySet", "mixed", legacy, 7)

	const update = `UPDATE policy_object SET object=$1 WHERE kind='PolicyBinding' AND name='mixed'`
	constraintViolation(t, exec(t, db, update, legacy), "23514")
	if err := exec(t, db, update, `{"status":{"conditions":[{"type":"EnvironmentReady","status":"True"}]}}`); err != nil {
		t.Fatalf("remaining service condition writers still work: %v", err)
	}
}

func TestPolicySetJSONKeepsSchemaBytesAndBindingChecks(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 12); err != nil {
		t.Fatal(err)
	}
	const set = `{ "spec" : {"argumentSchema":{"enum":["before\u0000after","before\ud800after"]}} }`
	if err := exec(t, db, `INSERT INTO policy_object (kind, name, uid, revision, object)
		VALUES ('PolicySet', 'opaque', $1, 1, $2)`, firstUID, set); err != nil {
		t.Fatal(err)
	}
	const insertBinding = `INSERT INTO policy_object (kind, name, uid, revision, object)
		VALUES ('PolicyBinding', 'binding', $1, 1, $2)`
	if err := exec(t, db, insertBinding, secondUID, `{"spec":{"expiresAt":"2026-12-01T00:00:00Z"}}`); err != nil {
		t.Fatal(err)
	}
	if err := schema.Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var wire string
	if err := db.QueryRowContext(t.Context(), `SELECT object FROM policy_object WHERE uid=$1`, firstUID).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	if wire != set {
		t.Fatalf("policy document = %s, want %s", wire, set)
	}
	const updateBinding = `UPDATE policy_object SET object=$2 WHERE uid=$1`
	for _, retired := range []string{"ActionsReady", "EgressReady"} {
		doc := `{"status":{"conditions":[{"type":"` + retired + `"}]}}`
		constraintViolation(t, exec(t, db, updateBinding, secondUID, doc), "23514")
	}
	if err := exec(t, db, updateBinding, secondUID, `{"spec":{"expiresAt":"2026-12-02T00:00:00Z"}}`); err != nil {
		t.Fatal(err)
	}
	var same bool
	if err := db.QueryRowContext(t.Context(), `SELECT binding_expires_at='2026-12-02T00:00:00Z'::timestamptz
		FROM policy_object WHERE uid=$1`, secondUID).Scan(&same); err != nil || !same {
		t.Fatalf("typed binding expiry was not updated: equal=%t, err=%v", same, err)
	}
}

func TestBindingWritesKeepOpaqueStringsAndProjectExpiry(t *testing.T) {
	store, db := openMigrated(t)
	ctx := t.Context()
	record := PolicyRecord{
		Kind: Binding, Name: "test-binding", UID: uuid.New(),
		Object: json.RawMessage(`{"spec":{"expiresAt":"2026-12-12T00:00:00Z"},"status":{"conditions":[{"type":"EnvironmentReady","message":"before\u0000middle\ud800after"}]}}`),
	}
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Insert(&record) }); err != nil {
		t.Fatal(err)
	}
	check := func(wantExpiry bool) {
		t.Helper()
		got, err := store.Policy(ctx, record.Kind, record.Name)
		if err != nil || string(got.Object) != string(record.Object) {
			t.Fatalf("read binding = %s, %v; want %s", got.Object, err, record.Object)
		}
		var matches bool
		if err := db.QueryRowContext(ctx, `SELECT binding_expires_at IS NOT DISTINCT FROM
			CASE WHEN $2::boolean THEN '2026-12-12T00:00:00Z'::timestamptz END FROM policy_object WHERE uid=$1`,
			record.UID, wantExpiry).Scan(&matches); err != nil || !matches {
			t.Fatalf("projected expiry matches = %t, %v; want present=%t", matches, err, wantExpiry)
		}
	}
	check(true)
	record.Object = json.RawMessage(strings.Replace(string(record.Object), `"expiresAt":"2026-12-12T00:00:00Z"`, "", 1))
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Update(&record) }); err != nil {
		t.Fatal(err)
	}
	check(false)
}
