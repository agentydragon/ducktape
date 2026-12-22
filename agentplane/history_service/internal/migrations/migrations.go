// Package migrations owns Goose migrations for the History Service's `sandbox_service` database.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

//go:embed history/*.sql
var scripts embed.FS

var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(38, &goose.GoFunc{RunTx: binaryAttachments}, nil),
		goose.NewGoMigration(39, &goose.GoFunc{RunTx: binaryEntities}, nil),
	},
	Files: scripts, Dir: "history", Table: "history_service_goose_version", LockID: 0x4849_5354,
}

// Up applies the service-owned migrations before runtime startup.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// Attached reserved field 9. A retired principal cannot establish an execution
// identity. Strip only that field so unrelated schema mismatches still fail.
func decodeAttachment(raw []byte, value *sessionpb.Attached) error {
	err := protojson.Unmarshal(raw, value)
	if err == nil {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || (fields["executionPrincipal"] == nil && fields["execution_principal"] == nil) {
		return err
	}
	delete(fields, "executionPrincipal")
	delete(fields, "execution_principal")
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return protojson.Unmarshal(data, value)
}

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
			if err := decodeAttachment(raw, &value); err != nil {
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

// A cursor keeps the backfill bounded without rescanning previously converted rows.
// The ALTER takes the table lock for the duration of the writer cutover.
func binaryEntities(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `ALTER TABLE thread_entity ADD COLUMN state_pb bytea;
 DECLARE entity_rows NO SCROLL CURSOR FOR SELECT entity_kind,state FROM thread_entity FOR UPDATE`); err != nil {
		return err
	}
	for {
		var kind string
		var raw []byte
		err := tx.QueryRowContext(ctx, "FETCH NEXT FROM entity_rows").Scan(&kind, &raw)
		if err == sql.ErrNoRows {
			break
		}
		if err != nil {
			return err
		}
		var value proto.Message
		switch kind {
		case "item":
			value = new(historypb.ThreadItem)
		case "command":
			value = new(historypb.ThreadCommand)
		case "lifecycle":
			value = new(historypb.ThreadLifecycle)
		case "view_state":
			value = new(historypb.ThreadViewState)
		case "confirmed_input":
			value = new(historypb.ThreadConfirmedInput)
		default:
			return fmt.Errorf("unknown thread entity kind %q", kind)
		}
		if err := protojson.Unmarshal(raw, value); err != nil {
			return fmt.Errorf("thread entity %s: %w", kind, err)
		}
		encoded, err := proto.Marshal(value)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE thread_entity SET state_pb=$1 WHERE CURRENT OF entity_rows", encoded); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `CLOSE entity_rows;
 ALTER TABLE thread_entity ALTER COLUMN state_pb SET NOT NULL, DROP COLUMN state;
 ALTER TABLE thread_entity RENAME COLUMN state_pb TO state`)
	return err
}
