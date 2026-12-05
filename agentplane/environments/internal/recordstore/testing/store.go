// Package recordstoretesting runs a listening Sandbox record store for tests, and changes its rows behind its back.
package recordstoretesting

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/lib/pq"
	"k8s.io/apimachinery/pkg/types"
)

// refusal is the SQLSTATE of a write RefuseWrites refuses.
const refusal = "ZR001"

var database *postgres.Database

// RunTests runs a test binary's tests with the PostgreSQL that Listening clones databases from; call it from TestMain.
func RunTests(run func() int) int {
	return postgres.RunIntegrationTests(run, postgres.NoMigrations, &database)
}

// Listening is a listening record store on a database of the test's own, migrated as the service migrates it, and
// that database.
func Listening(t *testing.T) (*recordstore.Store, *sql.DB) {
	t.Helper()
	if database == nil {
		t.Fatal("the record store requires PostgreSQL: call recordstoretesting.RunTests from TestMain")
	}
	url := database.Clone(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	records, err := recordstore.Open(ctx, url, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := records.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := records.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	return records, postgres.Open(t, url)
}

// Record writes sandbox as its row, with the Sandbox's own UID and resource version, and notifies its change as a
// store write does. Tests use it to record a Sandbox whose UID they chose.
func Record(t *testing.T, db *sql.DB, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	object, err := json.Marshal(sandbox)
	if err != nil {
		t.Fatal(err)
	}
	notified(t, db, sandbox.Namespace+"/"+sandbox.Name, `INSERT INTO sandbox_record (uid, namespace, name, object, resource_version)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (namespace, name)
		DO UPDATE SET uid = EXCLUDED.uid, object = EXCLUDED.object, resource_version = EXCLUDED.resource_version`,
		sandbox.UID, sandbox.Namespace, sandbox.Name, object, sandbox.ResourceVersion)
}

// Forget deletes the named Sandbox's row and notifies its change as a store write does.
func Forget(t *testing.T, db *sql.DB, name types.NamespacedName) {
	t.Helper()
	notified(t, db, name.Namespace+"/"+name.Name, `DELETE FROM sandbox_record WHERE namespace = $1 AND name = $2`,
		name.Namespace, name.Name)
}

// RefuseWrites makes db refuse each change of a Sandbox's row to an object satisfying condition, an SQL boolean
// expression over NEW.object (jsonb), until allow is called. The writer gets an error Refused recognizes.
func RefuseWrites(t *testing.T, db *sql.DB, condition string) (allow func()) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `CREATE FUNCTION refuse_sandbox_record_write() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			IF `+condition+` THEN
				RAISE EXCEPTION 'the test refuses this Sandbox record write' USING ERRCODE = '`+refusal+`';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER refuse_sandbox_record_write BEFORE UPDATE ON sandbox_record
			FOR EACH ROW EXECUTE FUNCTION refuse_sandbox_record_write()`); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `DROP TRIGGER refuse_sandbox_record_write ON sandbox_record;
			DROP FUNCTION refuse_sandbox_record_write()`); err != nil {
			t.Fatal(err)
		}
	}
}

// Refused reports whether err is, or wraps, a write RefuseWrites refused.
func Refused(err error) bool {
	var failed *pq.Error
	return errors.As(err, &failed) && failed.Code == refusal
}

// notified runs one statement that must change one row, and notifies key on recordstore.Channel in its transaction.
func notified(t *testing.T, db *sql.DB, key, statement string, args ...any) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(t.Context(), statement, args...)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		t.Fatalf("changed %d rows, %v; want one", changed, err)
	}
	if _, err := tx.ExecContext(t.Context(), `SELECT pg_notify($1, $2)`, recordstore.Channel, key); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// ChangeWithLostNotice writes sandbox over its row without the notice a store write sends, then ends the LISTEN
// connection of the store on db, which reconnects at once. The store is left as after a change committed while its
// listener was down: only the connection change tells it to read again.
func ChangeWithLostNotice(t *testing.T, db *sql.DB, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	object, err := json.Marshal(sandbox)
	if err != nil {
		t.Fatal(err)
	}
	result, err := db.ExecContext(t.Context(), `UPDATE sandbox_record SET object = $1, resource_version = $2
		WHERE namespace = $3 AND name = $4`, object, sandbox.ResourceVersion, sandbox.Namespace, sandbox.Name)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		t.Fatalf("changed %d rows, %v; want the Sandbox's one", changed, err)
	}
	// The listener's last statement is its LISTEN unless something pinged it (Store.Ready).
	var terminated int
	if err := db.QueryRowContext(t.Context(), `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
		WHERE datname = current_database() AND query ILIKE 'LISTEN %'`).Scan(&terminated); err != nil || terminated != 1 {
		t.Fatalf("terminated %d listeners, %v; want the store's one", terminated, err)
	}
}
