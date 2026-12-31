package identitystore

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/policy/migrations"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

// Table and LockID are part of the deployed database; see migrate.Schema.
var schema = migrate.Schema{
	Files: migrations.Files,
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(50, &goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			return policyTransaction(ctx, tx, dropMissingSetReferences)
		}}, nil),
		goose.NewGoMigration(51, &goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			return policyTransaction(ctx, tx, copyPolicyTables)
		}}, nil),
		// 53 repeats 51. When 51's image directly follows one from before migration 49, replicas that write only
		// policy_object still serve while 51 runs. 53 ships in a later image, so every replica beside it writes both.
		goose.NewGoMigration(53, &goose.GoFunc{RunTx: func(ctx context.Context, tx *sql.Tx) error {
			return policyTransaction(ctx, tx, copyPolicyTables)
		}}, nil),
	},
	Table: "policy_controller_goose_version", LockID: 0x5043_4944,
}

// Up applies the Policy Controller database's pending migrations. It is the up function migrate.Run takes.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
