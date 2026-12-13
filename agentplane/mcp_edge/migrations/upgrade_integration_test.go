package migrations

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/connections"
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

func beforeV7Identities(t *testing.T) *sql.DB {
	t.Helper()
	db := beforeTypedIdentities(t)
	migratetest.UpTo(t, db, schema, 7)
	return db
}

func TestIdentityUpgradeAndWriterOverlap(t *testing.T) {
	db := beforeTypedIdentities(t)
	// Keep this test on v7: it covers the old JSONB writer while the v7 trigger is present.
	migratetest.UpTo(t, db, schema, 7)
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
	if err := migratetest.Through(t, schema, 7).Up(t.Context(), db); err != nil {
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
	// Keep this test on v7: it covers old and new inserts while compatibility columns exist.
	migratetest.UpTo(t, db, schema, 7)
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
			if err := migratetest.Through(t, schema, 7).Up(t.Context(), db); err == nil {
				t.Fatal("upgrade silently accepted unrepresentable history")
			}
			if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns WHERE table_schema=current_schema()
                AND table_name='external_connection' AND column_name='bound_identity_uid'`) != 0 {
				t.Fatal("failed upgrade left partial schema")
			}
		})
	}
}

func TestIdentityRetirementDropsOnlyRollbackStorage(t *testing.T) {
	db := beforeV7Identities(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	for _, column := range []struct{ table, name string }{
		{"external_connection", "bound_caller"},
		{"external_connection", "legacy_bound_caller"},
		{"external_connection", "bound_identity"},
		{"external_connection_grant", "original_caller"},
		{"external_connection_grant", "original_identity"},
		{"connection_enrollment", "caller"},
		{"connection_enrollment", "caller_identity"},
	} {
		if got := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, column.table, column.name); got != 0 {
			t.Errorf("retired column %s.%s remains", column.table, column.name)
		}
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name IN
		('external_connection', 'external_connection_grant', 'connection_enrollment') AND data_type = 'jsonb'`); got != 0 {
		t.Fatalf("%d MCP JSONB columns remain", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal
		AND tgname IN ('sync_bound_identity', 'sync_original_identity', 'sync_caller_identity')`); got != 0 {
		t.Fatalf("%d identity synchronization triggers remain", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM pg_proc WHERE pronamespace = current_schema()::regnamespace
		AND proname IN ('sync_bound_identity', 'sync_original_identity', 'sync_caller_identity', 'mcp_identity_document')`); got != 0 {
		t.Fatalf("%d identity compatibility functions remain", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM pg_constraint WHERE conname IN
		('external_connection_bound_caller_retired', 'external_connection_no_legacy_caller',
		 'external_connection_grant_no_legacy_caller', 'connection_enrollment_no_legacy_caller',
		 'bound_identity_matches_document', 'original_identity_matches_document', 'caller_identity_matches_document')`); got != 0 {
		t.Fatalf("%d legacy column constraints remain", got)
	}

	for _, pair := range []struct{ table, name, uid string }{
		{"external_connection", "bound_identity", "bound_identity_uid"},
		{"external_connection_grant", "original_identity", "original_identity_uid"},
		{"connection_enrollment", "caller_identity", "caller_identity_uid"},
	} {
		if got := postgres.Count(t, db, "SELECT count(*) FROM "+pair.table+" WHERE "+pair.name+"_name = 'agent' AND "+pair.uid+" = $1::uuid", original); got != 1 {
			t.Errorf("typed reference %s.%s lost its stored Identity", pair.table, pair.name)
		}
		if got := postgres.Count(t, db, `SELECT count(*) FROM pg_constraint WHERE conrelid = $1::regclass
			AND conname = $2 AND contype = 'c' AND convalidated`, pair.table, pair.name+"_complete"); got != 1 {
			t.Errorf("typed pair constraint %s.%s_complete missing or unvalidated", pair.table, pair.name)
		}
		if _, err := db.ExecContext(t.Context(), "UPDATE "+pair.table+" SET "+pair.uid+" = NULL WHERE "+pair.name+"_name = 'agent'"); err == nil {
			t.Errorf("typed pair constraint %s.%s_complete accepted a partial reference", pair.table, pair.name)
		}
	}
}

func TestIdentityRetirementRejectsLegacyConsent(t *testing.T) {
	for _, legacy := range []struct{ table, column, constraint string }{
		{"external_connection", "bound_caller", "external_connection_bound_caller_retired"},
		{"external_connection", "legacy_bound_caller", "external_connection_no_legacy_caller"},
		{"external_connection_grant", "original_caller", "external_connection_grant_no_legacy_caller"},
		{"connection_enrollment", "caller", "connection_enrollment_no_legacy_caller"},
	} {
		t.Run(legacy.table+"."+legacy.column, func(t *testing.T) {
			db := beforeV7Identities(t)
			postgres.Exec(t, db, "ALTER TABLE "+legacy.table+" DROP CONSTRAINT "+legacy.constraint)
			postgres.Exec(t, db, "UPDATE "+legacy.table+" SET "+legacy.column+` = '{"namespace":"ns","name":"sa"}'::jsonb`)
			if err := Up(t.Context(), db); err == nil {
				t.Fatal("retirement accepted legacy consent")
			}
			if got := postgres.Count(t, db, `SELECT count(*) FROM mcp_edge_goose_version WHERE version_id = 8`); got != 0 {
				t.Fatalf("failed migration recorded version 8: %d", got)
			}
		})
	}
}

func TestIdentityRetirementRejectsDivergentDocuments(t *testing.T) {
	for _, document := range []struct{ table, column, constraint, trigger string }{
		{"external_connection", "bound_identity", "bound_identity_matches_document", "sync_bound_identity"},
		{"external_connection_grant", "original_identity", "original_identity_matches_document", "sync_original_identity"},
		{"connection_enrollment", "caller_identity", "caller_identity_matches_document", "sync_caller_identity"},
	} {
		t.Run(document.table, func(t *testing.T) {
			db := beforeV7Identities(t)
			postgres.Exec(t, db, "ALTER TABLE "+document.table+" DROP CONSTRAINT "+document.constraint)
			postgres.Exec(t, db, "DROP TRIGGER "+document.trigger+" ON "+document.table)
			postgres.Exec(t, db, "UPDATE "+document.table+" SET "+document.column+` = '{"name":"divergent"}'::jsonb`)
			if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "document differs from its typed reference") {
				t.Fatal("retirement accepted a document that differs from its typed reference")
			}
			if got := postgres.Count(t, db, `SELECT count(*) FROM mcp_edge_goose_version WHERE version_id = 8`); got != 0 {
				t.Fatalf("failed migration recorded version 8: %d", got)
			}
		})
	}
}

func TestIdentityRetirementRequiresDocumentEqualityConstraints(t *testing.T) {
	for _, constraint := range []struct{ table, name string }{
		{"external_connection", "bound_identity_matches_document"},
		{"external_connection_grant", "original_identity_matches_document"},
		{"connection_enrollment", "caller_identity_matches_document"},
	} {
		t.Run(constraint.table, func(t *testing.T) {
			db := beforeV7Identities(t)
			postgres.Exec(t, db, "ALTER TABLE "+constraint.table+" DROP CONSTRAINT "+constraint.name)
			if err := Up(t.Context(), db); err == nil {
				t.Fatal("retirement accepted missing document equality constraint")
			}
			if got := postgres.Count(t, db, `SELECT count(*) FROM mcp_edge_goose_version WHERE version_id = 8`); got != 0 {
				t.Fatalf("failed migration recorded version 8: %d", got)
			}
		})
	}
}

func TestIdentityRetirementRequiresTypedPairConstraints(t *testing.T) {
	db := beforeV7Identities(t)
	postgres.Exec(t, db, `ALTER TABLE external_connection DROP CONSTRAINT bound_identity_complete`)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("retirement accepted a schema without its typed pair constraint")
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM mcp_edge_goose_version WHERE version_id = 8`); got != 0 {
		t.Fatalf("failed migration recorded version 8: %d", got)
	}
}

func TestV7ServingOnRetiredSchema(t *testing.T) {
	db := beforeV7Identities(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := migratetest.Through(t, schema, 7).Up(t.Context(), db); err != nil {
		t.Fatalf("v7 startup on v8 schema: %v", err)
	}

	var connectionID string
	if err := db.QueryRowContext(t.Context(), `SELECT id::text FROM external_connection`).Scan(&connectionID); err != nil {
		t.Fatal(err)
	}
	service := connections.NewService(connections.NewStore(db, nil, nil, connections.ClaimsOff()), nil, nil)
	response, err := service.GetConnection(t.Context(), &connection_servicepb.GetConnectionRequest{ConnectionId: connectionID})
	if err != nil {
		t.Fatalf("v7 Connection read on v8 schema: %v", err)
	}
	got := response.GetConnection()
	if got.GetBoundIdentity().GetName() != "agent" || got.GetBoundIdentity().GetUid() != original ||
		len(got.GetGrants()) != 1 || got.GetGrants()[0].GetIdentity().GetUid() != original {
		t.Fatalf("v7 read returned wrong typed identity data: %+v", got)
	}
	updated, err := service.UpdateConnection(t.Context(), &connection_servicepb.UpdateConnectionRequest{
		ConnectionId: connectionID, ExpectedVersion: 1, DisplayName: "renamed by v7",
	})
	if err != nil {
		t.Fatalf("v7 Connection write on v8 schema: %v", err)
	}
	if updated.GetConnection().GetDisplayName() != "renamed by v7" || updated.GetConnection().GetBoundIdentity().GetUid() != original {
		t.Fatalf("v7 update changed typed Identity data: %+v", updated.GetConnection())
	}
}
