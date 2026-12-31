package migrations

import (
	"context"
	"database/sql"
	"embed"
	"time"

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

// Standalone --migrate-only and fixtures run without serving settings.
var schema = withOptions(background.Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30,
})

// withOptions is the schema whose RequireFinished steps finish a backfill under options.
func withOptions(options background.Options) migrate.Schema {
	return migrate.Schema{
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
			goose.NewGoMigration(99, &goose.GoFunc{RunDB: Background.RequireFinished("recipe_protos", options)}, nil),
			goose.NewGoMigration(100, &goose.GoFunc{RunDB: Background.RequireFinished("intent_protos", options)}, nil),
			goose.NewGoMigration(101, &goose.GoFunc{RunDB: Background.RequireFinished("interrupt_protos", options)}, nil),
			goose.NewGoMigration(106, &goose.GoFunc{RunDB: Background.RequireFinished("session_identity_uids", options)}, nil),
		},
		Files: migrationFiles, Table: "central_sampler_goose_version", LockID: 7241821,
	}
}

// Up applies the sampler-owned Goose migrations; serving replicas then run the Background ones.
func Up(ctx context.Context, db *sql.DB) error { return upWithGrants(ctx, db, schema) }

func upWithGrants(ctx context.Context, db *sql.DB, schema migrate.Schema) error {
	if err := schema.Up(ctx, db); err != nil {
		return err
	}
	return grantCodeModeSupervisor(ctx, db, schema.LockID, codeModeSupervisorRole)
}

// UpWithOptions is Up with the serving Runner's limits for finishing a backfill.
func UpWithOptions(options background.Options) func(context.Context, *sql.DB) error {
	schema := withOptions(options)
	return func(ctx context.Context, db *sql.DB) error { return upWithGrants(ctx, db, schema) }
}

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }
