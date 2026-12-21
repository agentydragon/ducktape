// Package admission guards control-plane writes against concurrent Environment teardown.
package admission

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// LockLive returns true only while the exact Sandbox can accept work.
// The caller commits or aborts the admission decision in the same transaction.
func LockLive(ctx context.Context, tx *sql.Tx, sandboxUID string) (bool, error) {
	// FOR SHARE also conflicts with non-key updates to the deletion timestamp.

	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT object FROM environment_records.sandbox_record WHERE uid=$1 FOR SHARE`, sandboxUID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// PostgreSQL JSON extraction can reject escapes in unrelated fields.
	var target struct {
		Metadata struct {
			DeletionTimestamp *string `json:"deletionTimestamp"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &target); err != nil {
		return false, err
	}
	if target.Metadata.DeletionTimestamp != nil {
		return false, nil
	}
	return true, nil
}
