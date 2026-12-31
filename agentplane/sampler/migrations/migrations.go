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
	Table: "central_sampler_background_migration",
	Migrations: []background.Migration{
		background.New("recipe_protos", recipeProtos(1000)),
		background.New("intent_protos", intentProtos(1000, 4<<20)),
		background.New("interrupt_protos", interruptProtos(1000, 4<<20)),
		background.New("session_identity_uids", sessionIdentityUIDs(1000)),
	},
}

//go:embed *.sql
var migrationFiles embed.FS

var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{
		// The executor UID passes rewrote Session configurations and their History pins.
		goose.NewGoMigration(86, &goose.GoFunc{RunTx: Background.Retire(
			[]string{"sampler_session", "sampler_journal_protection"},
			"session_executor_uids", "session_executor_uids_historical",
		)}, nil),
		goose.NewGoMigration(90, &goose.GoFunc{RunTx: convertConversationState}, nil),
		goose.NewGoMigration(95, &goose.GoFunc{RunTx: Background.Enqueue("recipe_protos")}, nil),
		goose.NewGoMigration(96, &goose.GoFunc{RunTx: Background.Enqueue("intent_protos")}, nil),
		goose.NewGoMigration(97, &goose.GoFunc{RunTx: Background.Enqueue("interrupt_protos")}, nil),
		goose.NewGoMigration(98, &goose.GoFunc{RunTx: Background.Enqueue("session_identity_uids")}, nil),
	},
	Files: migrationFiles, Table: "central_sampler_goose_version", LockID: 7241821,
}

// Up applies the sampler-owned Goose migrations; serving replicas then run the Background ones.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }
