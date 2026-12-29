package migrations

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestBaselinePreservesAppliedHistory(t *testing.T) {
	cluster, err := postgres.Start(t.Context(), postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cluster.Close() })
	db := postgres.Open(t, cluster.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, "INSERT INTO thread_service_goose_version(version_id, is_applied) VALUES (2, true)")
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM thread_service_goose_version WHERE version_id IN (2, 3) AND is_applied") != 2 {
		t.Fatal("startup changed Goose history")
	}
}
