package recordstore

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
)

// The schema and the Go backfill share one transaction. PostgreSQL JSON extraction
// can reject escaped NULs in unrelated fields of a stored Sandbox.
//
//go:embed 00008_baseline.sql
var baselineSQL string

//go:embed migrations/*.sql
var scripts embed.FS

// Table and LockID are part of the deployed database; see migrate.Schema.
var schema = migrate.Schema{
	Files: scripts, Dir: "migrations", Table: "environments_goose_version", LockID: 0x454E_5653,
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(8, &goose.GoFunc{RunTx: baseline}, nil),
		goose.NewGoMigration(15, &goose.GoFunc{RunTx: migrateRuntimeAssignments}, nil),
		goose.NewGoMigration(16, &goose.GoFunc{RunTx: contractRuntimeAssignments}, nil),
	},
}

// Up applies the Environments database's pending migrations. It is the up function migrate.Run takes.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

func baseline(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, baselineSQL); err != nil {
		return err
	}
	pins, err := legacyTemplatePins(ctx, tx)
	if err != nil {
		return err
	}
	for sandbox, name := range pins {
		if _, err := tx.ExecContext(ctx, `UPDATE sandbox_record
			SET template_uid = (SELECT uid FROM environment_template WHERE name = $2) WHERE uid = $1`, sandbox, name); err != nil {
			return err
		}
	}
	// A replica from before this migration may still accept creates during a roll. Resolve only
	// on insertion. An unresolved reference must never adopt a template created later.
	_, err = tx.ExecContext(ctx, `CREATE FUNCTION pin_sandbox_template() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			SELECT uid INTO NEW.template_uid FROM environment_template
				WHERE name = NEW.object #>> '{spec,template}' FOR KEY SHARE;
			RETURN NEW;
		EXCEPTION WHEN untranslatable_character THEN
			-- JSON extraction can decode escapes even outside the selected field.
			RETURN NEW;
		END;
		$$;
		CREATE TRIGGER pin_sandbox_template BEFORE INSERT ON sandbox_record
		FOR EACH ROW WHEN (NEW.template_uid IS NULL) EXECUTE FUNCTION pin_sandbox_template()`)
	return err
}

func legacyTemplatePins(ctx context.Context, tx *sql.Tx) (map[uuid.UUID]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT uid, object FROM sandbox_record`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pins := make(map[uuid.UUID]string)
	for rows.Next() {
		var uid uuid.UUID
		var object []byte
		if err := rows.Scan(&uid, &object); err != nil {
			return nil, err
		}
		var record struct {
			Spec struct {
				Template string `json:"template"`
			} `json:"spec"`
		}
		if err := json.Unmarshal(object, &record); err != nil {
			return nil, err
		}
		if record.Spec.Template != "" && !strings.ContainsRune(record.Spec.Template, 0) {
			pins[uid] = record.Spec.Template
		}
	}
	return pins, rows.Err()
}
