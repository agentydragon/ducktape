package migrations

import (
	"bytes"
	"database/sql"
	"testing"
)

type storedBlocker struct {
	kind    sql.NullInt32
	encoded []byte
}

func readBlocker(t *testing.T, db *sql.DB, query, key string) storedBlocker {
	t.Helper()
	var blocker storedBlocker
	if err := db.QueryRowContext(t.Context(), query, key).Scan(&blocker.kind, &blocker.encoded); err != nil {
		t.Fatal(err)
	}
	return blocker
}

func sessionBlocker(t *testing.T, db *sql.DB, sessionID string) storedBlocker {
	t.Helper()
	return readBlocker(t, db, `SELECT delivery_blocker_kind, delivery_blocker FROM session_record WHERE session_id = $1`, sessionID)
}

func dispatchBlocker(t *testing.T, db *sql.DB, commandID string) storedBlocker {
	t.Helper()
	return readBlocker(t, db, `SELECT delivery_blocker_kind, delivery_blocker FROM dispatch_record WHERE command_id = $1`, commandID)
}

func wantBlocker(t *testing.T, name string, got storedBlocker, kind int32, encoded []byte) {
	t.Helper()
	want := storedBlocker{kind: sql.NullInt32{Int32: kind, Valid: kind != 0}, encoded: encoded}
	if got.kind != want.kind || !bytes.Equal(got.encoded, want.encoded) || (got.encoded == nil) != (want.encoded == nil) {
		t.Errorf("%s: kind %v, bytes %x (nil %t); want kind %v, bytes %x (nil %t)",
			name, got.kind, got.encoded, got.encoded == nil, want.kind, want.encoded, want.encoded == nil)
	}
}

func exec(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

// The previous image reads and writes only the encoded blocker and this one only the kind, so both
// must see each other's writes while their replicas overlap.
func TestDeliveryBlockerKindFollowsBothImages(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 90); err != nil {
		t.Fatal(err)
	}
	exec(t, db, `INSERT INTO session_record (session_id, environment_uid, spec, created_at, updated_at, state_value, delivery_blocker)
		VALUES ('suspended-session', gen_random_uuid(), '', now(), now(), 1, '\x0801'),
			('unblocked-session', gen_random_uuid(), '', now(), now(), 1, NULL),
			('empty-blocker-session', gen_random_uuid(), '', now(), now(), 1, '')`)
	exec(t, db, `INSERT INTO dispatch_record (command_id, session_id, environment_uid, command, created_at, updated_at,
			operation_value, state_value, delivery_blocker)
		VALUES ('closed-command', 'suspended-session', gen_random_uuid(), '', now(), now(), 1, 1, '\x0803'),
			('unblocked-command', 'suspended-session', gen_random_uuid(), '', now(), now(), 1, 1, NULL)`)
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantBlocker(t, "backfilled suspended Session", sessionBlocker(t, db, "suspended-session"), 1, []byte{8, 1})
	wantBlocker(t, "backfilled unblocked Session", sessionBlocker(t, db, "unblocked-session"), 0, nil)
	wantBlocker(t, "backfilled empty blocker", sessionBlocker(t, db, "empty-blocker-session"), 0, []byte{})
	wantBlocker(t, "backfilled closed command", dispatchBlocker(t, db, "closed-command"), 3, []byte{8, 3})
	wantBlocker(t, "backfilled unblocked command", dispatchBlocker(t, db, "unblocked-command"), 0, nil)

	exec(t, db, `UPDATE dispatch_record SET delivery_blocker = '\x0802' WHERE command_id = 'unblocked-command'`)
	exec(t, db, `UPDATE dispatch_record SET delivery_blocker = NULL WHERE command_id = 'closed-command'`)
	exec(t, db, `UPDATE session_record SET delivery_blocker = '' WHERE session_id = 'suspended-session'`)
	wantBlocker(t, "previous image blocks a command", dispatchBlocker(t, db, "unblocked-command"), 2, []byte{8, 2})
	wantBlocker(t, "previous image releases a command", dispatchBlocker(t, db, "closed-command"), 0, nil)
	wantBlocker(t, "previous image writes an empty blocker", sessionBlocker(t, db, "suspended-session"), 0, []byte{})

	exec(t, db, `UPDATE session_record SET delivery_blocker_kind = 3 WHERE session_id = 'unblocked-session'`)
	exec(t, db, `UPDATE dispatch_record SET delivery_blocker_kind = NULL WHERE command_id = 'unblocked-command'`)
	exec(t, db, `INSERT INTO dispatch_record (command_id, session_id, environment_uid, command, created_at, updated_at,
			operation_value, state_value, delivery_blocker_kind)
		VALUES ('inserted-closed-command', 'unblocked-session', gen_random_uuid(), '', now(), now(), 1, 1, 3)`)
	wantBlocker(t, "this image blocks a Session", sessionBlocker(t, db, "unblocked-session"), 3, []byte{8, 3})
	wantBlocker(t, "this image releases a command", dispatchBlocker(t, db, "unblocked-command"), 0, nil)
	wantBlocker(t, "this image inserts a held command", dispatchBlocker(t, db, "inserted-closed-command"), 3, []byte{8, 3})

	for _, query := range []string{
		`UPDATE dispatch_record SET delivery_blocker = '\x0880' WHERE command_id = 'closed-command'`,
		`UPDATE dispatch_record SET delivery_blocker = '\x1001' WHERE command_id = 'closed-command'`,
		`UPDATE dispatch_record SET delivery_blocker_kind = 128 WHERE command_id = 'closed-command'`,
		`UPDATE dispatch_record SET delivery_blocker_kind = 0 WHERE command_id = 'closed-command'`,
	} {
		if _, err := db.ExecContext(t.Context(), query); err == nil {
			t.Errorf("%s: accepted", query)
		}
	}
}
