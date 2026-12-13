package migrations

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const gooseTable = "runner_gateway_dispatcher_goose_version"

func TestStagingUpgrade(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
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
	if postgres.Count(t, db, `SELECT count(*) FROM runner_gateway_dispatcher_goose_version WHERE version_id>0 AND is_applied`) != 29 {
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
