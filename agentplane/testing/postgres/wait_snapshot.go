package postgres

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	undeclaredoutputs "github.com/agentydragon/ducktape/devinfra/testing"
)

// DumpWaitSnapshot records activity and locks before a timed-out test tears down its
// database. Use a separate connection to the fixture so a busy test connection, and
// a relation lock in a test's clone, don't prevent recording the wait. The catalog
// views include all clones on this test-only instance. Join a lock's database and
// relation OIDs to the catalogs of that database, not the observer's database.
func (db *Database) DumpWaitSnapshot(t testing.TB, reason string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Second)
	defer cancel()
	dsn := URLWithApplicationName(t, db.URL, "fixture_wait_snapshot")
	params := dsn.Query()
	params.Set("connect_timeout", "2")
	dsn.RawQuery = params.Encode()
	conn, err := sql.Open("postgres", dsn.String())
	if err != nil {
		t.Logf("open PostgreSQL fixture wait observer: %v", err)
		return
	}
	defer conn.Close()

	var snapshot []byte
	err = conn.QueryRowContext(ctx, `
		SELECT jsonb_pretty(jsonb_build_object(
		    'captured_at', clock_timestamp(),
		    'pg_stat_activity', COALESCE((
		        SELECT jsonb_agg(to_jsonb(activity) ORDER BY activity.pid)
		        FROM (
		            SELECT pid, datid, datname, application_name, backend_type, state,
		                xact_start, query_start, wait_event_type, wait_event, pg_blocking_pids(pid) AS blocking_pids
		            FROM pg_stat_activity
		            WHERE pid <> pg_backend_pid() AND datid IS NOT NULL
		        ) AS activity
		    ), '[]'::jsonb),
		    'pg_locks', COALESCE((
		        SELECT jsonb_agg(to_jsonb(locks) ORDER BY locks.pid, locks.locktype, locks.relation)
		        FROM pg_locks AS locks WHERE locks.pid IS DISTINCT FROM pg_backend_pid()
		    ), '[]'::jsonb)
		))`).Scan(&snapshot)
	if err != nil {
		t.Logf("capture PostgreSQL waits after %s: %v", reason, err)
		return
	}
	dir, err := undeclaredoutputs.Dir()
	if err != nil {
		t.Logf("create PostgreSQL wait artifact directory: %v", err)
		return
	}
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()+"-"+reason) + "-pg-waits.json"
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, append(snapshot, '\n'), 0o640); err != nil {
		t.Logf("write PostgreSQL wait artifact: %v", err)
		return
	}
	t.Logf("PostgreSQL waits after %s: %s", reason, path)
}
