// Package migrations owns Goose migrations for the History Service's `sandbox_service` database.
package migrations

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	"github.com/pressly/goose/v3"
)

// Background tracks resumable migrations for this database.
var Background = background.Set{Table: "history_service_background_migration"}

const payloadChunkJob = "payload_chunk_content"

//go:embed *.sql
var scripts embed.FS

// Schema is the History database's Goose migrations. The retirement uses the serving Runner's lock bound.
func Schema(options background.Options) migrate.Schema {
	return migrate.Schema{
		Files: scripts,
		GoMigrations: []*goose.Migration{
			// Preserve the gate before Goose 64 drops the source column on older databases.
			goose.NewGoMigration(62, &goose.GoFunc{RunTx: checkPayloadChunksFinished}, nil),
			goose.NewGoMigration(65, &goose.GoFunc{RunTx: retirePayloadChunkJob(options)}, nil),
		},
		Table: "history_service_goose_version", LockID: 0x4849_5354,
	}
}

func checkPayloadChunksFinished(ctx context.Context, tx *sql.Tx) error {
	var complete bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT FROM history_service_background_migration WHERE name = $1 AND finished_at IS NOT NULL
	) OR NOT EXISTS (SELECT FROM session_view_payload_chunk)`, payloadChunkJob).Scan(&complete); err != nil {
		return err
	}
	if !complete {
		return errors.New("payload_chunk_content is not finished; run the previous History release before upgrading")
	}
	return nil
}

func retirePayloadChunkJob(options background.Options) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, true)", fmt.Sprintf("%dms", options.LockTimeout.Milliseconds())); err != nil {
			return err
		}
		return Background.Retire([]string{"session_view_payload_chunk"}, payloadChunkJob)(ctx, tx)
	}
}
