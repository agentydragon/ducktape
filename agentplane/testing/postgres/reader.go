package postgres

import (
	"database/sql"
	"testing"
)

// AssertReaderAccess checks that agentplane_reader can read the granted table and none of the withheld ones.
func AssertReaderAccess(t testing.TB, db *sql.DB, granted string, withheld ...string) {
	t.Helper()
	readable := func(table string) bool {
		var allowed bool
		if err := db.QueryRowContext(t.Context(), `SELECT has_any_column_privilege('agentplane_reader', $1, 'SELECT')`, table).Scan(&allowed); err != nil {
			t.Fatal(err)
		}
		return allowed
	}
	if !readable(granted) {
		t.Errorf("agentplane_reader cannot read %s", granted)
	}
	for _, table := range withheld {
		if readable(table) {
			t.Errorf("agentplane_reader can read %s, which holds credentials", table)
		}
	}
}
