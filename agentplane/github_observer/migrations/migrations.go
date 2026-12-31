// Package migrations owns Goose migrations for the GitHub Observer's notifications database.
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

//go:embed *.sql
var scripts embed.FS

var Background = background.Set{
	Table:      "github_observer_background_migration",
	Migrations: binaryMigrations(),
}

func binaryMigrations() []background.Migration {
	var jobs []background.Migration
	for _, table := range observationTables {
		jobs = append(jobs, background.New(table.migrationName(), table.batch))
	}
	jobs = append(jobs, background.New(deliveryMigration, deliveryBatch))
	// A v65 writer could commit behind a finished cursor during the dual-write
	// rollout. The delivery trigger covered receipts, but not observations or work.
	for _, table := range observationTables {
		jobs = append(jobs, background.New(table.catchUpName(), table.batch))
	}
	return jobs
}

// Standalone --migrate-only and fixtures run without serving settings.
var schema = withOptions(background.Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30,
})

func UpWithOptions(options background.Options) func(context.Context, *sql.DB) error {
	return withOptions(options).Up
}

func withOptions(options background.Options) migrate.Schema {
	return migrate.Schema{
		Files: scripts, Table: "notification_service_goose_version",
		// Retain the advisory lock key shared with the previous Goose and Alembic migration paths.
		LockID: 0x4E4F_5446,
		GoMigrations: []*goose.Migration{
			goose.NewGoMigration(67, &goose.GoFunc{RunTx: Background.CreateTable}, nil),
			goose.NewGoMigration(68, &goose.GoFunc{RunTx: enqueueObservations(observationTable.migrationName)}, nil),
			goose.NewGoMigration(69, &goose.GoFunc{RunTx: Background.Enqueue(deliveryMigration)}, nil),
			goose.NewGoMigration(70, &goose.GoFunc{RunTx: enqueueObservations(observationTable.catchUpName)}, nil),
			goose.NewGoMigration(71, &goose.GoFunc{RunDB: requireProtos(options)}, nil),
		},
	}
}

func requireProtos(options background.Options) func(context.Context, *sql.DB) error {
	return func(ctx context.Context, db *sql.DB) error {
		for _, job := range binaryMigrations() {
			if err := Background.RequireFinished(job.Name, options)(ctx, db); err != nil {
				return err
			}
		}
		return nil
	}
}

// Up applies schema changes before the service starts. Goose serializes concurrent service starts with a session lock.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
