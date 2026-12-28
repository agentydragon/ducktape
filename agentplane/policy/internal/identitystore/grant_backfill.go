package identitystore

import (
	"context"
	"database/sql"
	"errors"

	"github.com/pressly/goose/v3"
)

// Preserve the Goose versions for fresh installs and already-migrated stores.
// An older populated store still needs both conversions before this binary can read it.
var (
	grantBackfill     = goose.NewGoMigration(42, &goose.GoFunc{RunTx: requireEmptyPolicySets}, nil)
	evaluatorBackfill = goose.NewGoMigration(43, &goose.GoFunc{RunTx: requireEmptyPolicySets}, nil)
	errUnmigratedSets = errors.New("migrate existing PolicySets through migration 43 with the previous release first")
)

func requireEmptyPolicySets(ctx context.Context, tx *sql.Tx) error {
	var populated bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM policy_object WHERE kind = 'PolicySet')").Scan(&populated); err != nil {
		return err
	}
	if populated {
		return errUnmigratedSets
	}
	return nil
}
