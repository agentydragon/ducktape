// Package migratetest prepares historical Agentplane schemas for upgrade tests.
package migratetest

import (
	"database/sql"
	"fmt"
	"io/fs"
	"path"
	"testing"
	"testing/fstest"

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

// Through returns the migrations an older binary knew about, for testing its startup
// against a newer database. Use UpTo to prepare an older database with the current binary.
func Through(t testing.TB, schema migrate.Schema, version int64) migrate.Schema {
	t.Helper()
	entries, err := fs.ReadDir(schema.Files, schema.Dir)
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	bound := fmt.Sprintf("%05d_", version+1)
	for _, entry := range entries {
		if entry.Name() >= bound {
			continue
		}
		name := path.Join(schema.Dir, entry.Name())
		content, err := fs.ReadFile(schema.Files, name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: content, Mode: 0o644}
	}
	schema.Files = files
	return schema
}
