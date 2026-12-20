package recordstore

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// Parents precede children. The Goose ledger belongs to the local migration
// history; it and its identity sequence must never be replicated.
var recordTables = []string{
	"environment_template", "environment_template_create_key", "sandbox_record",
	"runtime_assignment", "environment_volume", "environment_volume_kubernetes_claim",
}

// Refuse to move a subset of a newer or partially migrated store.
func inventory(ctx context.Context, tx *sql.Tx) error {
	var version int
	var relations string
	var triggers int
	err := tx.QueryRowContext(ctx, `SELECT
 (SELECT max(version_id) FROM environments_goose_version WHERE is_applied),
 (SELECT string_agg(relname, ',' ORDER BY relname COLLATE "C") FROM pg_class
 WHERE relnamespace=current_schema()::regnamespace AND relkind IN ('r','p','S','f','m')
 AND relname NOT IN ('environments_goose_version','environments_goose_version_id_seq')),
 (SELECT count(*) FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid
 WHERE c.relnamespace=current_schema()::regnamespace AND NOT t.tgisinternal)`).Scan(&version, &relations, &triggers)
	if err != nil {
		return err
	}
	expected := append([]string{"sandbox_record_version"}, recordTables...)
	slices.Sort(expected)
	if version != 17 || relations != strings.Join(expected, ",") || triggers != 0 {
		return fmt.Errorf("unexpected Environment inventory: migration %d, relations %q, user triggers %d", version, relations, triggers)
	}
	return nil
}
