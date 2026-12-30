// Package migrations owns Goose migrations for the History Service's `sandbox_service` database.
package migrations

import (
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{
	Table: "history_service_background_migration",
	Migrations: []background.Migration{
		background.New("payload_chunk_content", payloadChunkContent(1000, 4<<20)),
	},
}

//go:embed *.sql
var scripts embed.FS

// Schema is the History database's Goose migrations. Options are the serving Runner's, for RequireFinished.
func Schema(options background.Options) migrate.Schema {
	return migrate.Schema{
		Files: scripts,
		GoMigrations: []*goose.Migration{
			goose.NewGoMigration(60, &goose.GoFunc{RunTx: Background.Enqueue("payload_chunk_content")}, nil),
			goose.NewGoMigration(61, &goose.GoFunc{RunDB: Background.RequireFinished("payload_chunk_content", options)}, nil),
		},
		Table: "history_service_goose_version", LockID: 0x4849_5354,
	}
}
