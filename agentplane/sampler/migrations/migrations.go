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
	Files: migrationFiles, Table: "central_sampler_goose_version", LockID: 7241821,
}

// Up applies the sampler-owned Goose migrations; serving replicas then run the Background ones.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// Provider reads the Goose versions the database has applied and this binary knows.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }
