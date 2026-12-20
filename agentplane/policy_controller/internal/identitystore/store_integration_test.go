package identitystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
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
	err := exec(t, store.db, `INSERT INTO policy_object (kind, name, uid, revision, object)
		VALUES ('ManagedServiceAccount', 'temporary', $1, 1, '{}')`, firstUID)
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
	constraintViolation(t, exec(t, db, claim, firstUID, "sandbox"), "23503")
	if err := insertIdentity(t, db, firstUID, "agent", nil); err != nil {
		t.Fatal(err)
	}
	constraintViolation(t, exec(t, db, claim, firstUID, "other"), "23514")
	postgres.Exec(t, db, claim, firstUID, "sandbox")
	constraintViolation(t, exec(t, db, claim, firstUID, "sandbox"), "23505")
}

func TestPolicySetJSONKeepsSchemaBytesAndBindingChecks(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 19)
	// Restore the v18 columns and checks so the upgrade runs with both kinds of document present.
	postgres.Exec(t, db, `ALTER TABLE policy_object
		DROP COLUMN binding_projection_supplied,
		ADD CONSTRAINT policy_binding_actions_ready_retired CHECK (
			CASE WHEN kind = 'PolicyBinding' THEN NOT jsonb_path_exists(object::jsonb, '$.status.conditions[*] ? (@.type == "ActionsReady")') ELSE TRUE END),
		ADD CONSTRAINT policy_binding_egress_ready_retired CHECK (
			CASE WHEN kind = 'PolicyBinding' THEN NOT jsonb_path_exists(object::jsonb, '$.status.conditions[*] ? (@.type == "EgressReady")') ELSE TRUE END)`)
	postgres.Exec(t, db, `CREATE OR REPLACE FUNCTION policy_binding_project_expiry() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		NEW.binding_expires_at := CASE WHEN NEW.kind = 'PolicyBinding' THEN (NEW.object #>> '{spec,expiresAt}')::timestamptz END;
		RETURN NEW;
	END;
	$$`)
	postgres.Exec(t, db, `UPDATE policy_controller_goose_version SET version_id = 18 WHERE version_id = 19`)
	const set = `{ "spec" : {"argumentSchema":{"enum":["before\u0000after","before\ud800after"]}} }`
	postgres.Exec(t, db, `INSERT INTO policy_object (kind, name, uid, revision, object)
		VALUES ('PolicySet', 'opaque', $1, 1, $2)`, firstUID, set)
	const insertBinding = `INSERT INTO policy_object (kind, name, uid, revision, object)
		VALUES ('PolicyBinding', 'binding', $1, 1, $2)`
	postgres.Exec(t, db, insertBinding, secondUID, `{"spec":{"policySets":["missing"],"expiresAt":"2026-12-01T00:00:00Z"}}`)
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
		doc := `{"spec":{"subject":{"namespace":"tools","name":"account"},"policySetRefs":[{"uid":"` + firstUID + `"}]},"status":{"conditions":[{"type":"` + retired + `"}]}}`
		constraintViolation(t, exec(t, db, updateBinding, secondUID, doc), "23514")
	}
	postgres.Exec(t, db, updateBinding, secondUID, `{"spec":{"expiresAt":"2026-12-02T00:00:00Z","subject":{"namespace":"tools","name":"account"},"policySetRefs":[{"uid":"11111111-1111-4111-8111-111111111111"}]}}`)
	var same bool
	if err := db.QueryRowContext(t.Context(), `SELECT binding_expires_at='2026-12-02T00:00:00Z'::timestamptz
		FROM policy_object WHERE uid=$1`, secondUID).Scan(&same); err != nil || !same {
		t.Fatalf("typed binding expiry was not updated: equal=%t, err=%v", same, err)
	}
}

func TestBindingWritesKeepOpaqueStringsAndProjectExpiry(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	record := PolicyRecord{
		Kind: Binding, Name: "test-binding", UID: uuid.New(),
		Object: json.RawMessage(`{"spec":{"expiresAt":"2026-12-12T00:00:00Z","subject":{"namespace":"tools","name":"account"},"policySetRefs":[{"uid":"11111111-1111-4111-8111-111111111111"}]},"status":{"conditions":[{"type":"EnvironmentReady","message":"before\u0000middle\ud800after"}]}}`),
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
		if err := store.db.QueryRowContext(ctx, `SELECT binding_expires_at IS NOT DISTINCT FROM
			CASE WHEN $2::boolean THEN '2026-12-12T00:00:00Z'::timestamptz END FROM policy_object WHERE uid=$1`,
			record.UID, wantExpiry).Scan(&matches); err != nil || !matches {
			t.Fatalf("projected expiry matches = %t, %v; want present=%t", matches, err, wantExpiry)
		}
	}
	check(true)
	record.Object = json.RawMessage(strings.Replace(string(record.Object), `"expiresAt":"2026-12-12T00:00:00Z",`, "", 1))
	if err := store.PolicyTransaction(ctx, func(tx *PolicyTx) error { return tx.Update(&record) }); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestBindingPinConstraint(t *testing.T) {
	store := openMigrated(t)
	const insert = `INSERT INTO policy_object (kind, name, uid, revision, object)
		VALUES ('PolicyBinding','binding',$1,1,$2)`
	const prefix = `{"spec":{"subject":{"namespace":"tools","name":"account"},"policySetRefs":`
	for _, refs := range []string{
		`null`, `[]`, `[{}]`, `[null]`, `[{"uid":null}]`, `[{"uid":"bad"}]`,
		`[{"uid":"00000000-0000-0000-0000-000000000000"}]`,
		`[{"name":"base","uid":"` + firstUID + `"}]`,
		`[{"uid":"` + firstUID + `","uid":"` + secondUID + `"}]`,
	} {
		constraintViolation(t, exec(t, store.db, insert, firstUID, prefix+refs+`}}`), "23514")
	}
	postgres.Exec(t, store.db, insert, firstUID, prefix+`[{"uid":"`+secondUID+`"}]}}`)
}
