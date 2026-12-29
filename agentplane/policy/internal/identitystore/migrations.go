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
	Files: migrations.Files, Table: "policy_controller_goose_version", LockID: 0x5043_4944,
	GoMigrations: []*goose.Migration{recordBackfill, grantBackfill, evaluatorBackfill, gitSelectors, credentialUIDs, actionLists},
}

// Up applies the Policy Controller database's pending migrations. It is the up function migrate.Run takes.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
