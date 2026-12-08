package journal

import (
	"path/filepath"
	"testing"
	"testing/fstest"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/pressly/goose/v3"
	"google.golang.org/protobuf/proto"
)

func TestEventRepresentationRoundTrip(t *testing.T) {
	j := openTestJournal(t)
	event := &eventpb.Event{SourceSequences: []uint64{1, 1<<63 + 42}, Observation: &eventpb.Event_HarnessExited{HarnessExited: &eventpb.HarnessExited{ExitCode: 7, StoppedByRunner: true}}}
	// Unknown fields on the Event and the selected observation remain in the protobuf pieces.
	unknown := []byte{0xa0, 0x06, 0x01}
	event.ProtoReflect().SetUnknown(unknown)
	event.GetHarnessExited().ProtoReflect().SetUnknown(unknown)
	entry, err := j.Append(t.Context(), event, AppendOptions{Sources: event.SourceSequences})
	if err != nil {
		t.Fatal(err)
	}
	got, err := j.Since(t.Context(), 0, 10)
	if err != nil || len(got) != 1 || !proto.Equal(entry, got[0]) {
		t.Fatalf("round trip = %v, %v", got, err)
	}
	var kind int64
	if err := j.conn.QueryRowContext(t.Context(), "SELECT kind FROM event_entry WHERE cursor=1").Scan(&kind); err != nil || kind != 5 {
		t.Fatalf("kind = %d, %v", kind, err)
	}
	var payload []byte
	if err := j.conn.QueryRowContext(t.Context(), "SELECT payload FROM event_entry WHERE cursor=1").Scan(&payload); err != nil {
		t.Fatal(err)
	}
	legacy := &eventlogpb.EventEntry{}
	if err := proto.Unmarshal(payload, legacy); err != nil || !proto.Equal(entry, legacy) {
		t.Fatalf("legacy payload = %v, %v", legacy, err)
	}
	var indexed int
	if err := j.conn.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type='index' AND name='event_entry_kind_cursor'").Scan(&indexed); err != nil || indexed != 1 {
		t.Fatalf("new journal index = %d, %v", indexed, err)
	}
}

// A runtime containing only migrations 4 and 5 must still open the database
// after an upgrade, so the dual-written payload really permits rollback.
func TestLegacyMigrationProviderCanOpenUpgradedJournal(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	j, err := Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, name := range []string{"00004_baseline.sql", "00005_harness_failure_checkpoint.sql"} {
		data, err := journalMigrationFiles.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	db := openJournalFile(t, path)
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files, goose.WithTableName(journalMigrationTableName), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("old migration provider cannot open upgraded journal: %v", err)
	}
}

func TestLegacyRowsStayReadableWithoutBuildingIndex(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "journal.sqlite")
	j, err := Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	old, err := j.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}, AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	db := openJournalFile(t, path)
	for _, q := range []string{
		"DROP INDEX event_entry_kind_cursor",
		"ALTER TABLE event_entry DROP COLUMN kind",
		"ALTER TABLE event_entry DROP COLUMN timestamp_seconds",
		"ALTER TABLE event_entry DROP COLUMN timestamp_nanos",
		"ALTER TABLE event_entry DROP COLUMN metadata",
		"ALTER TABLE event_entry DROP COLUMN details",
		"DELETE FROM runner_goose_version WHERE version_id IN (6,7)",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = Open(ctx, path, "source")
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	var indexed int
	if err := j.conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='index' AND name='event_entry_kind_cursor'").Scan(&indexed); err != nil || indexed != 0 {
		t.Fatalf("legacy journal index = %d, %v", indexed, err)
	}
	next, err := j.Append(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessLost{HarnessLost: &eventpb.HarnessLost{}}}, AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := j.Since(ctx, 0, 10)
	if err != nil || len(got) != 2 || !proto.Equal(old, got[0]) || !proto.Equal(next, got[1]) {
		t.Fatalf("mixed rows = %v, %v", got, err)
	}
}
