package migrations

import (
	"database/sql"
	"strings"
	"testing"
)

func hasColumn(t *testing.T, db *sql.DB, table, column string) bool {
	t.Helper()
	var exists bool
	if err := db.QueryRowContext(t.Context(), `SELECT EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2
	)`, table, column).Scan(&exists); err != nil {
		t.Fatal("inspect column:", err)
	}
	return exists
}

func TestRetiredNotificationColumnsAreDropped(t *testing.T) {
	db := cloneDatabase(t)
	resetSchema(t, db)
	applyUpTo(t.Context(), t, db, "00025_")

	if !hasColumn(t, db, "message", "sender_uid") || !hasColumn(t, db, "inbox", "stale_check_at") {
		t.Fatal("precondition columns are missing before the retirement migration")
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE message SET sender_uid = 'retired-sender-uid';
		UPDATE inbox SET stale_check_at = now();`); err != nil {
		t.Fatal("seed retired values:", err)
	}

	if err := Up(t.Context(), db); err != nil {
		t.Fatal("apply retired-column migration:", err)
	}
	assertApplied(t, db, 25)
	if hasColumn(t, db, "message", "sender_uid") || hasColumn(t, db, "inbox", "stale_check_at") {
		t.Fatal("retired notification columns remain")
	}

	var constraint string
	if err := db.QueryRowContext(t.Context(), `SELECT pg_get_constraintdef(oid)
		FROM pg_constraint
		WHERE conrelid = 'message'::regclass AND conname = 'message_sender_identity_complete'`).Scan(&constraint); err != nil {
		t.Fatal("read sender identity constraint:", err)
	}
	if strings.Contains(constraint, "sender_uid") {
		t.Fatalf("sender identity constraint still refers to sender_uid: %s", constraint)
	}

	if err := Up(t.Context(), db); err != nil {
		t.Fatal("repeat retired-column migration:", err)
	}
}
