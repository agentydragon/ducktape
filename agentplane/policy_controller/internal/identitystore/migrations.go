package identitystore

import (
	"context"
	"database/sql"
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var scripts embed.FS

// Table and LockID are part of the deployed database; see migrate.Schema.
var schema = migrate.Schema{
	Files: scripts, Dir: "migrations", Table: "policy_controller_goose_version", LockID: 0x5043_4944,
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(20, &goose.GoFunc{RunTx: backfillPolicyReferenceUIDs}, nil),
		goose.NewGoMigration(22, &goose.GoFunc{RunTx: backfillSetReferences}, nil),
		goose.NewGoMigration(23, &goose.GoFunc{RunTx: retireSetProjections}, nil),
		goose.NewGoMigration(25, &goose.GoFunc{RunTx: retireGrantNames}, nil),
		goose.NewGoMigration(26, &goose.GoFunc{RunTx: retireMixedGrantNames}, nil),
		goose.NewGoMigration(27, &goose.GoFunc{RunTx: pruneMissingGrantSets}, nil),
		goose.NewGoMigration(28, &goose.GoFunc{RunTx: retireSessionTargetNames}, nil),
		goose.NewGoMigration(30, &goose.GoFunc{RunTx: retireRoleSetNames}, nil),
	},
}

// Up applies the Policy Controller database's pending migrations. It is the up function migrate.Run takes.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
