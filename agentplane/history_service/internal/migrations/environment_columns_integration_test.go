package migrations

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

type recorded struct{ sandboxName, sandboxUID, environmentName, environmentUID sql.NullString }

func recordedEnvironment(t *testing.T, db *sql.DB, id uuid.UUID) recorded {
	t.Helper()
	var r recorded
	if err := db.QueryRowContext(t.Context(), `SELECT sandbox_name, sandbox_uid, environment_name, environment_uid
		FROM session_history WHERE id=$1`, id).Scan(&r.sandboxName, &r.sandboxUID, &r.environmentName, &r.environmentUID); err != nil {
		t.Fatal(err)
	}
	return r
}

func both(name string, uid *string) recorded {
	n := sql.NullString{String: name, Valid: true}
	u := sql.NullString{}
	if uid != nil {
		u = sql.NullString{String: *uid, Valid: true}
	}
	return recorded{sandboxName: n, sandboxUID: u, environmentName: n, environmentUID: u}
}

// Old and new History replicas overlap while the migration rolls: each writes only its own column
// pair, and both must read the other's writes.
func TestEnvironmentColumnsMirrorBothWriterGenerations(t *testing.T) {
	db := baselineDB(t)
	provider := migratetest.UpTo(t, db, schema, 33)
	retained, legacy := uuid.New(), uuid.New()
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor,sandbox_namespace,sandbox_name,sandbox_uid)
		VALUES($1,0,'test-namespace','retained-environment','retained-uid'),
		      ($2,0,'test-namespace','legacy-environment',NULL)`, retained, legacy)
	if _, err := provider.UpTo(t.Context(), 35); err != nil {
		t.Fatal(err)
	}
	uid := func(s string) *string { return &s }
	if got, want := recordedEnvironment(t, db, retained), both("retained-environment", uid("retained-uid")); got != want {
		t.Errorf("retained row: %+v, want %+v", got, want)
	}
	if got, want := recordedEnvironment(t, db, legacy), both("legacy-environment", nil); got != want {
		t.Errorf("name-only row: %+v, want %+v", got, want)
	}

	oldWriter, newWriter := uuid.New(), uuid.New()
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor,sandbox_namespace,sandbox_name,sandbox_uid)
		VALUES($1,0,'test-namespace','old-environment',NULL)`, oldWriter)
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor,sandbox_namespace,environment_name,environment_uid)
		VALUES($1,0,'test-namespace','new-environment',NULL)`, newWriter)
	if got, want := recordedEnvironment(t, db, oldWriter), both("old-environment", nil); got != want {
		t.Errorf("old-writer insert: %+v, want %+v", got, want)
	}
	if got, want := recordedEnvironment(t, db, newWriter), both("new-environment", nil); got != want {
		t.Errorf("new-writer insert: %+v, want %+v", got, want)
	}

	// Each generation fills a missing UID on a legacy record with its own column.
	postgres.Exec(t, db, `UPDATE session_history SET sandbox_uid='old-filled-uid' WHERE id=$1`, oldWriter)
	postgres.Exec(t, db, `UPDATE session_history SET environment_uid='new-filled-uid' WHERE id=$1`, newWriter)
	if got, want := recordedEnvironment(t, db, oldWriter), both("old-environment", uid("old-filled-uid")); got != want {
		t.Errorf("old-writer UID fill: %+v, want %+v", got, want)
	}
	if got, want := recordedEnvironment(t, db, newWriter), both("new-environment", uid("new-filled-uid")); got != want {
		t.Errorf("new-writer UID fill: %+v, want %+v", got, want)
	}
	// An update that touches neither pair keeps them.
	postgres.Exec(t, db, `UPDATE session_history SET last_cursor=1 WHERE id=$1`, newWriter)
	if got, want := recordedEnvironment(t, db, newWriter), both("new-environment", uid("new-filled-uid")); got != want {
		t.Errorf("unrelated update: %+v, want %+v", got, want)
	}
}

func TestDroppingSandboxColumnsKeepsRecordedEnvironments(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, schema, 35)
	retained, legacy := uuid.New(), uuid.New()
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor,environment_name,environment_uid)
		VALUES($1,0,'retained-environment','retained-uid'), ($2,0,'legacy-environment',NULL)`, retained, legacy)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM session_history WHERE id=$1
		AND environment_name='retained-environment' AND environment_uid='retained-uid'`, retained) != 1 {
		t.Error("dropping the sandbox columns lost a recorded environment")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM session_history WHERE id=$1
		AND environment_name='legacy-environment' AND environment_uid IS NULL`, legacy) != 1 {
		t.Error("dropping the sandbox columns lost a name-only record")
	}
}
