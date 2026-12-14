package sessionstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"google.golang.org/protobuf/proto"
)

func appendLegacyHTTPPruneFixture(t *testing.T, store *Store, id string) ([]*eventlogpb.EventEntry, uint64) {
	t.Helper()
	var result []*eventlogpb.EventEntry
	err := store.transaction(t.Context(), "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSession(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, boundary := range []*eventpb.BoundaryRecord{
			{Boundary: "provider_wire", Direction: "received", MediaType: "application/json", Payload: []byte(`{"bytes":"YWJj"}`)},
			{Boundary: "provider_wire", Direction: "received", MediaType: "application/octet-stream", Payload: bytes.Repeat([]byte{0, 0xff, 0x80}, 3000)},
			{Boundary: "provider_wire", Direction: "received", MediaType: "application/octet-stream", Payload: []byte("block fragment repeated across provider observations")},
			{Boundary: "provider", Direction: "received", MediaType: "application/json", Payload: []byte(`{"type":"response.completed","opaque":"provider-continuation"}`)},
			{Boundary: "provider_wire", Direction: "received", MediaType: "application/octet-stream", Payload: []byte("pending fragment")},
		} {
			boundary.CorrelationId, boundary.ParentId, boundary.RecordId = "attempt", "turn", "fixture"
			boundary.FragmentIndex, boundary.FragmentCount = uint32(len(result)), 5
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
	return result, result[len(result)-1].GetCursor()
}

func readHTTPPruneFixture(t *testing.T, store *Store, id string, first uint64) []*eventlogpb.EventEntry {
	t.Helper()
	entries, err := store.Events(t.Context(), id, first-1, 64)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func assertHTTPPruneFixture(t *testing.T, got, original []*eventlogpb.EventEntry, through uint64) {
	t.Helper()
	if len(got) != len(original) {
		t.Fatalf("read %d events, want %d", len(got), len(original))
	}
	for i, before := range original {
		expected := proto.CloneOf(before)
		record := expected.GetEvent().GetBoundaryRecord()
		if expected.GetCursor() <= through && record.GetBoundary() == "provider_wire" {
			digest := sha256.Sum256(record.GetPayload())
			record.Payload, record.HttpBodySha256 = nil, digest[:]
		}
		if !proto.Equal(got[i], expected) {
			t.Errorf("event at cursor %d differs after replay", expected.GetCursor())
		}
	}
}

func TestLegacyHTTPBodyPruningKeepsUnconfirmedAndUnrelatedEvidence(t *testing.T) {
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	entries, opening := appendLegacyHTTPPruneFixture(t, store, session.ID)
	first, gzipCursor, blockFirst := entries[0].GetCursor(), entries[1].GetCursor(), entries[2].GetCursor()
	raw, err := store.readHTTPBodyPruneSource(t.Context(), session.ID, gzipCursor, opening)
	if err != nil || !eventcodec.IsGzip(raw.payload) {
		t.Fatalf("gzip fixture source: %v", err)
	}
	replaceRowsWithBlock(t, store, session.ID, blockFirst, opening)
	original := readHTTPPruneFixture(t, store, session.ID, first)
	originalFrames := eventFrames(t, store, session.ID, first, opening)

	store.httpBodyReleaseTarget = "history-a"
	if err := store.CommitCheckpoint(t.Context(), session.ID, "history-b", opening); err != nil {
		t.Fatal(err)
	}
	options := HTTPBodyPruneOptions{
		LockBudget: DefaultJournalCompactionOptions().LockBudget,
		ConfirmHandoff: func(context.Context, string) (uint64, error) {
			t.Fatal("dry run contacted History")
			return 0, nil
		},
		BeforeBatch: func(context.Context, int64) error { return nil },
	}
	preview, err := store.PruneLegacyHTTPBodies(t.Context(), session.ID, options)
	if err != nil || preview.Through != 0 || preview.PrunedFragments != 0 || preview.PendingFragments != 4 {
		t.Fatalf("preview used another destination's checkpoint: %+v, %v", preview, err)
	}
	if err := store.CommitCheckpoint(t.Context(), session.ID, "history-a", opening); err != nil {
		t.Fatal(err)
	}
	preview, err = store.PruneLegacyHTTPBodies(t.Context(), session.ID, options)
	if err != nil || preview.Through != opening || preview.PrunedFragments != 4 || preview.ChangedOrdinaryRows != 2 || preview.ChangedBlocks != 1 {
		t.Fatalf("checkpoint estimate: %+v, %v", preview, err)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, first, opening), originalFrames)

	var announced, probes int
	var lastGuardBytes int64
	options.Apply = true
	options.BeforeBatch = func(_ context.Context, bytes int64) error {
		lastGuardBytes = bytes
		if bytes == 0 {
			announced++
		}
		return nil
	}
	options.ConfirmHandoff = func(_ context.Context, id string) (uint64, error) {
		if lastGuardBytes != 0 || announced != 1 || id != session.ID {
			t.Fatalf("unexpected probe for %q after %d announcement guard checks", id, announced)
		}
		probes++
		return blockFirst, nil
	}
	applied, err := store.PruneLegacyHTTPBodies(t.Context(), session.ID, options)
	if err != nil || applied.Through != blockFirst || applied.PrunedFragments != 3 || applied.PendingFragments != 1 ||
		applied.PendingBodyBytes != int64(len(entries[4].GetEvent().GetBoundaryRecord().GetPayload())) ||
		applied.ChangedOrdinaryRows != 2 || applied.ChangedBlocks != 1 || announced != 1 || probes != 1 {
		t.Fatalf("partially confirmed result: %+v, announcements=%d, probes=%d, %v", applied, announced, probes, err)
	}
	assertHTTPPruneFixture(t, readHTTPPruneFixture(t, store, session.ID, first), original, blockFirst)
	partialFrames := eventFrames(t, store, session.ID, first, opening)
	assertFramesEqual(t, partialFrames[3:], originalFrames[3:])

	options.ConfirmHandoff = func(context.Context, string) (uint64, error) { return opening, nil }
	retry, err := store.PruneLegacyHTTPBodies(t.Context(), session.ID, options)
	if err != nil || retry.PrunedFragments != 1 || retry.PendingFragments != 0 || retry.ChangedBlocks != 1 || retry.ChangedOrdinaryRows != 0 {
		t.Fatalf("retry: %+v, %v", retry, err)
	}
	allFrames := eventFrames(t, store, session.ID, first, opening)
	assertFramesEqual(t, allFrames[:4], partialFrames[:4])
	assertHTTPPruneFixture(t, readHTTPPruneFixture(t, store, session.ID, first), original, opening)

	options.ConfirmHandoff = func(context.Context, string) (uint64, error) {
		t.Fatal("already-pruned journal contacted History")
		return 0, nil
	}
	if rerun, err := store.PruneLegacyHTTPBodies(t.Context(), session.ID, options); err != nil || rerun.PrunedFragments != 0 || rerun.PendingFragments != 0 {
		t.Fatalf("idempotent rerun: %+v, %v", rerun, err)
	}
}

func TestLegacyHTTPPruneRetriesAChangedLayout(t *testing.T) {
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	entries, opening := appendLegacyHTTPPruneFixture(t, store, session.ID)
	first := entries[0].GetCursor()
	store.httpBodyReleaseTarget = "history"
	var guarded, confirmed int
	var pacedBytes, retriedBytes, scannedBytes, savedBytes int64
	var scannedEvents uint64
	options := HTTPBodyPruneOptions{
		Apply:      true,
		LockBudget: DefaultJournalCompactionOptions().LockBudget,
		ConfirmHandoff: func(context.Context, string) (uint64, error) {
			confirmed++
			return opening, nil
		},
		BeforeBatch: func(_ context.Context, sourceBytes int64) error {
			pacedBytes += sourceBytes
			if sourceBytes != 0 && confirmed > 0 {
				guarded++
				if guarded == 1 {
					retriedBytes = sourceBytes
					replaceRowsWithBlock(t, store, session.ID, first, opening)
				}
			}
			return nil
		},
		OnProgress: func(events uint64, scanned, saved int64) {
			scannedEvents += events
			scannedBytes += scanned
			savedBytes += saved
		},
	}
	result, err := store.PruneLegacyHTTPBodies(t.Context(), session.ID, options)
	if err != nil || result.PrunedFragments != 4 || result.ChangedBlocks != 1 || result.ChangedOrdinaryRows != 0 || guarded != 2 || confirmed != 1 {
		t.Fatalf("apply after concurrent repack: %+v, guarded=%d, confirmed=%d, %v", result, guarded, confirmed, err)
	}
	if scannedEvents != result.ScannedEvents || scannedBytes != pacedBytes-retriedBytes ||
		savedBytes != result.SourceBytes-result.ReplacementBytes {
		t.Fatalf("scan progress events=%d scanned=%d saved=%d; paced=%d retried=%d; result=%+v",
			scannedEvents, scannedBytes, savedBytes, pacedBytes, retriedBytes, result)
	}
	assertHTTPPruneFixture(t, readHTTPPruneFixture(t, store, session.ID, first), entries, opening)
}

func TestLegacyHTTPPruneKeepsBodiesWhenHandoffFails(t *testing.T) {
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	entries, opening := appendLegacyHTTPPruneFixture(t, store, session.ID)
	first := entries[0].GetCursor()
	before := eventFrames(t, store, session.ID, first, opening)
	failure := errors.New("execution Identity was revoked")
	options := HTTPBodyPruneOptions{
		Apply:          true,
		LockBudget:     DefaultJournalCompactionOptions().LockBudget,
		ConfirmHandoff: func(context.Context, string) (uint64, error) { return opening, failure },
		BeforeBatch:    func(context.Context, int64) error { return nil },
	}
	if _, err := store.PruneLegacyHTTPBodies(t.Context(), session.ID, options); err == nil || !strings.Contains(err.Error(), "configured release") {
		t.Fatalf("apply with keep policy returned %v", err)
	}
	store.httpBodyReleaseTarget = "history"
	if err := store.CommitCheckpoint(t.Context(), session.ID, "history", opening); err != nil {
		t.Fatal(err)
	}
	result, err := store.PruneLegacyHTTPBodies(t.Context(), session.ID, options)
	if !errors.Is(err, failure) || result.Through != 0 || result.PrunedFragments != 0 || result.PendingFragments != 4 {
		t.Fatalf("apply after failed handoff: %+v, %v", result, err)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, first, opening), before)
}

func TestLegacyHTTPPruneKeepsABlockIfADigestWouldExceedItsFormatLimit(t *testing.T) {
	entry := &eventlogpb.EventEntry{Cursor: 1, Event: &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{
		BoundaryRecord: &eventpb.BoundaryRecord{Boundary: "provider_wire", Direction: "received", Payload: []byte("x")},
	}}}
	wire, err := proto.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	frames := [][]byte{wire, make([]byte, eventblock.MaxBytes-len(wire)-8)}
	packer, err := eventblock.NewPacker(eventblock.DefaultProfile(128))
	if err != nil {
		t.Fatal(err)
	}
	source, err := packer.Encode(frames)
	if err != nil {
		t.Fatal(err)
	}
	batch := repackStorage{first: 1, last: 2, block: true, payload: source}
	change, replacement, err := prepareHTTPBodyPrune(batch, frames, []*eventlogpb.EventEntry{entry}, 1, packer)
	if err != nil || replacement != nil || change.UnfitBlocks != 1 || change.PendingFragments != 1 || change.PrunedFragments != 0 {
		t.Fatalf("over-limit replacement: %+v, replacement=%t, %v", change, replacement != nil, err)
	}
}
