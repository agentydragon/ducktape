// Package recordstoretesting runs a listening Sandbox record store for tests, and changes its rows behind its back.
package recordstoretesting

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

// Listening is a listening record store on a PostgreSQL of the test's own, and that database.
func Listening(t *testing.T) (*recordstore.Store, *sql.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	database, err := postgres.Start(ctx, postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	records, err := recordstore.Open(ctx, database.URL, 4)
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
	return records, postgres.Open(t, database.URL)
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
	result, err := db.ExecContext(t.Context(), `UPDATE sandbox_record SET object = $1, resource_version = $2, mirrored_at = now()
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
