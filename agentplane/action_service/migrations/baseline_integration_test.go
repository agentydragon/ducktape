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
	if got := postgres.Count(t, db, `SELECT count(*) FROM action_service_goose_version WHERE version_id=25 AND is_applied`); got != 1 {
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

func TestRetireThreadResults(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 28)
	postgres.Exec(t, db, `INSERT INTO action_service_goose_version(version_id,is_applied) VALUES(29,true)`)
	postgres.Exec(t, db, `INSERT INTO action_service_background_migration(name) VALUES('thread_results')`)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("accepted an unfinished migration")
	}
	postgres.Exec(t, db, `UPDATE action_service_background_migration SET finished_at=now()`)
	for range 2 {
		if err := Up(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, "SELECT count(*) FROM action_service_background_migration WHERE name='thread_results'") != 0 ||
		postgres.Count(t, db, "SELECT count(*) FROM action_service_goose_version WHERE version_id IN (29,30) AND is_applied") != 2 {
		t.Fatal("expected to retire progress and retain Goose history")
	}
}

func TestRetireActionResultJSON(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 34)
	seed(t, db)
	postgres.Exec(t, db, `INSERT INTO action_execution(id, request_id, state, created_at, result)
		SELECT gen_random_uuid(), id, 'succeeded', now(), '{"original":true}' FROM action_request`)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("retired without a completion record")
	}
	postgres.Exec(t, db, `INSERT INTO action_service_background_migration(name,finished_at) VALUES('action_result_json',now())`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM action_execution WHERE result::text = '{"original":true}'`) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM action_service_background_migration`) != 0 ||
		postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns WHERE table_schema=current_schema()
			AND table_name='action_execution' AND column_name IN ('result_field','result_proto')`) != 0 {
		t.Fatal("expected the original JSON without temporary columns or migration progress")
	}
}

func TestReaderCannotReadCredentials(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.AssertReaderAccess(t, db, "action_request", "action_push_delivery", "action_push_subscription", "mcp_linkage_flow", "mcp_oauth_token_state")
}
