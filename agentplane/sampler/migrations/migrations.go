package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{
	Table:      "central_sampler_background_migration",
	Migrations: []background.Migration{background.New(executorUIDsName, executorUIDs(16)), background.New(executorUIDsHistoricalName, executorUIDsHistorical(16))},
}

//go:embed *.sql
var migrationFiles embed.FS

var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(73, &goose.GoFunc{RunTx: Background.CreateTable}, nil),
		goose.NewGoMigration(78, &goose.GoFunc{RunTx: Background.Retire(
			[]string{"sampler_session", "sampler_intent", "sampler_event", "sampler_event_block"},
			"response_summary_events", "response_summary_blocks", "response_summary_intents", "session_placement_uids",
		)}, nil),
		// Report the empty initial pass to the App. Only reviewed selections can supply work.
		goose.NewGoMigration(80, &goose.GoFunc{RunTx: Background.Enqueue(executorUIDsName)}, nil),
		goose.NewGoMigration(83, &goose.GoFunc{RunTx: Background.Enqueue(executorUIDsHistoricalName)}, nil),
	},
	Files: migrationFiles, Table: "central_sampler_goose_version", LockID: 7241821,
}

// Up applies the sampler-owned Goose migrations; serving replicas then run the Background ones.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }
