package journal

import (
	"database/sql"
	"path/filepath"
	"testing"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
)

func TestJournalBaselineCreatesFinalSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(t.Context(), path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	db := openJournalFile(t, path)
	var version int
	if err := db.QueryRowContext(t.Context(), "SELECT max(version_id) FROM "+journalMigrationTableName).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 9 {
		t.Fatalf("journal version = %d, want 9", version)
	}
	for _, table := range []string{"event_entry", "command", "native_request", "native_request_command", "checkpoint", "seal"} {
		var found int
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found != 1 {
			t.Fatalf("final table %s missing", table)
		}
	}
}

// A journal from a Runtime before the baseline is refused and left as it was.
func TestJournalBaselineRefusesPredecessor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(t.Context(), path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	command := &commandpb.Command{CommandId: "retained-command", Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "retained input"}}}
	if _, admitted, err := journal.Admit(t.Context(), command, ""); err != nil || !admitted {
		t.Fatalf("admit: %t, %v", admitted, err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	db := openJournalFile(t, path)
	if _, err := db.ExecContext(t.Context(), "UPDATE "+journalMigrationTableName+" SET version_id=8 WHERE version_id=9"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if reopened, err := Open(t.Context(), path, "test-source"); err == nil {
		reopened.Close()
		t.Fatal("predecessor journal was adopted")
	}
	db = openJournalFile(t, path)
	var version, count int
	if err := db.QueryRowContext(t.Context(), "SELECT max(version_id) FROM "+journalMigrationTableName).Scan(&version); err != nil || version != 8 {
		t.Fatalf("version after rejection = %d, %v", version, err)
	}
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM command WHERE command_id='retained-command'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("retained command: %d, %v", count, err)
	}
}

// Journals written before the squash carry an applied version 8 beside version 9.
func TestJournalBaselineKeepsMigratedJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	journal, err := Open(t.Context(), path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	db := openJournalFile(t, path)
	if _, err := db.ExecContext(t.Context(), "INSERT INTO "+journalMigrationTableName+" (version_id, is_applied) VALUES (8, 1)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = Open(t.Context(), path, "test-source")
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestJournalBaselineRejectsUnknownSchemaWithoutHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	db := openJournalFile(t, path)
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE mystery (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if journal, err := Open(t.Context(), path, "test-source"); err == nil {
		journal.Close()
		t.Fatal("unknown journal was adopted")
	}
}

func openJournalFile(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}
