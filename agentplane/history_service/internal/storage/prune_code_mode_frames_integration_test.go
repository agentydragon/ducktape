package storage

import (
	"bytes"
	"context"
	"slices"
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func allowCodeModeFrameBatch(context.Context, int64) error { return nil }

func codeModeFrameEntry(cursor uint64, boundary string, payload []byte) *eventlogpb.EventEntry {
	entry := entry(cursor)
	record := &eventpb.BoundaryRecord{
		Boundary: boundary, Direction: "send", MediaType: "application/json", Payload: payload,
		RecordId: "test-record", CorrelationId: "test-code-session:1", ParentId: "test-cell-intent",
	}
	record.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
	entry.Event.Observation = &eventpb.Event_BoundaryRecord{BoundaryRecord: record}
	entry.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
	return entry
}

// seedCodeModeFrames appends frames at cursors 1, 2 and 6, a cell record at 3, an emptied frame
// at 4 and a native line at 5, then packs cursors 2-4 into a block.
func seedCodeModeFrames(t *testing.T) (*Store, uuid.UUID, []*eventlogpb.EventEntry) {
	t.Helper()
	writer := testStore(t)
	sessionID := opened(t, writer)
	frame := bytes.Repeat([]byte(`{"enabled_tools":[]}`), 200)
	entries := []*eventlogpb.EventEntry{
		codeModeFrameEntry(1, codeModeFrameBoundary, frame),
		codeModeFrameEntry(2, codeModeFrameBoundary, frame),
		codeModeFrameEntry(3, "cell", []byte(`{"kind":"cell"}`)),
		codeModeFrameEntry(4, codeModeFrameBoundary, nil),
		nativeEntry(5, "native line"),
		codeModeFrameEntry(6, codeModeFrameBoundary, []byte(`{"method":"session/terminate"}`)),
	}
	appendEntries(t, writer, sessionID, entries...)
	seedBlockFromRows(t, writer.db, sessionID, []int64{2, 3, 4}, false)
	return NewStore(writer.db, Options{EventPackers: repackTestPackers(t)}), sessionID, entries
}

func prunedCodeModeFrames(entries []*eventlogpb.EventEntry) []*eventlogpb.EventEntry {
	want := make([]*eventlogpb.EventEntry, len(entries))
	for i, entry := range entries {
		want[i] = proto.CloneOf(entry)
		if record := want[i].GetEvent().GetBoundaryRecord(); record.GetBoundary() == codeModeFrameBoundary {
			record.Payload = nil
		}
	}
	return want
}

func TestPruneCodeModeFramesEmptiesOnlyFramePayloads(t *testing.T) {
	store, sessionID, entries := seedCodeModeFrames(t)
	before := logicalFrames(t, store.db, sessionID)
	if _, err := store.PruneCodeModeFrames(t.Context(), sessionID, true, nil); err == nil {
		t.Fatal("apply accepted a missing guard")
	}
	frameBytes := int64(2*len(entries[0].GetEvent().GetBoundaryRecord().GetPayload()) + len(entries[5].GetEvent().GetBoundaryRecord().GetPayload()))
	preview, err := store.PruneCodeModeFrames(t.Context(), sessionID, false, allowCodeModeFrameBatch)
	if err != nil || preview.Frames != 3 || preview.OrdinaryRows != 2 || preview.Blocks != 1 || preview.FrameBytes != frameBytes ||
		preview.BeforeStoredBytes <= 0 || preview.AfterStoredBytes <= 0 {
		t.Fatalf("preview = %+v, err = %v", preview, err)
	}
	assertLogicalFrames(t, logicalFrames(t, store.db, sessionID), before)

	applied, err := store.PruneCodeModeFrames(t.Context(), sessionID, true, allowCodeModeFrameBatch)
	if err != nil || applied.Frames != preview.Frames || applied.OrdinaryRows != preview.OrdinaryRows || applied.Blocks != preview.Blocks ||
		applied.BeforeStoredBytes != preview.BeforeStoredBytes || applied.FrameBytes != frameBytes {
		t.Fatalf("apply = %+v, err = %v", applied, err)
	}
	if ordinary, blocks := packedRows(t, store, sessionID); ordinary != 3 || blocks != 1 {
		t.Fatalf("storage layout changed to %d ordinary rows and %d blocks", ordinary, blocks)
	}
	for cursor, wire := range logicalFrames(t, store.db, sessionID) {
		if !slices.Contains([]uint64{1, 2, 6}, cursor) && !bytes.Equal(wire, before[cursor]) {
			t.Fatalf("untouched frame %d changed wire bytes", cursor)
		}
	}
	want := prunedCodeModeFrames(entries)
	assertEntries(t, readPage(t, store, sessionID, 0, 20).GetEntries(), want...)
	// An exporter replaying an entry it read after the Sampler's own pass matches.
	if cursor, err := store.Append(t.Context(), sessionID, want); err != nil || cursor != 6 {
		t.Fatalf("replay of pruned entries: cursor=%d, err=%v", cursor, err)
	}
	rerun, err := store.PruneCodeModeFrames(t.Context(), sessionID, true, allowCodeModeFrameBatch)
	if err != nil || rerun.Frames != 0 || rerun.OrdinaryRows != 0 || rerun.Blocks != 0 {
		t.Fatalf("idempotent rerun = %+v, err = %v", rerun, err)
	}
}

func TestPruneCodeModeFramesSkipsARowRepackedDuringItsBatch(t *testing.T) {
	store, sessionID, entries := seedCodeModeFrames(t)
	var batches int
	result, err := store.PruneCodeModeFrames(t.Context(), sessionID, true, func(context.Context, int64) error {
		if batches++; batches == 1 {
			// A concurrent repack moves one of the rows this batch read into a block.
			seedBlockFromRows(t, store.db, sessionID, []int64{6}, false)
		}
		return nil
	})
	if err != nil || result.Frames != 2 || result.SkippedChangedFrames != 2 || result.Blocks != 2 {
		t.Fatalf("apply after concurrent repack = %+v, err = %v", result, err)
	}
	want := prunedCodeModeFrames(entries)
	want[0] = entries[0]
	assertEntries(t, readPage(t, store, sessionID, 0, 20).GetEntries(), want...)
}
