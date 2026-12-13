package migrations

import (
	"database/sql"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

const (
	original  = "00000000-0000-4000-8000-000000000001"
	successor = "00000000-0000-4000-8000-000000000002"
)

func beforeTypedIdentities(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 6)
	postgres.Exec(t, db, `INSERT INTO external_connection (id, display_name, version, created_at, updated_at, bound_identity)
        VALUES (gen_random_uuid(), 'connection', 1, now(), now(), jsonb_build_object('name','agent','uid',$1::uuid))`, original)
	postgres.Exec(t, db, `INSERT INTO external_connection_grant
        (id, connection_id, revision, issuer, client_id, status, created_at, original_identity)
        SELECT gen_random_uuid(), id, 1, 'issuer', 'client', 'active', now(), bound_identity FROM external_connection`)
	postgres.Exec(t, db, `INSERT INTO connection_enrollment
        (id, handle_hash, issuer, client_id, redirect_uri, code_challenge, upstream_url, expires_at, version, caller_identity)
        SELECT gen_random_uuid(), 'hash', 'issuer', 'client', 'uri', 'challenge', 'upstream', now(), 1, bound_identity
        FROM external_connection`)
	return db
}

func TestIdentityUpgradeAndWriterOverlap(t *testing.T) {
	db := beforeTypedIdentities(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := migratetest.Through(t, schema, 6).Up(t.Context(), db); err != nil {
		t.Fatalf("rollback startup: %v", err)
	}
	check := func(table, column, uid string) {
		t.Helper()
		query := "SELECT count(*) FROM " + table + " WHERE " + column + "_name = 'agent' AND " + column + "_uid = $1::uuid AND " +
			column + " = jsonb_build_object('name','agent','uid',$1::uuid)"
		if postgres.Count(t, db, query, uid) != 1 {
			t.Fatalf("%s has inconsistent %s for %s", table, column, uid)
		}
	}
	check("external_connection", "bound_identity", original)
	check("external_connection_grant", "original_identity", original)
	check("connection_enrollment", "caller_identity", original)

	// The old writer rebinds to a new incarnation under the same name.
	postgres.Exec(t, db, `UPDATE external_connection SET bound_identity = jsonb_build_object('name','agent','uid',$1::uuid)`, successor)
	check("external_connection", "bound_identity", successor)
	postgres.Exec(t, db, `UPDATE external_connection SET bound_identity_name=NULL, bound_identity_uid=NULL`)
	if postgres.Count(t, db, "SELECT count(*) FROM external_connection WHERE bound_identity IS NULL") != 1 {
		t.Fatal("old reader still sees the cleared binding")
	}
	postgres.Exec(t, db, `UPDATE external_connection SET bound_identity_name='agent', bound_identity_uid=$1`, successor)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	check("external_connection", "bound_identity", successor)
	check("external_connection_grant", "original_identity", original)
	check("connection_enrollment", "caller_identity", original)
	if _, err := db.ExecContext(t.Context(), `UPDATE external_connection SET bound_identity_uid=NULL`); err == nil {
		t.Fatal("accepted a partial Identity")
	}
}

func TestMixedConnectionInserts(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	const insert = `INSERT INTO external_connection (id, display_name, version, created_at, updated_at,
    bound_identity, bound_identity_name, bound_identity_uid)
    VALUES (gen_random_uuid(), 'connection', 1, now(), now(), $1, $2, $3)`
	document := `{"name":"agent","uid":"` + original + `"}`
	postgres.Exec(t, db, insert, document, nil, nil)
	postgres.Exec(t, db, insert, nil, "agent", original)
	postgres.Exec(t, db, insert, nil, nil, nil)
	if postgres.Count(t, db, `SELECT count(*) FROM external_connection WHERE bound_identity=$1::jsonb
        AND bound_identity_name='agent' AND bound_identity_uid=$2`, document, original) != 2 {
		t.Fatal("old and new connection writers did not agree")
	}
	if _, err := db.ExecContext(t.Context(), insert, document, "agent", successor); err == nil {
		t.Fatal("accepted conflicting Identity UIDs")
	}
}

func TestIdentityUpgradeRejectsUnrepresentableHistory(t *testing.T) {
	for name, statement := range map[string]string{
		"legacy binding":    `UPDATE external_connection SET legacy_bound_caller='{"namespace":"ns","name":"sa"}'`,
		"legacy grant":      `UPDATE external_connection_grant SET original_identity=NULL, original_caller='{"namespace":"ns","name":"sa"}'`,
		"legacy enrollment": `UPDATE connection_enrollment SET caller_identity=NULL, caller='{"namespace":"ns","name":"sa"}'`,
		"missing UID":       `UPDATE external_connection SET bound_identity='{"name":"agent"}'`,
		"invalid UID":       `UPDATE connection_enrollment SET caller_identity='{"name":"agent","uid":"invalid"}'`,
	} {
		t.Run(name, func(t *testing.T) {
			db := beforeTypedIdentities(t)
			postgres.Exec(t, db, statement)
			if err := Up(t.Context(), db); err == nil {
				t.Fatal("upgrade silently accepted unrepresentable history")
			}
			if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns WHERE table_schema=current_schema()
                AND table_name='external_connection' AND column_name='bound_identity_uid'`) != 0 {
				t.Fatal("failed upgrade left partial schema")
			}
		})
	}
}
