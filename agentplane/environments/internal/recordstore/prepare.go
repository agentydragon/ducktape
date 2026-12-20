package recordstore

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
)

// Set the search path on every connection, including Goose and LISTEN.
// Never fall back to the Dispatcher's public tables.
func scopedURL(raw, name string) (string, error) {
	u, err := url.Parse(postgres.DriverURL(raw))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return "", fmt.Errorf("expected PostgreSQL URL")
	}
	q := u.Query()
	q.Set("search_path", name)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// Prepare creates an unpublished import in an existing Dispatcher database.
// Re-running after an interrupted migration resumes the same Goose history.
func Prepare(ctx context.Context, sessions string) error {
	db, err := postgres.Open(ctx, sessions, 1, 0)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", schema.LockID); err != nil {
		return err
	}
	var ok bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM public.runner_gateway_dispatcher_goose_version WHERE version_id>=42 AND is_applied)
 AND to_regnamespace('environment_aborted') IS NULL AND to_regnamespace('environment_records') IS NULL`).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("expected an initialized Dispatcher without a published Environment store")
	}
	if _, err := tx.ExecContext(ctx, `DO $$ BEGIN
 IF to_regnamespace('environment_import') IS NULL THEN
 CREATE SCHEMA environment_import;
 EXECUTE format('COMMENT ON SCHEMA environment_import IS %L', gen_random_uuid()::text);
 END IF;
 END $$`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	raw, err := scopedURL(sessions, "environment_import")
	if err != nil {
		return err
	}
	return migrate.Run(ctx, raw, Up)
}

func selectSchema(ctx context.Context, tx *sql.Tx, name string) error {
	var actual string
	if _, err := tx.ExecContext(ctx, "SELECT set_config('search_path',$1,true)", name); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT current_schema()").Scan(&actual); err != nil {
		return err
	}
	if actual != name {
		return fmt.Errorf("unexpected schema %q", actual)
	}
	return inventory(ctx, tx)
}

// PublishedURL resolves only a committed publication. Imports are never served.
func PublishedURL(ctx context.Context, db *sql.DB, raw string) (string, error) {
	var published bool
	if err := db.QueryRowContext(ctx, "SELECT to_regnamespace('environment_records') IS NOT NULL").Scan(&published); err != nil || !published {
		return "", err
	}
	return scopedURL(raw, "environment_records")
}
