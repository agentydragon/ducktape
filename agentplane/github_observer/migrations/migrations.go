// Package migrations owns Goose migrations for the GitHub Observer's notifications database.
package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/pressly/goose/v3"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

//go:embed *.sql
var scripts embed.FS

var schema = migrate.Schema{
	Files: scripts, Table: "notification_service_goose_version",
	// Retain the advisory lock key shared with the previous Goose and Alembic migration paths.
	LockID: 0x4E4F_5446,
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(67, &goose.GoFunc{RunTx: observations}, nil),
		goose.NewGoMigration(68, &goose.GoFunc{RunTx: Background.CreateTable}, nil),
		goose.NewGoMigration(69, &goose.GoFunc{RunTx: Background.Enqueue(deliveryMigration)}, nil),
	},
}

// Up applies schema changes before the service starts. Goose serializes concurrent service starts with a session lock.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
