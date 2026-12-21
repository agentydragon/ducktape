package recordstore

import (
	"context"
	"database/sql"
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

//go:embed migrations/*.sql
var scripts embed.FS

// Table and LockID are part of the deployed database; see migrate.Schema.
var schema = migrate.Schema{
	Files: scripts, Dir: "migrations", Table: "environments_goose_version", LockID: 0x454E_5653,
}

// Up applies the Environments database's pending migrations. It is the up function migrate.Run takes.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
