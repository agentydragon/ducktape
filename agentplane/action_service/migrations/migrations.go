// Package migrations owns Goose migrations for the Action Service's `actions` database.
package migrations

import (
	"context"
	"database/sql"
	"embed"

	"github.com/pressly/goose/v3"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{Table: "action_service_background_migration"}

//go:embed *.sql
var scripts embed.FS

var schema = migrate.Schema{
	Files: scripts, Table: "action_service_goose_version",
	GoMigrations: []*goose.Migration{
		// Goose 44 only enqueued the retired job. Existing databases keep its ledger row.
		goose.NewGoMigration(48, &goose.GoFunc{RunTx: retireCallerIdentityVotes}, nil),
	},
	// Retain the advisory lock key shared with the retired Alembic migration path.
	LockID: 0x4143_544E,
}

// No Decision means no approval by the retired policy kind, even if requests exist.
func retireCallerIdentityVotes(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout = '1s'"); err != nil {
		return err
	}
	return Background.Retire([]string{"action_decision"}, "caller_identity_votes")(ctx, tx)
}

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }

// Up applies this database's migrations with Goose before the service starts serving traffic.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
