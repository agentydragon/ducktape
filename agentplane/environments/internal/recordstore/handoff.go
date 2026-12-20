package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Cutover drains every path through PostgreSQL, including old binaries and
// background writers. No source change is durable until the final comparison
// succeeds. Publication is a separate commit, strictly after source fencing.
func Cutover(ctx context.Context, source, target *sql.DB) error {
	dst, err := target.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer dst.Rollback()
	if err := lockImport(ctx, dst); err != nil {
		return err
	}
	src, err := source.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer src.Rollback()
	if err := lockSource(ctx, src); err != nil {
		return err
	}
	var frozen bool
	if err := src.QueryRowContext(ctx, "SELECT to_regnamespace('environment_frozen') IS NOT NULL").Scan(&frozen); err != nil {
		return err
	}
	id, err := destination(ctx, dst, "environment_import")
	if err != nil {
		return err
	}
	if frozen {
		if err := checkPair(ctx, src, id); err != nil {
			return err
		}
		if err := selectSchema(ctx, src, "environment_frozen"); err != nil {
			return err
		}
	} else {
		if err := freeze(ctx, src, id); err != nil {
			return err
		}
	}
	if err := copyRecords(ctx, src, dst); err != nil {
		return err
	}
	// Stage the publication before committing either transaction. A statement
	// failure here still reopens the source automatically.
	if _, err := dst.ExecContext(ctx, "ALTER SCHEMA environment_import RENAME TO environment_records"); err != nil {
		return err
	}
	if err := src.Commit(); err != nil {
		return fmt.Errorf("check source fence before retrying cutover: %w", err)
	}
	if err := dst.Commit(); err != nil {
		return fmt.Errorf("check publication before retrying cutover: %w", err)
	}
	return nil
}

func lockSource(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", schema.LockID); err != nil {
		return err
	}
	var dispatcher bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('public.runner_gateway_dispatcher_goose_version') IS NOT NULL`).Scan(&dispatcher); err != nil {
		return err
	}
	if dispatcher {
		return errors.New("refusing to fence Dispatcher")
	}
	return nil
}

// Keep the public Goose ledger in place. A restarting stale replica must
// never bootstrap empty replacement tables. Moving the relations invalidates
// cached plans, and even old pools can no longer resolve the public names.
func freeze(ctx context.Context, src *sql.Tx, id string) error {
	if err := selectSchema(ctx, src, "public"); err != nil {
		return err
	}
	if _, err := src.ExecContext(ctx, "LOCK TABLE "+strings.Join(recordTables, ",")+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
	if _, err := src.ExecContext(ctx, `CREATE SCHEMA environment_frozen;
 CREATE VIEW environment_frozen.environments_goose_version AS SELECT * FROM public.environments_goose_version`); err != nil {
		return err
	}
	if _, err := src.ExecContext(ctx, "CREATE VIEW environment_frozen.move_target AS SELECT '"+id+"'::uuid AS id"); err != nil {
		return err
	}
	if err := move(ctx, src, "environment_frozen"); err != nil {
		return err
	}
	return selectSchema(ctx, src, "environment_frozen")
}

func move(ctx context.Context, tx *sql.Tx, to string) error {
	for _, table := range recordTables {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" SET SCHEMA "+to); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "ALTER SEQUENCE sandbox_record_version SET SCHEMA "+to)
	return err
}

// Abort reopens a frozen source only in the gap between the two commits.
// The target decision is durable first. Never roll back a published target.
func Abort(ctx context.Context, source, target *sql.DB) error {
	dst, err := target.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer dst.Rollback()
	if _, err := dst.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", schema.LockID); err != nil {
		return err
	}
	var aborted, published bool
	if err := dst.QueryRowContext(ctx, `SELECT to_regnamespace('environment_aborted') IS NOT NULL,to_regnamespace('environment_records') IS NOT NULL`).Scan(&aborted, &published); err != nil {
		return err
	}
	if published {
		return errors.New("published target is authoritative")
	}
	src, err := source.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer src.Rollback()
	if err := lockSource(ctx, src); err != nil {
		return err
	}
	if err := selectSchema(ctx, src, "environment_frozen"); err != nil {
		return err
	}
	name := "environment_import"
	if aborted {
		name = "environment_aborted"
	}
	id, err := destination(ctx, dst, name)
	if err != nil {
		return err
	}
	if err := checkPair(ctx, src, id); err != nil {
		return err
	}
	if !aborted {
		if _, err := dst.ExecContext(ctx, "ALTER SCHEMA environment_import RENAME TO environment_aborted"); err != nil {
			return err
		}
	}
	if err := move(ctx, src, "public"); err != nil {
		return err
	}
	if _, err := src.ExecContext(ctx, "DROP VIEW environment_frozen.move_target,environment_frozen.environments_goose_version; DROP SCHEMA environment_frozen"); err != nil {
		return err
	}
	if err := dst.Commit(); err != nil {
		return err
	}
	return src.Commit()
}

func destination(ctx context.Context, tx *sql.Tx, name string) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, "SELECT obj_description($1::regnamespace,'pg_namespace')::uuid::text", name).Scan(&id)
	return id, err
}

func checkPair(ctx context.Context, src *sql.Tx, id string) error {
	var matches bool
	if err := src.QueryRowContext(ctx, "SELECT id=$1 FROM environment_frozen.move_target", id).Scan(&matches); err != nil {
		return err
	}
	if !matches {
		return errors.New("source fenced for a different target")
	}
	return nil
}
