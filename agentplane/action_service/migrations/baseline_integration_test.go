package migrations

import (
	"database/sql"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func cloneDatabase(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

func seed(t *testing.T, db *sql.DB) {
	t.Helper()
	postgres.Exec(t, db, `INSERT INTO action_request (id, idempotency_key, arguments, state, version, created_at, updated_at, title, caller_namespace, caller_name, action_group, action_name) VALUES ('00000000-0000-0000-0000-000000000001', 'key', '{"human":true}', 'denied', 1, now(), now(), 'keep', 'ns', 'name', 'group', 'action')`)
}

func TestFreshBaseline(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seed(t, db)
	if got := postgres.Count(t, db, `SELECT count(*) FROM action_service_goose_version WHERE version_id=23 AND is_applied`); got != 1 {
		t.Fatalf("baseline rows = %d", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM action_request WHERE arguments::jsonb='{"human":true}'::jsonb`); got != 1 {
		t.Fatalf("request rows = %d", got)
	}
}

func TestBaselineKeepsOpaqueValues(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seed(t, db)
	const raw = `{ "value" : "before\u0000after\ud800" }`
	const scopes = `[ "scope\u0000value" ]`
	postgres.Exec(t, db, `UPDATE action_request SET arguments=$1`, raw)
	postgres.Exec(t, db, `INSERT INTO action_execution(id,request_id,state,created_at,result)
		SELECT '00000000-0000-0000-0000-000000000002',id,'succeeded',now(),$1 FROM action_request`, raw)
	postgres.Exec(t, db, `INSERT INTO mcp_server_linkage(server_id,server_url,revision,scopes)
		VALUES ('retained','https://example.test',1,$1)`, scopes)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND column_name IN
		('arguments_jsonb','result_jsonb','error_jsonb','scope_jsonb','scopes_jsonb')`) != 0 {
		t.Fatal("legacy action payload copies remain")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM action_request WHERE arguments::text=$1`, raw) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM action_execution WHERE result::text=$1`, raw) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM mcp_server_linkage WHERE scopes::text=$1`, scopes) != 1 {
		t.Fatal("plain JSON payloads changed")
	}
}
