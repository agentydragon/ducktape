package journal

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"

	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/pressly/goose/v3"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const journalMigrationTableName = "runner_goose_version"

type gooseZapLogger struct{ logger *zap.SugaredLogger }

func (l gooseZapLogger) Printf(format string, args ...any) { l.logger.Infof(format, args...) }
func (l gooseZapLogger) Fatalf(format string, args ...any) { l.logger.Fatalf(format, args...) }

//go:embed migrations/schema.sql
var journalSchema string

func migrateJournalSchema(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(
		goose.DialectSQLite3, db, nil,
		goose.WithTableName(journalMigrationTableName),
		goose.WithDisableGlobalRegistry(true),
		goose.WithGoMigrations(
			goose.NewGoMigration(7, &goose.GoFunc{RunTx: applyJournalBaseline}, nil),
			goose.NewGoMigration(8, &goose.GoFunc{RunTx: removeLegacyEventPayload}, nil),
		),
		goose.WithLogger(gooseZapLogger{logger: zap.L().Sugar()}),
	)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

// Removing the payload rewrites the table. This migration is deliberately
// gated by the operator's retirement of all journals with legacy events.
func removeLegacyEventPayload(ctx context.Context, tx *sql.Tx) error {
	var indexed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type = 'index' AND name = 'event_entry_kind_cursor')`).Scan(&indexed); err != nil {
		return err
	}
	if !indexed {
		return errors.New("retire this legacy journal before removing the EventEntry payload")
	}
	var legacy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM event_entry WHERE kind IS NULL LIMIT 1)`).Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		return errors.New("retire this legacy journal before removing the EventEntry payload")
	}
	var sourceID string
	if err := tx.QueryRowContext(ctx, "SELECT source_id FROM checkpoint WHERE id = 1").Scan(&sourceID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT cursor,kind,timestamp_seconds,timestamp_nanos,metadata,details,payload FROM event_entry ORDER BY cursor")
	if err != nil {
		return err
	}
	for rows.Next() {
		var cursor, kind, seconds, nanos int64
		var metadata, details, payload []byte
		if err := rows.Scan(&cursor, &kind, &seconds, &nanos, &metadata, &details, &payload); err != nil {
			rows.Close()
			return err
		}
		entry, err := decodeStoredEvent(kind, seconds, nanos, metadata, details, sourceID, uint64(cursor))
		old := &eventlogpb.EventEntry{}
		if err == nil {
			err = proto.Unmarshal(payload, old)
		}
		if err != nil {
			rows.Close()
			return fmt.Errorf("cannot verify event %d against its legacy payload; retain this journal: %w", cursor, err)
		}
		if !proto.Equal(entry, old) {
			rows.Close()
			return fmt.Errorf("event %d differs from its legacy payload; retain this journal", cursor)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "ALTER TABLE event_entry DROP COLUMN payload")
	return err
}

func applyJournalBaseline(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, "SELECT max(version_id) FROM runner_goose_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		var occupied bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master
			WHERE name NOT LIKE 'sqlite_%' AND name <> 'runner_goose_version')`).Scan(&occupied); err != nil {
			return err
		}
		if !occupied {
			_, err := tx.ExecContext(ctx, journalSchema)
			return err
		}
	case 4:
		var complete bool
		if err := tx.QueryRowContext(ctx, `SELECT
			(SELECT is_applied FROM runner_goose_version WHERE version_id=4 ORDER BY id DESC LIMIT 1)
			AND (SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN
				('event_entry','command','checkpoint','seal','turn_boundary','debug_checkpoint',
				 'native_request','native_request_command')) = 8
			AND NOT EXISTS (SELECT 1 FROM pragma_foreign_key_check)`).Scan(&complete); err != nil {
			return err
		}
		if complete {
			// Indexing retained events can exceed the startup deadline. Only fresh journals need the index.
			_, err := tx.ExecContext(ctx, `
-- NULL through_cursor means that the retained events have not yet been scanned.
ALTER TABLE checkpoint ADD COLUMN harness_failure_cursor INTEGER;
ALTER TABLE checkpoint ADD COLUMN harness_failure_through_cursor INTEGER;
CREATE TABLE harness_failure_backfill (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    through_cursor INTEGER NOT NULL,
    next_cursor INTEGER NOT NULL
);
-- A NULL kind identifies an entry written by the earlier Runtime. Keep payload
-- for old readers until the operator retires the journals containing old data.
ALTER TABLE event_entry ADD COLUMN kind INTEGER;
ALTER TABLE event_entry ADD COLUMN timestamp_seconds INTEGER;
ALTER TABLE event_entry ADD COLUMN timestamp_nanos INTEGER;
ALTER TABLE event_entry ADD COLUMN metadata BLOB;
ALTER TABLE event_entry ADD COLUMN details BLOB;
`)
			return err
		}
	}
	return fmt.Errorf("expected an empty journal or complete version 4, found version %d; check the previous Runtime image", version)
}
