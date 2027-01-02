// Package migrations owns Goose migrations for the Dispatcher database.
package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{Table: "dispatcher_background_migration"}

//go:embed *.sql
var scripts embed.FS

var schema = migrate.Schema{
	Files: scripts,
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(96, &goose.GoFunc{RunTx: backfillSessionInterests}, nil),
	},
	Table: "runner_gateway_dispatcher_goose_version", LockID: 0x4453_5043,
}

// Provider reports the same schema versions as the startup migration.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }

// Up applies the service-owned migrations before runtime startup.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
