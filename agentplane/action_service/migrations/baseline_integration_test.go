package migrations

import (
	"database/sql"
	"os"
	"strings"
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

func TestRetireCallerIdentityVotes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		progress string
		wantErr  string
	}{
		{name: "missing completion", wantErr: "missing completion records: [caller_identity_votes]"},
		{name: "unfinished job", progress: "NULL", wantErr: "unfinished migrations: [caller_identity_votes]"},
		{name: "finished job", progress: "now()"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := cloneDatabase(t)
			provider, err := Provider(db)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := provider.UpTo(t.Context(), 43); err != nil {
				t.Fatal(err)
			}
			// Simulate an older binary that ran the now-retired enqueue migration.
			postgres.Exec(t, db, "INSERT INTO action_service_goose_version (version_id, is_applied) VALUES (44, true)")
			if _, err := provider.UpTo(t.Context(), 47); err != nil {
				t.Fatal(err)
			}
			seed(t, db)
			postgres.Exec(t, db, "INSERT INTO action_decision (id, request_id, verdict, provider, idempotency_key, decided_at) SELECT gen_random_uuid(), id, 'deny', 'human_operator', 'test-decision', now() FROM action_request")
			postgres.Exec(t, db, "INSERT INTO action_service_background_migration (name, rows_done) VALUES ('test_unrelated_work', 17)")
			if tc.progress != "" {
				postgres.Exec(t, db, "INSERT INTO action_service_background_migration (name, finished_at) VALUES ('caller_identity_votes', "+tc.progress+")")
			}

			err = Up(t.Context(), db)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("upgrade error = %v, want %q", err, tc.wantErr)
				}
				if got := postgres.Count(t, db, "SELECT count(*) FROM action_service_goose_version WHERE version_id = 48"); got != 0 {
					t.Fatalf("failed upgrade recorded %d retirement ledger rows", got)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if got := postgres.Count(t, db, "SELECT count(*) FROM action_service_goose_version WHERE version_id = 48 AND is_applied"); got != 1 {
					t.Fatalf("retirement ledger rows = %d, want 1", got)
				}
				if got := postgres.Count(t, db, "SELECT count(*) FROM action_service_background_migration WHERE name = 'caller_identity_votes'"); got != 0 {
					t.Fatalf("retired progress rows = %d, want 0", got)
				}
			}
			if got := postgres.Count(t, db, "SELECT count(*) FROM action_service_goose_version WHERE version_id = 44 AND is_applied"); got != 1 {
				t.Fatalf("historical enqueue ledger rows = %d, want 1", got)
			}
			if got := postgres.Count(t, db, "SELECT count(*) FROM action_decision JOIN action_request ON action_request.id = action_decision.request_id WHERE action_decision.idempotency_key = 'test-decision'"); got != 1 {
				t.Fatalf("preserved request and decision pairs = %d, want 1", got)
			}
			if got := postgres.Count(t, db, "SELECT count(*) FROM action_service_background_migration WHERE name = 'test_unrelated_work' AND rows_done = 17"); got != 1 {
				t.Fatalf("preserved unrelated progress rows = %d, want 1", got)
			}
		})
	}
}
