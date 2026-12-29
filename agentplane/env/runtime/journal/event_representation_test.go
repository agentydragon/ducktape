package journal

import (
	"path/filepath"
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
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
	var indexed int
	if err := j.conn.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master WHERE type='index' AND name='event_entry_kind_cursor'").Scan(&indexed); err != nil || indexed != 1 {
		t.Fatalf("new journal index = %d, %v", indexed, err)
	}
}

// Reconstruct a v7 journal so the contraction is tested with actual data.
func TestContractionMigration(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		legacy, noIndex, mismatch bool
	}{
		{name: "structured"}, {name: "legacy_row", legacy: true}, {name: "missing_index", noIndex: true}, {name: "mismatched_payload", mismatch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			payload, err := proto.Marshal(old)
			if err != nil {
				t.Fatal(err)
			}
			if tc.mismatch {
				payload = []byte{0x08, 0x2a}
			}
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
			db := openJournalFile(t, path)
			for _, q := range []string{
				"ALTER TABLE event_entry ADD COLUMN payload BLOB NOT NULL DEFAULT X''",
				"UPDATE runner_goose_version SET version_id=7 WHERE version_id=8",
			} {
				if _, err := db.ExecContext(ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.ExecContext(ctx, "UPDATE event_entry SET payload=?", payload); err != nil {
				t.Fatal(err)
			}
			if tc.legacy {
				if _, err := db.ExecContext(ctx, "UPDATE event_entry SET kind=NULL"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.noIndex {
				if _, err := db.ExecContext(ctx, "DROP INDEX event_entry_kind_cursor"); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			j, err = Open(ctx, path, "source")
			if tc.legacy || tc.noIndex || tc.mismatch {
				if err == nil {
					j.Close()
					t.Fatal("unsafe journal accepted")
				}
				db = openJournalFile(t, path)
				var retained []byte
				if err := db.QueryRowContext(ctx, "SELECT payload FROM event_entry WHERE cursor=1").Scan(&retained); err != nil {
					t.Fatal(err)
				}
				if string(retained) != string(payload) {
					t.Fatal("failed migration changed payload")
				}
				var version int
				if err := db.QueryRowContext(ctx, "SELECT max(version_id) FROM runner_goose_version").Scan(&version); err != nil || version != 7 {
					t.Fatalf("version = %d, %v", version, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer j.Close()
			got, err := j.Since(ctx, 0, 10)
			if err != nil || len(got) != 1 || !proto.Equal(old, got[0]) {
				t.Fatalf("retained event = %v, %v", got, err)
			}
			var count int
			if err := j.conn.QueryRowContext(ctx, "SELECT count(*) FROM pragma_table_info('event_entry') WHERE name='payload'").Scan(&count); err != nil || count != 0 {
				t.Fatalf("payload column = %d, %v", count, err)
			}
		})
	}
}
