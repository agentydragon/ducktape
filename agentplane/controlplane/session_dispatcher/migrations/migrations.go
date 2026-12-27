// Package migrations owns Goose migrations for the Dispatcher database.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"fmt"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{Table: "dispatcher_background_migration"}

//go:embed *.sql
var scripts embed.FS

//go:embed 00057_harness_store.sql
var addHarnessStore string

var schema = migrate.Schema{
	GoMigrations: []*goose.Migration{
		goose.NewGoMigration(57, &goose.GoFunc{RunTx: indexHarnessStores}, nil),
		goose.NewGoMigration(58, &goose.GoFunc{RunTx: requireIndexedContinuations}, nil),
		goose.NewGoMigration(63, &goose.GoFunc{RunTx: Background.CreateTable}, nil),
		goose.NewGoMigration(65, &goose.GoFunc{RunTx: Background.Retire(
			[]string{"session"},
			"session_placement_uid",
		)}, nil),
	},
	Files: scripts, ExcludeNames: []string{"00057_harness_store.sql"},
	Table: "runner_gateway_dispatcher_goose_version", LockID: 0x4453_5043,
}

// Provider reports the same schema versions as the startup migration.
func Provider(db *sql.DB) (*goose.Provider, error) { return schema.Provider(db) }

// Up applies the service-owned migrations before runtime startup.
func Up(ctx context.Context, db *sql.DB) error { return schema.Up(ctx, db) }

// Use the same private continuation format as the activity writer. Only the
// Volume UID belongs in the lookup index, never a harness conversation ID.
func indexHarnessStores(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, addHarnessStore); err != nil {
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
			pin := new(harnesshostpb.NativeContinuation)
			if err := proto.Unmarshal(raw, pin); err != nil {
				rows.Close()
				return fmt.Errorf("decode continuation for Session %s: %w", id, err)
			}
			uid, err := uuid.Parse(pin.HarnessStoreUid)
			if err != nil || uid == uuid.Nil || uid.String() != pin.HarnessStoreUid {
				rows.Close()
				return fmt.Errorf("invalid HarnessStore UID for Session %s", id)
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

func requireIndexedContinuations(ctx context.Context, tx *sql.Tx) error {
	// The constraint needs this lock. Acquire it before repairing any rows so
	// writers cannot slip an unindexed pin in before the constraint commits.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE public.session IN ACCESS EXCLUSIVE MODE`); err != nil {
		return err
	}
	if err := backfillHarnessStores(ctx, tx); err != nil {
		return err
	}
	// Environments relies on this validated constraint for HarnessStore deletion.
	_, err := tx.ExecContext(ctx, `ALTER TABLE public.session ADD CONSTRAINT session_continuation_is_indexed CHECK (
 (native_continuation IS NULL) = (harness_store_uid IS NULL)
 AND harness_store_uid IS DISTINCT FROM '00000000-0000-0000-0000-000000000000'::uuid
 )`)
	return err
}
