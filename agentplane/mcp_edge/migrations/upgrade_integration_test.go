package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func TestBaselinePreservesAppliedHistory(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO mcp_edge_goose_version(version_id,is_applied) VALUES(6,true),(7,true)`)
	postgres.Exec(t, db, `INSERT INTO external_connection(id,display_name,version,created_at,updated_at,bound_identity_name,bound_identity_uid)
 VALUES(gen_random_uuid(),'existing',1,now(),now(),'agent',gen_random_uuid())`)
	const applied = `SELECT count(*) FROM mcp_edge_goose_version WHERE version_id > 0`
	before := postgres.Count(t, db, applied)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, applied) != before || postgres.Count(t, db, `SELECT count(*) FROM external_connection WHERE bound_identity_name='agent'`) != 1 {
		t.Fatal("startup changed v8 history or identities")
	}
}

func TestBaselineRejectsOlderHistory(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.GetDBVersion(t.Context()); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO mcp_edge_goose_version(version_id,is_applied) VALUES(7,true)`)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "finish migration") {
		t.Fatalf("expected v7 upgrade instructions, got %v", err)
	}
}

func TestReaderCannotReadCredentials(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.AssertReaderAccess(t, db, "external_connection", "connection_enrollment", "oauth_authorization", "oauth_token")
}
