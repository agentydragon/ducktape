package recordstore

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/lib/pq"
)

// Copy takes one coherent snapshot. Each pass replaces only changed rows,
// including deletes. Serialize destination writers before taking the source
// snapshot so an older pass cannot overwrite a newer one.
func Copy(ctx context.Context, source, target *sql.DB) error {
	dst, err := target.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer dst.Rollback()
	if err := lockImport(ctx, dst); err != nil {
		return err
	}
	src, err := source.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer src.Rollback()
	if err := selectSchema(ctx, src, "public"); err != nil {
		return err
	}
	if err := copyRecords(ctx, src, dst); err != nil {
		return err
	}
	return dst.Commit()
}

func lockImport(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", schema.LockID); err != nil {
		return err
	}
	return selectSchema(ctx, tx, "environment_import")
}

func copyRecords(ctx context.Context, src, dst *sql.Tx) error {
	for _, tx := range []*sql.Tx{src, dst} {
		if _, err := tx.ExecContext(ctx, `SET LOCAL TIME ZONE 'UTC'; SET LOCAL DateStyle='ISO,YMD'; SET LOCAL bytea_output='hex'`); err != nil {
			return err
		}
	}
	if _, err := dst.ExecContext(ctx, "CREATE TEMP TABLE incoming (body text COLLATE \"C\") ON COMMIT DROP"); err != nil {
		return err
	}
	for _, table := range recordTables {
		if err := syncTable(ctx, src, dst, table); err != nil {
			return fmt.Errorf("copy %s: %w", table, err)
		}
	}
	var last int64
	var called bool
	if err := src.QueryRowContext(ctx, "SELECT last_value,is_called FROM sandbox_record_version").Scan(&last, &called); err != nil {
		return err
	}
	// RESTART is transactional, unlike setval. Preserve the next value even when
	// a previous allocation rolled back or the table is now empty.
	if called {
		last++
	}
	if _, err := dst.ExecContext(ctx, fmt.Sprintf("ALTER SEQUENCE sandbox_record_version RESTART WITH %d", last)); err != nil {
		return err
	}
	return nil
}

// PostgreSQL composite I/O preserves json (including escaped NUL), bytea,
// SQL NULL, numeric revisions and timestamps. Stream to a temporary table:
// never infer a deletion until the source cursor and COPY both finish.
func syncTable(ctx context.Context, src, dst *sql.Tx, table string) error {
	if _, err := dst.ExecContext(ctx, "TRUNCATE pg_temp.incoming"); err != nil {
		return err
	}
	rows, err := src.QueryContext(ctx, "SELECT t::text FROM "+table+" AS t")
	if err != nil {
		return err
	}
	defer rows.Close()
	stmt, err := dst.PrepareContext(ctx, pq.CopyIn("incoming", "body"))
	if err != nil {
		return err
	}
	defer stmt.Close()
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return err
		}
		if _, err := stmt.ExecContext(ctx, text); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := stmt.ExecContext(ctx); err != nil {
		return err
	}
	if err := stmt.Close(); err != nil {
		return err
	}
	// Process parents first: all effects of cascades and SET NULL are reconciled
	// by the subsequent child passes. All identifiers are from recordTables.
	current := "SELECT t::text COLLATE \"C\" FROM " + table + " AS t"
	incoming := "SELECT body FROM pg_temp.incoming"
	missing := incoming + " EXCEPT ALL " + current
	extra := current + " EXCEPT ALL " + incoming
	if table == "environment_volume" {
		// Unlike assignments, pins deliberately restrict parent deletion.
		// Restore affected pins from the same snapshot in the next pass.
		if _, err := dst.ExecContext(ctx, `DELETE FROM environment_volume_kubernetes_claim
			WHERE volume_uid IN (SELECT uid FROM environment_volume t WHERE t::text COLLATE "C" IN (`+extra+"))"); err != nil {
			return err
		}
	}
	if _, err := dst.ExecContext(ctx, "DELETE FROM "+table+" t WHERE t::text COLLATE \"C\" IN ("+extra+")"); err != nil {
		return err
	}
	if _, err := dst.ExecContext(ctx, "INSERT INTO "+table+" SELECT (body::"+table+").* FROM ("+missing+") AS delta"); err != nil {
		return err
	}
	var differs bool
	if err := dst.QueryRowContext(ctx, "SELECT EXISTS(("+missing+") UNION ALL ("+extra+"))").Scan(&differs); err != nil {
		return err
	}
	if differs {
		return fmt.Errorf("round-trip mismatch")
	}
	return nil
}
