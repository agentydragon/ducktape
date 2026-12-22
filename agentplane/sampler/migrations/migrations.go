package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

//go:embed schema/*.sql
var migrationFiles embed.FS

var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(73, &goose.GoFunc{RunTx: Background.CreateTable}, nil),
		goose.NewGoMigration(74, &goose.GoFunc{RunTx: Background.Enqueue("response_summary_events")}, nil),
		goose.NewGoMigration(75, &goose.GoFunc{RunTx: Background.Enqueue("response_summary_blocks")}, nil),
		goose.NewGoMigration(76, &goose.GoFunc{RunTx: Background.Enqueue("response_summary_intents")}, nil),
	},
	Files: migrationFiles, Dir: "schema", Table: "central_sampler_goose_version", LockID: 7241821,
}

// Up applies the sampler-owned Goose migrations; serving replicas then run the Background ones.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }
