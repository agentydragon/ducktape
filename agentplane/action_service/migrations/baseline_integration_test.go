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
	if got := postgres.Count(t, db, `SELECT count(*) FROM action_service_goose_version WHERE version_id=39 AND is_applied`); got != 1 {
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
	postgres.Exec(t, db, `UPDATE action_request SET arguments=$1`, raw)
	postgres.Exec(t, db, `INSERT INTO action_execution(id,request_id,state,created_at,result)
		SELECT '00000000-0000-0000-0000-000000000002',id,'succeeded',now(),$1 FROM action_request`, raw)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM action_request WHERE arguments::text=$1`, raw) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM action_execution WHERE result::text=$1`, raw) != 1 {
		t.Fatal("plain JSON payloads changed")
	}
}

func TestDropActingIdentityPreservesNamedRequest(t *testing.T) {
	db := cloneDatabase(t)
	provider, err := Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 46); err != nil {
		t.Fatal(err)
	}
	seed(t, db)
	const retired = "f00d5abe-0000-4000-8000-000000000001"
	const named = "f00d5abe-0000-4000-8000-000000000002"
	postgres.Exec(t, db, `UPDATE action_request SET acting_identity_uid = $1, run_as_identity_uid = $2`, retired, named)

	if _, err := provider.UpTo(t.Context(), 47); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'action_request' AND column_name = 'acting_identity_uid'`); n != 0 {
		t.Fatalf("retired columns = %d, want 0", n)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM action_request
		WHERE idempotency_key = 'key' AND run_as_identity_uid = $1 AND arguments::jsonb = '{"human":true}'::jsonb`, named); n != 1 {
		t.Fatalf("preserved named requests = %d, want 1", n)
	}
}
