package journal

import (
	"context"
	"database/sql"
	"embed"
	"io/fs"

	"github.com/pressly/goose/v3"
	"go.uber.org/zap"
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
		goose.WithGoMigrations(goose.NewGoMigration(7, &goose.GoFunc{RunTx: createEventKindIndexForNewJournal}, nil)),
		goose.WithLogger(gooseZapLogger{logger: zap.L().Sugar()}),
	)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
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
