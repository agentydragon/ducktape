package journal

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"

	"github.com/pressly/goose/v3"
	"go.uber.org/zap"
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
			goose.NewGoMigration(9, &goose.GoFunc{RunTx: dropHarnessFailureBackfill}, nil),
		),
		goose.WithLogger(gooseZapLogger{logger: zap.L().Sugar()}),
	)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

// applyJournalBaseline creates the schema in a new journal. A journal written
// before the baseline, or a file holding other tables, is left untouched.
func applyJournalBaseline(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, "SELECT max(version_id) FROM runner_goose_version").Scan(&version); err != nil {
		return err
	}
	var occupied bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master
		WHERE name NOT LIKE 'sqlite_%' AND name <> 'runner_goose_version')`).Scan(&occupied); err != nil {
		return err
	}
	if version != 0 || occupied {
		return fmt.Errorf("expected an empty journal: version=%d occupied=%t", version, occupied)
	}
	_, err := tx.ExecContext(ctx, journalSchema)
	return err
}

// Every append since the baseline keeps the harness failure checkpoint
// current, so nothing scans the journal for it.
func dropHarnessFailureBackfill(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `DROP INDEX event_entry_kind_cursor;
DROP TABLE harness_failure_backfill;
ALTER TABLE checkpoint DROP COLUMN harness_failure_through_cursor;`)
	return err
}
