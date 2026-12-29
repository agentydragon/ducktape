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

//go:embed schema.sql
var journalSchema string

func migrateJournalSchema(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(
		goose.DialectSQLite3, db, nil,
		goose.WithTableName(journalMigrationTableName),
		goose.WithDisableGlobalRegistry(true),
		goose.WithGoMigrations(
			goose.NewGoMigration(8, &goose.GoFunc{RunTx: applyJournalBaseline}, nil),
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
	case 7:
		return removeLegacyEventPayload(ctx, tx)
	case 4:
		// These journals lack the event index required for a safe payload removal.
		return errors.New("retire this legacy journal with the previous Runtime image")
	}
	return fmt.Errorf("expected an empty journal or version 7, found version %d; check the previous Runtime image", version)
}
