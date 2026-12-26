package recordstore

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/migrations"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

// Table and LockID are part of the deployed database; see migrate.Schema.
var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(21, &goose.GoFunc{RunTx: backfillEnvironments}, nil),
		goose.NewGoMigration(22, &goose.GoFunc{RunTx: catchUpEnvironments}, nil),
		goose.NewGoMigration(23, &goose.GoFunc{RunTx: removeCreateAnnotations}, nil),
		goose.NewGoMigration(25, &goose.GoFunc{RunTx: backfillDetails}, nil),
		goose.NewGoMigration(26, &goose.GoFunc{RunTx: verifyDetails}, nil),
	},
	Files: migrations.Files, Table: "environments_goose_version", LockID: 0x454E_5653,
}

// Up applies the Environments database's pending migrations. It is the up function migrate.Run takes.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
