package recordstore

import (
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func prepareSessions(t *testing.T) (string, *sql.DB) {
	t.Helper()
	ctx := t.Context()
	raw := integrationDatabase.Clone(t)
	db := postgres.Open(t, raw)
	if err := migrations.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := Prepare(ctx, raw); err != nil {
		t.Fatal(err)
	}
	return raw, db
}

func TestUnpublishedImport(t *testing.T) {
	ctx := t.Context()
	raw, db := prepareSessions(t)
	if err := Prepare(ctx, raw); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var isolated bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('sandbox_record') IS NULL AND to_regclass('dispatch') IS NOT NULL`).Scan(&isolated); err != nil || !isolated {
		t.Fatalf("schema isolation %v: %v", isolated, err)
	}
	if err := selectSchema(ctx, tx, "environment_import"); err != nil {
		t.Fatal(err)
	}
}
