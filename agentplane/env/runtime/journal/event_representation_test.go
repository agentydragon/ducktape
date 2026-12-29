package journal

import (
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
}
