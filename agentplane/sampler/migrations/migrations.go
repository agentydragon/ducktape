package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/lib/pq"
	"github.com/pressly/goose/v3"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{Table: "central_sampler_background_migration"}

const (
	recipeJob    = "recipe_protos"
	intentJob    = "intent_protos"
	interruptJob = "interrupt_protos"
	identityJob  = "session_identity_uids"
)

//go:embed *.sql
var migrationFiles embed.FS

// Standalone --migrate-only and fixtures run without serving settings.
var schema = withOptions(background.Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30,
})

// withOptions is the schema whose retirement uses the serving Runner's lock bound.
func withOptions(options background.Options) migrate.Schema {
	return migrate.Schema{
		GoMigrations: []*goose.Migration{
			// The executor UID passes rewrote Session configurations and their History pins.
			goose.NewGoMigration(86, &goose.GoFunc{RunTx: Background.Retire(
				[]string{"sampler_session", "sampler_journal_protection"},
				"session_executor_uids", "session_executor_uids_historical",
			)}, nil),
			goose.NewGoMigration(90, &goose.GoFunc{RunTx: convertConversationState}, nil),
			// Preserve the gates before source columns are dropped or readers require UID-only configs.
			goose.NewGoMigration(99, &goose.GoFunc{RunTx: requireBackfill(recipeJob, "sampler_request_recipe")}, nil),
			goose.NewGoMigration(100, &goose.GoFunc{RunTx: requireBackfill(intentJob, "sampler_intent")}, nil),
			goose.NewGoMigration(101, &goose.GoFunc{RunTx: requireBackfill(interruptJob, "sampler_interrupt")}, nil),
			goose.NewGoMigration(106, &goose.GoFunc{RunTx: requireBackfill(identityJob, "sampler_session", "sampler_journal_protection")}, nil),
			goose.NewGoMigration(108, &goose.GoFunc{RunTx: retireFinished(options)}, nil),
		},
		Files: migrationFiles, Table: "central_sampler_goose_version", LockID: 7241821,
	}
}

// Up applies the sampler-owned Goose migrations without serving settings.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// UpWithOptions applies migrations and reconciles grants for the configured
// supervisor role. An empty role leaves grants alone for a legacy-only Sampler.
func UpWithOptions(options background.Options, supervisorRole string) func(context.Context, *sql.DB) error {
	schema := withOptions(options)
	return func(ctx context.Context, db *sql.DB) error {
		if err := schema.Up(ctx, db); err != nil {
			return err
		}
		if supervisorRole == "" {
			return nil
		}
		return grantCodeModeSupervisor(ctx, db, schema.LockID, supervisorRole)
	}
}

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }

func requireBackfill(name string, sources ...string) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		var finished bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT FROM central_sampler_background_migration WHERE name=$1 AND finished_at IS NOT NULL
		)`, name).Scan(&finished); err != nil || finished {
			return err
		}
		for _, table := range sources {
			var empty bool
			if err := tx.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT FROM "+pq.QuoteIdentifier(table)+")").Scan(&empty); err != nil {
				return err
			}
			if !empty {
				return fmt.Errorf("%s is not finished; run the previous Sampler release before upgrading", name)
			}
		}
		return nil
	}
}

func retireFinished(options background.Options) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, true)", fmt.Sprintf("%dms", options.LockTimeout.Milliseconds())); err != nil {
			return err
		}
		return Background.Retire([]string{"sampler_request_recipe", "sampler_intent", "sampler_interrupt", "sampler_session", "sampler_journal_protection"}, recipeJob, intentJob, interruptJob, identityJob)(ctx, tx)
	}
}
