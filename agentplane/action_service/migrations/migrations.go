// Package migrations owns Goose migrations for the Action Service's `actions` database.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{
	Table:      "action_service_background_migration",
	Migrations: []background.Migration{background.New(resultJob, convertResults)},
}

//go:embed *.sql
var scripts embed.FS

// Standalone --migrate-only and fixtures run without serving settings.
var schema = withOptions(background.Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30,
})

func withOptions(options background.Options) migrate.Schema {
	return migrate.Schema{
		GoMigrations: []*goose.Migration{
			goose.NewGoMigration(26, &goose.GoFunc{RunTx: binaryErrors}, nil),
			goose.NewGoMigration(28, &goose.GoFunc{RunTx: Background.CreateTable}, nil),
			goose.NewGoMigration(30, &goose.GoFunc{RunTx: Background.Retire(
				[]string{"action_execution"},
				"thread_results",
			)}, nil),
			goose.NewGoMigration(31, &goose.GoFunc{RunTx: Background.Enqueue(resultJob)}, nil),
			goose.NewGoMigration(32, &goose.GoFunc{RunDB: Background.RequireFinished(resultJob, options)}, nil),
		},
		Files: scripts, Table: "action_service_goose_version",
		// Retain the advisory lock key shared with the retired Alembic migration path.
		LockID: 0x4143_544E,
	}
}

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }

// Up applies this database's migrations with Goose before the service starts serving traffic.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// UpWithOptions uses the serving runner's limits when finishing the backfill.
func UpWithOptions(options background.Options) func(context.Context, *sql.DB) error {
	return withOptions(options).Up
}
