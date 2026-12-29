// Package migrations owns Goose migrations for the History Service's `sandbox_service` database.
package migrations

import (
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{Table: "history_service_background_migration"}

//go:embed *.sql
var scripts embed.FS

// Schema is the History database's Goose migrations.
func Schema() migrate.Schema {
	return migrate.Schema{
		Files: scripts, Table: "history_service_goose_version", LockID: 0x4849_5354,
	}
}
