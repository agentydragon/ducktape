// Package migratetest prepares historical Agentplane schemas for upgrade tests.
package migratetest

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

// UpTo applies migrations through version and returns the provider for subsequent upgrade steps.
func UpTo(t testing.TB, db *sql.DB, schema migrate.Schema, version int64) *goose.Provider {
	t.Helper()
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), version); err != nil {
		t.Fatalf("migrate %s through version %d: %v", schema.Table, version, err)
	}
	return provider
}
