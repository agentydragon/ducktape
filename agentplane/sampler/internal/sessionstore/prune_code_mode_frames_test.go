package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"google.golang.org/protobuf/proto"
)

// appendCodeModeFrameFixture journals two frames as standalone rows (the second large enough to
// be gzip-encoded), then a frame, a cell record and an emptied frame that later share a block.
func appendCodeModeFrameFixture(t *testing.T, store *Store, id string) []*eventlogpb.EventEntry {
	t.Helper()
	var result []*eventlogpb.EventEntry
	err := store.transaction(t.Context(), "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSessionHeader(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, boundary := range []*eventpb.BoundaryRecord{
			{Boundary: CodeModeFrameBoundary, Direction: "send", MediaType: "application/json", Payload: []byte(`{"method":"session/execute"}`)},
			{Boundary: CodeModeFrameBoundary, Direction: "receive", MediaType: "application/json", Payload: bytes.Repeat([]byte(`{"enabled_tools":[]}`), 600)},
			{Boundary: CodeModeFrameBoundary, Direction: "send", MediaType: "application/json", Payload: []byte(`{"method":"session/terminate"}`)},
			{Boundary: "cell", Direction: "dispatch", MediaType: "application/json", Payload: []byte(`{"kind":"cell"}`)},
			{Boundary: CodeModeFrameBoundary, Direction: "receive", MediaType: "application/json"},
		} {
			boundary.CorrelationId, boundary.ParentId, boundary.RecordId = "code-session:1", "cell-intent", "fixture"
			boundary.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
			entry, err := store.appendEvent(ctx, tx, session, &eventpb.Event{
				SourceSequences: []uint64{1},
				Observation:     &eventpb.Event_BoundaryRecord{BoundaryRecord: boundary},
			})
			if err != nil {
				return err
			}
			result = append(result, entry)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func assertCodeModeFramesPruned(t *testing.T, store *Store, id string, original []*eventlogpb.EventEntry) {
	t.Helper()
	got, err := store.Events(t.Context(), id, original[0].GetCursor()-1, 64)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(original) {
		t.Fatalf("read %d events, want %d", len(got), len(original))
	}
	for i, before := range original {
		expected := proto.CloneOf(before)
		if record := expected.GetEvent().GetBoundaryRecord(); record.GetBoundary() == CodeModeFrameBoundary {
			record.Payload = nil
		}
		if !proto.Equal(got[i], expected) {
			t.Errorf("event at cursor %d differs after pruning", expected.GetCursor())
		}
	}
}

func newCodeModeFramePruneStore(t *testing.T) *Store {
	t.Helper()
	store := newTestStore(t)
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: eventblock.MaxEntries, Level: 3}
	return store
}

func TestCodeModeFramePruningEmptiesOnlyFramePayloads(t *testing.T) {
	store := newCodeModeFramePruneStore(t)
	session := exportFixtureSession(t, store)
	entries := appendCodeModeFrameFixture(t, store, session.ID)
	first, opening := entries[0].GetCursor(), entries[len(entries)-1].GetCursor()
	gzipped, err := store.readJournalStorageAt(t.Context(), session.ID, entries[1].GetCursor(), opening)
	if err != nil || !eventcodec.IsGzip(gzipped.payload) {
		t.Fatalf("gzip fixture source: %v", err)
	}
	replaceRowsWithBlock(t, store, session.ID, entries[2].GetCursor(), opening)
	before := eventFrames(t, store, session.ID, first, opening)

	options := CodeModeFramePruneOptions{
		LockBudget:  DefaultJournalCompactionOptions().LockBudget,
		BeforeBatch: func(context.Context, int64) error { return nil },
	}
	preview, err := store.PruneCodeModeFrames(t.Context(), session.ID, options)
	if err != nil || preview.PrunedFrames != 3 || preview.ChangedOrdinaryRows != 2 || preview.ChangedBlocks != 1 ||
		preview.ScannedEvents != opening || preview.FrameBytes == 0 {
		t.Fatalf("dry run: %+v, %v", preview, err)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, first, opening), before)

	options.Apply = true
	applied, err := store.PruneCodeModeFrames(t.Context(), session.ID, options)
	if err != nil || applied != preview {
		t.Fatalf("apply: %+v, want the dry run's %+v, %v", applied, preview, err)
	}
	assertCodeModeFramesPruned(t, store, session.ID, entries)

	rerun, err := store.PruneCodeModeFrames(t.Context(), session.ID, options)
	if err != nil || rerun.PrunedFrames != 0 || rerun.ChangedBlocks != 0 || rerun.ChangedOrdinaryRows != 0 {
		t.Fatalf("idempotent rerun: %+v, %v", rerun, err)
	}
}

func TestCodeModeFramePruningRetriesAChangedLayout(t *testing.T) {
	store := newCodeModeFramePruneStore(t)
	session := exportFixtureSession(t, store)
	entries := appendCodeModeFrameFixture(t, store, session.ID)
	first, opening := entries[0].GetCursor(), entries[len(entries)-1].GetCursor()
	var guarded int
	var pacedBytes, retriedBytes, scannedBytes, savedBytes int64
	var scannedEvents uint64
	options := CodeModeFramePruneOptions{
		Apply:      true,
		LockBudget: DefaultJournalCompactionOptions().LockBudget,
		BeforeBatch: func(_ context.Context, sourceBytes int64) error {
			pacedBytes += sourceBytes
			// Opening the Session journaled cursors before first, one batch each.
			if guarded++; guarded == int(first) {
				// A concurrent repack replaces the frame row this batch read.
				retriedBytes = sourceBytes
				replaceRowsWithBlock(t, store, session.ID, first, opening)
			}
			return nil
		},
		OnProgress: func(events uint64, scanned, saved int64) {
			scannedEvents += events
			scannedBytes += scanned
			savedBytes += saved
		},
	}
	result, err := store.PruneCodeModeFrames(t.Context(), session.ID, options)
	if err != nil || result.PrunedFrames != 3 || result.ChangedBlocks != 1 || result.ChangedOrdinaryRows != 0 || guarded != int(first)+1 {
		t.Fatalf("apply after concurrent repack: %+v, guarded=%d, %v", result, guarded, err)
	}
	if scannedEvents != result.ScannedEvents || scannedBytes != pacedBytes-retriedBytes ||
		savedBytes != result.SourceBytes-result.ReplacementBytes {
		t.Fatalf("scan progress events=%d scanned=%d saved=%d; paced=%d retried=%d; result=%+v",
			scannedEvents, scannedBytes, savedBytes, pacedBytes, retriedBytes, result)
	}
	assertCodeModeFramesPruned(t, store, session.ID, entries)
}
