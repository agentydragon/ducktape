package journal

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/pressly/goose/v3"
	"go.uber.org/zap"
	"google.golang.org/protobuf/proto"
)

const journalMigrationTableName = "runner_goose_version"

type gooseZapLogger struct{ logger *zap.SugaredLogger }

func (l gooseZapLogger) Printf(format string, args ...any) { l.logger.Infof(format, args...) }
func (l gooseZapLogger) Fatalf(format string, args ...any) { l.logger.Fatalf(format, args...) }

//go:embed migrations/*.sql
var journalMigrationFiles embed.FS

func migrateJournalSchema(ctx context.Context, db *sql.DB) error {
	files, err := fs.Sub(journalMigrationFiles, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(
		goose.DialectSQLite3, db, files,
		goose.WithTableName(journalMigrationTableName),
		goose.WithDisableGlobalRegistry(true),
		goose.WithGoMigrations(
			goose.NewGoMigration(7, &goose.GoFunc{RunTx: createEventKindIndexForNewJournal}, nil),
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

// Legacy journals are deliberately not reindexed: SQLite's CREATE INDEX scans
// the whole table and can outlast the Runtime startup deadline. The operator
// will retire these journals before the legacy representation is removed.
func createEventKindIndexForNewJournal(ctx context.Context, tx *sql.Tx) error {
	var hasEvents bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM event_entry LIMIT 1)").Scan(&hasEvents); err != nil {
		return err
	}
	if hasEvents {
		return nil
	}
	_, err := tx.ExecContext(ctx, "CREATE INDEX event_entry_kind_cursor ON event_entry(kind, cursor)")
	return err
}
