// Package migrations owns the Threads database schema.
package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

//go:embed threads/*.sql
var scripts embed.FS

var schema = migrate.Schema{Files: scripts, Dir: "threads", Table: "thread_service_goose_version", LockID: 0x54485244}

func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
