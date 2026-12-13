package migrations

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const gooseTable = "runner_gateway_dispatcher_goose_version"

func TestStagingUpgrade(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 42)
	postgres.Exec(t, db, `ALTER TABLE mailbox_entry DROP COLUMN sender_sandbox_uid;
 UPDATE historical_thread_watch_version SET version=97;
 DELETE FROM runner_gateway_dispatcher_goose_version WHERE version_id=42;
 INSERT INTO runner_gateway_dispatcher_goose_version(version_id,is_applied) SELECT generate_series(14,41),true`)
	for range 2 {
		if err := Up(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM mailbox_entry WHERE sender_sandbox_uid IS NOT NULL`) != 0 {
		t.Fatal("unexpected senders")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM historical_thread_watch_version WHERE version=97`) != 1 {
		t.Fatal("watch watermark changed")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM runner_gateway_dispatcher_goose_version WHERE version_id>0 AND is_applied`) != 31 {
		t.Fatal("unexpected history")
	}
}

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
	if err == nil || !strings.Contains(err.Error(), "empty database") {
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

func TestServiceProofUpgradeAndRollback(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 42)
	for _, insert := range []string{legacyDispatch, legacySession} {
		postgres.Exec(t, db, insert, delegatedProof, 1, 501)
	}
	migratetest.UpTo(t, db, schema, 43)
	// The previous writer can update state while its proof awaits backfill.
	postgres.Exec(t, db, "UPDATE dispatch SET reason='delivery' WHERE command_id='command-1'")
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := migratetest.Through(t, schema, 42).Up(t.Context(), db); err != nil {
		t.Fatalf("previous binary startup: %v", err)
	}
	if postgres.Count(t, db, "SELECT last_value FROM dispatch_version_seq") != 502 ||
		postgres.Count(t, db, "SELECT version FROM session_watch_version") != 501 {
		t.Fatal("backfill published spurious watch changes")
	}
	for _, table := range []string{"dispatch", "session"} {
		if n := postgres.Count(t, db, "SELECT count(*) FROM "+table+` WHERE service_attribution=$1::jsonb
			AND service_spiffe_id='spiffe://agentplane/actions' AND delegated_identity_name='recorded'
			AND delegated_identity_uid='00000000-0000-4000-8000-000000000001'
			AND action_request_id='00000000-0000-4000-8000-000000000002'
			AND action_execution_id='00000000-0000-4000-8000-000000000003'`, delegatedProof); n != 501 {
			t.Fatalf("%s: %d complete proofs after upgrade", table, n)
		}
	}
	// Exercise rollback writers after the upgrade, with the watch triggers back on.
	for _, insert := range []string{legacyDispatch, legacySession} {
		postgres.Exec(t, db, insert, `{"actor_spiffe_id":"spiffe://agentplane/app"}`, 502, 502)
	}
	for _, table := range []string{"dispatch", "session"} {
		if n := postgres.Count(t, db, "SELECT count(*) FROM "+table+` WHERE service_spiffe_id='spiffe://agentplane/app'
			AND delegated_identity_name IS NULL AND version > 501`); n != 1 {
			t.Fatalf("%s: missing direct proof or watch version from previous writer", table)
		}
	}
}

func TestInvalidHistoricalServiceProofRollsBackSchema(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 42)
	postgres.Exec(t, db, legacyDispatch, strings.Replace(delegatedProof, "00000000-0000-4000-8000-000000000001", "bad-uid", 1), 1, 1)
	postgres.Exec(t, db, legacySession, `{"actor_spiffe_id":"spiffe://agentplane/actions","identity":{"name":"partial"}}`, 1, 2)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "dispatch=1, session=2") || strings.Contains(err.Error(), "bad-uid") {
		t.Fatalf("expected counts without proof contents, got %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name IN ('dispatch','session') AND column_name='service_spiffe_id'`) != 0 {
		t.Fatal("failed upgrade changed the old schema")
	}
}

func TestServiceProofConstraints(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, legacyDispatch, nil, 1, 1)
	postgres.Exec(t, db, legacySession, nil, 1, 1)
	for table, workload := range map[string]string{"dispatch": "actor", "session": "creator"} {
		for _, fields := range []string{
			"service_spiffe_id=''",
			"service_spiffe_id='spiffe://agentplane/actions', delegated_identity_name='caller'",
			"delegated_identity_name='caller', delegated_identity_uid=gen_random_uuid(), action_request_id=gen_random_uuid(), action_execution_id=gen_random_uuid()",
			"service_spiffe_id='spiffe://agentplane/actions', delegated_identity_name='', delegated_identity_uid=gen_random_uuid(), action_request_id=gen_random_uuid(), action_execution_id=gen_random_uuid()",
			"service_spiffe_id='spiffe://agentplane/app', " + workload + "_identity_name='caller', " + workload + "_identity_uid='uid'",
			"service_spiffe_id='spiffe://agentplane/app', " + workload + "_identity_pod_name='pod', " + workload + "_identity_pod_uid='uid'",
			`service_spiffe_id='spiffe://agentplane/app', service_attribution='{"actor_spiffe_id":"spiffe://agentplane/actions"}'`,
			`service_attribution='{"actor_spiffe_id":"spiffe://agentplane/actions","action":{}}'`,
		} {
			postgres.RejectWrite(t, db, "UPDATE "+table+" SET "+fields)
		}
	}
}
