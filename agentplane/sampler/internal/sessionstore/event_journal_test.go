package sessionstore

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

func TestJournalBlockKeepsFragmentedEvidenceWithinDecodedLimit(t *testing.T) {
	store, session, owner := claimedSession(t)
	large := strings.Repeat("a", 2*BoundaryBytes+40)
	operation := "fragmented-evidence"
	if err := store.ProtocolEvent(t.Context(), owner, operation, eventpb.ExecutionProgress_KIND_EXECUTOR,
		eventpb.ExecutionProgress_PHASE_RECEIVED, map[string]any{"payload": large}); err != nil {
		t.Fatal(err)
	}
	for range 16 {
		if err := store.ProtocolEvent(t.Context(), owner, "other-evidence", eventpb.ExecutionProgress_KIND_EXECUTOR,
			eventpb.ExecutionProgress_PHASE_RECEIVED, map[string]any{"payload": "small evidence"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CompactJournal(t.Context(), session.ID, true); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), session.ID, session.Cursor, 32)
	if err != nil {
		t.Fatal(err)
	}
	var data []byte
	var sequences []uint64
	foundProgress := false
	for _, entry := range entries {
		event := entry.GetEvent()
		if boundary := event.GetBoundaryRecord(); boundary != nil && boundary.GetCorrelationId() == operation {
			if boundary.GetFragmentCount() != 3 || boundary.GetFragmentIndex() != uint32(len(sequences)) {
				t.Fatalf("unexpected fragment %d of %d", boundary.GetFragmentIndex(), boundary.GetFragmentCount())
			}
			data = append(data, boundary.GetPayload()...)
			sequences = append(sequences, entry.GetOrigin().GetSequence())
		}
		if event.GetExecutionProgress().GetOperationId() == operation {
			foundProgress = true
			if !slices.Equal(sequences, event.GetSourceSequences()) {
				t.Fatalf("fragment sources=%v want=%v", event.GetSourceSequences(), sequences)
			}
		}
	}
	if !foundProgress {
		t.Fatal("missing progress for fragmented evidence")
	}
	var want map[string]string
	if err := json.Unmarshal(data, &want); err != nil || want["payload"] != large {
		t.Fatalf("fragment reconstruction failed (payload bytes=%d): %v", len(want["payload"]), err)
	}
}
