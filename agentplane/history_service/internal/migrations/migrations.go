// Package migrations owns Goose migrations for the History Service's `sandbox_service` database.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

//go:embed history/*.sql
var scripts embed.FS

var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{goose.NewGoMigration(38, &goose.GoFunc{RunTx: binaryAttachments}, nil)},
	Files:        scripts, Dir: "history", Table: "history_service_goose_version", LockID: 0x4849_5354,
}

// Up applies the service-owned migrations before runtime startup.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

func binaryAttachments(ctx context.Context, tx *sql.Tx) error {
	// ALTER locks out writers until conversion and the column swap commit together.
	if _, err := tx.ExecContext(ctx, "ALTER TABLE thread_history_summary ADD COLUMN attached_pb bytea"); err != nil {
		return err
	}
	var after string
	for {
		rows, err := tx.QueryContext(ctx, `SELECT thread_id,attached FROM thread_history_summary
 WHERE attached IS NOT NULL AND thread_id >= COALESCE(NULLIF($1,'')::uuid,'00000000-0000-0000-0000-000000000000') AND attached_pb IS NULL ORDER BY thread_id LIMIT 256`, after)
		if err != nil {
			return err
		}
		batch := make(map[string][]byte)
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&after, &raw); err != nil {
				rows.Close()
				return err
			}
			var value sessionpb.Attached
			if err := protojson.Unmarshal(raw, &value); err != nil {
				rows.Close()
				return fmt.Errorf("attachment %s: %w", after, err)
			}
			encoded, err := proto.Marshal(&value)
			if err != nil {
				rows.Close()
				return err
			}
			batch[after] = encoded
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for key, value := range batch {
			if _, err := tx.ExecContext(ctx, "UPDATE thread_history_summary SET attached_pb=$1 WHERE thread_id=$2", value, key); err != nil {
				return err
			}
		}
	}
	_, err := tx.ExecContext(ctx, `ALTER TABLE thread_history_summary DROP COLUMN attached;
 ALTER TABLE thread_history_summary RENAME COLUMN attached_pb TO attached`)
	return err
}
