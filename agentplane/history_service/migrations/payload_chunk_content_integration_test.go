package migrations

import (
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var testBackgroundOptions = background.Options{LockTimeout: time.Second}

func TestHistoryUpgradeRequiresPayloadCopyBeforeDroppingLegacyColumn(t *testing.T) {
	db := baselineDB(t)
	schema, err := Schema(testBackgroundOptions).Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.UpTo(t.Context(), 59); err != nil {
		t.Fatal(err)
	}
	session := uuid.New()
	postgres.Exec(t, db, `ALTER TABLE session_view_payload_chunk DISABLE TRIGGER session_view_payload_chunk_content`)
	postgres.Exec(t, db, `INSERT INTO session_view_payload_chunk
		(session_id, projection_epoch, owner_cursor, owner_id, field, generation, chunk_index, text)
		VALUES ($1, 'fixture-epoch', 1, 'fixture-item', 'output', 1, 0, '"retained"')`, session)
	postgres.Exec(t, db, `INSERT INTO history_service_background_migration(name) VALUES ('payload_chunk_content')`)
	if _, err := schema.Up(t.Context()); err == nil || !strings.Contains(err.Error(), "payload_chunk_content is not finished") {
		t.Fatalf("upgrade error = %v, want the backfill gate", err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM session_view_payload_chunk WHERE session_id=$1 AND text::text='"retained"' AND content IS NULL`, session); n != 1 {
		t.Fatal("refused upgrade changed the old payload")
	}

	// Model the completion and the Goose ledger of the previously deployed release.
	postgres.Exec(t, db, `UPDATE session_view_payload_chunk SET content=$1 WHERE session_id=$2`, []byte("retained"), session)
	postgres.Exec(t, db, `UPDATE history_service_background_migration SET finished_at=now() WHERE name='payload_chunk_content'`)
	postgres.Exec(t, db, `INSERT INTO history_service_goose_version(version_id, is_applied) VALUES (60, true)`)
	if _, err := schema.UpTo(t.Context(), 64); err != nil {
		t.Fatal(err)
	}
	if _, err := schema.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM session_view_payload_chunk WHERE session_id=$1 AND content=$2`, session, []byte("retained")); n != 1 {
		t.Fatal("upgrade changed the payload bytes")
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM history_service_background_migration WHERE name='payload_chunk_content'`); n != 0 {
		t.Fatal("retirement kept the completed job row")
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM history_service_goose_version WHERE version_id IN (60,62,64,65) AND is_applied`); n != 4 {
		t.Fatal("retirement did not preserve the applied Goose history")
	}
}
