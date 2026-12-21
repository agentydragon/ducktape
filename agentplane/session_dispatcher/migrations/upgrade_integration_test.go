package migrations

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const gooseTable = "runner_gateway_dispatcher_goose_version"

func TestBaselineRejectsUnknownObjectsInFreshDatabase(t *testing.T) {
	db := openMigrationDatabase(t)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE unrecognized_data (value text); INSERT INTO unrecognized_data VALUES ('keep')`); err != nil {
		t.Fatal(err)
	}
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("baseline accepted an unrecognized database")
	}
	var value string
	if err := db.QueryRowContext(t.Context(), `SELECT value FROM unrecognized_data`).Scan(&value); err != nil || value != "keep" {
		t.Fatalf("unrecognized data changed: %q, %v", value, err)
	}
}

func TestBaselineRejectsSchemaWithoutHistory(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM "+gooseTable+" WHERE version_id>=14"); err != nil {
		t.Fatal(err)
	}
	err := Up(t.Context(), db)
	if err == nil || !strings.Contains(err.Error(), "unrecognized objects") {
		t.Fatalf("history-less schema error = %v", err)
	}
}

func openMigrationDatabase(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

// The previous store supplied only service_attribution for service callers.
const (
	legacyDispatch = `INSERT INTO dispatch
		(command_id, session_id, sandbox_name, sandbox_uid, command, created_at, updated_at, operation_value, state_value, service_attribution)
		SELECT 'command-' || n, 'target', 'sandbox', gen_random_uuid(), '', now(), now(), 1, 1, $1::jsonb
		FROM generate_series($2::int, $3::int) n`
	legacySession = `INSERT INTO session
		(session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value, service_attribution)
		SELECT 'session-' || n, 'sandbox', gen_random_uuid(), '', now(), now(), 1, $1::jsonb
		FROM generate_series($2::int, $3::int) n`
	delegatedProof = `{"actor_spiffe_id":"spiffe://agentplane/actions",
		"identity":{"name":"recorded","uid":"00000000-0000-4000-8000-000000000001"},
		"action":{"RequestID":"00000000-0000-4000-8000-000000000002","ExecutionID":"00000000-0000-4000-8000-000000000003"}}`
)
