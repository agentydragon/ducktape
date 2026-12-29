package recordstore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestBaselinePreservesAppliedHistory(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, "INSERT INTO environments_goose_version(version_id, is_applied) VALUES (46, true)")
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM environments_goose_version WHERE version_id IN (46, 47) AND is_applied") != 2 {
		t.Fatal("startup changed Goose history")
	}
}
