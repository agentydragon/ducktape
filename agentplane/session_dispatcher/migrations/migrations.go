// Package migrations owns Goose migrations for the Dispatcher database.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
)

//go:embed dispatcher/*.sql
var scripts embed.FS

var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(57, &goose.GoFunc{RunTx: indexHarnessStores}, nil),
		goose.NewGoMigration(58, &goose.GoFunc{RunTx: requireIndexedContinuations}, nil),
	},
	Files: scripts, Dir: "dispatcher", Table: "runner_gateway_dispatcher_goose_version", LockID: 0x4453_5043,
}

// Up applies the service-owned migrations before runtime startup.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// Use the same private continuation format as the activity writer. Only the
// Volume UID belongs in the lookup index, never a harness conversation ID.
func indexHarnessStores(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `ALTER TABLE public.session ADD COLUMN harness_store_uid uuid`); err != nil {
		return err
	}
	if err := backfillHarnessStores(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `CREATE INDEX session_harness_store ON public.session(harness_store_uid,session_id) WHERE harness_store_uid IS NOT NULL`)
	return err
}

func backfillHarnessStores(ctx context.Context, tx *sql.Tx) error {
	for {
		rows, err := tx.QueryContext(ctx, `SELECT session_id,native_continuation FROM public.session
 WHERE native_continuation IS NOT NULL AND harness_store_uid IS NULL ORDER BY session_id LIMIT 256 FOR UPDATE`)
		if err != nil {
			return err
		}
		pins := map[string]uuid.UUID{}
		for rows.Next() {
			var id string
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			uid, err := continuationStoreUID(id, raw)
			if err != nil {
				rows.Close()
				return err
			}
			pins[id] = uid
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(pins) == 0 {
			return nil
		}
		for id, uid := range pins {
			if _, err := tx.ExecContext(ctx, `UPDATE public.session SET harness_store_uid=$2 WHERE session_id=$1`, id, uid); err != nil {
				return err
			}
		}
	}
}

func continuationStoreUID(id string, raw []byte) (uuid.UUID, error) {
	pin := new(harnesshostpb.NativeContinuation)
	if err := proto.Unmarshal(raw, pin); err != nil {
		return uuid.Nil, fmt.Errorf("decode continuation for Session %s: %w", id, err)
	}
	uid, err := uuid.Parse(pin.HarnessStoreUid)
	if err != nil || uid == uuid.Nil || uid.String() != pin.HarnessStoreUid {
		return uuid.Nil, fmt.Errorf("invalid HarnessStore UID for Session %s", id)
	}
	return uid, nil
}

func requireIndexedContinuations(ctx context.Context, tx *sql.Tx) error {
	// The constraint needs this lock. Acquire it before repairing any rows so
	// writers cannot slip an unindexed pin in before the constraint commits.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE public.session IN ACCESS EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := backfillHarnessStores(ctx, tx); err != nil {
		return err
	}
	if err := verifyHarnessStoreIndex(ctx, tx); err != nil {
		return err
	}
	// Environments relies on this validated constraint for HarnessStore deletion.
	_, err := tx.ExecContext(ctx, `ALTER TABLE public.session ADD CONSTRAINT session_continuation_is_indexed CHECK (
 (native_continuation IS NULL) = (harness_store_uid IS NULL)
 AND harness_store_uid IS DISTINCT FROM '00000000-0000-0000-0000-000000000000'::uuid
 )`)
	return err
}

func verifyHarnessStoreIndex(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT session_id, native_continuation, harness_store_uid
 FROM public.session WHERE native_continuation IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		var indexed uuid.UUID
		if err := rows.Scan(&id, &raw, &indexed); err != nil {
			return err
		}
		uid, err := continuationStoreUID(id, raw)
		if err != nil {
			return err
		}
		if uid != indexed {
			return fmt.Errorf("HarnessStore UID disagrees with continuation for Session %s", id)
		}
	}
	return rows.Err()
}
