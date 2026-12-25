package postgres

import (
	"context"
	"database/sql"
)

// EnsureElectricRole creates the cluster-wide role History's baseline migration grants, as the deployment's database
// does before any migrator runs.
func EnsureElectricRole(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'electric') THEN
			CREATE ROLE electric;
		END IF;
	END $$`)
	return err
}
