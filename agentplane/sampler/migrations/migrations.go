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

const recipesFile = "0057_provider_recipes.sql"

var schema = migrate.Schema{
	Files: migrationFiles, Dir: "schema", Table: "central_sampler_goose_version", LockID: 7241821,
	// Keep the same Goose version and final schema for databases that already ran the SQL.
	ExcludeNames: []string{recipesFile},
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(57, &goose.GoFunc{RunDB: migrateRecipes}, nil),
		goose.NewGoMigration(61, &goose.GoFunc{RunDB: retireRecipeInputs}, nil),
		goose.NewGoMigration(67, &goose.GoFunc{RunDB: fillRecipeRoutes}, nil),
	},
}

// Up applies the sampler-owned Goose SQL migrations.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }
