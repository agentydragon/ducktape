package journal

import (
	"path/filepath"
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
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
	setVersionFourSchema(t, db)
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
