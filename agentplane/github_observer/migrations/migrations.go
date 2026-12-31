// Package migrations owns Goose migrations for the GitHub Observer's notifications database.
package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

//go:embed *.sql
var scripts embed.FS

// Background exposes completed jobs to the migration status service.
var Background = background.Set{Table: "github_observer_background_migration"}

var schema = migrate.Schema{
	Files: scripts, Table: "notification_service_goose_version",
	// Retain the advisory lock key shared with the previous Goose and Alembic migration paths.
	LockID: 0x4E4F_5446,
}

// Up applies schema changes before the service starts. Goose serializes concurrent service starts with a session lock.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
