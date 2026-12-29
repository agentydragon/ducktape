package sessionstore

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

func queryLiveTail(t *testing.T, store *Store, sessionID string, through uint64, profile eventblock.Profile) []packingEntry {
	t.Helper()
	frames, err := readLiveTail(t.Context(), store.DB(), sessionID, through, profile.TargetBytes, profile.TargetEntries)
	if err != nil {
		t.Fatal(err)
	}
	return frames
}

func traceLiveJournalInserts(t *testing.T, store *Store) {
	t.Helper()
	postgres.Exec(t, store.DB(), `
		CREATE TABLE journal_insert_log(sequence bigint);
		CREATE FUNCTION record_journal_insert() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			INSERT INTO journal_insert_log(sequence) VALUES (NEW.sequence);
			RETURN NULL;
		END $$;
		CREATE TRIGGER record_insert AFTER INSERT ON sampler_event
			FOR EACH ROW EXECUTE FUNCTION record_journal_insert()`)
}

func assertLiveJournalInserts(t *testing.T, store *Store, want ...int64) {
	t.Helper()
	var got pq.Int64Array
	if err := store.DB().QueryRowContext(t.Context(), `SELECT ARRAY(SELECT sequence FROM journal_insert_log ORDER BY sequence)`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("standalone INSERTs at %v, want %v", got, want)
	}
}

func appendLiveTestEvents(t *testing.T, store *Store, sessionID string, payloads ...[]byte) [][]byte {
	t.Helper()
	frames := make([][]byte, 0, len(payloads))
	if err := store.transaction(t.Context(), "sampler.test_live_append", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSessionHeader(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		for _, payload := range payloads {
			entry, err := store.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{
				BoundaryRecord: &eventpb.BoundaryRecord{Payload: payload, MediaType: "application/octet-stream"},
			}})
			if err != nil {
				return err
			}
			frame, err := proto.MarshalOptions{Deterministic: true}.Marshal(entry)
			if err != nil {
				return err
			}
			frames = append(frames, frame)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return frames
}

func TestLiveJournalWritesCompletedBlocksDirectly(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	// Join the existing uncompressed setup rows, a gzip row from the disabled
	// path, and pending events in the first block.
	appendLiveTestEvents(t, store, session.ID, bytes.Repeat([]byte("persisted gzip entry "), 400))
	through := session.Cursor + 1
	want := eventFrames(t, store, session.ID, 1, through)
	traceLiveJournalInserts(t, store)

	const targetEntries = 5
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: targetEntries, Level: 3}
	// Cross the decoder's entry limit mid-block and leave one final partial row.
	blockCount := eventblock.MaxEntries/targetEntries + 2
	last := uint64(blockCount*targetEntries + 1)
	payloads := make([][]byte, last-through)
	shared := bytes.Repeat([]byte("compressible pending event "), 30)
	for i := range payloads {
		payloads[i] = shared
	}
	want = append(want, appendLiveTestEvents(t, store, session.ID, payloads...)...)

	assertLiveJournalInserts(t, store, int64(last))
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1
		AND last_sequence=first_sequence+$2-1 AND (first_sequence-1)%$2=0`, session.ID, targetEntries); got != blockCount {
		t.Fatalf("installed %d expected blocks, want %d", got, blockCount)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event WHERE session_id=$1`, session.ID); got != 1 {
		t.Fatalf("retained %d standalone rows, want 1", got)
	}
	if cursor, err := store.CurrentCursor(t.Context(), session.ID); err != nil || cursor != last {
		t.Fatalf("cursor=%d err=%v, want %d", cursor, err, last)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, 1, last), want)
}

func TestLiveJournalWritesProfitablePartialTailDirectly(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.DefaultProfile(32)
	traceLiveJournalInserts(t, store)

	shared := bytes.Repeat([]byte("parsed provider event "), 24)
	small := appendLiveTestEvents(t, store, session.ID, shared, shared)
	through := session.Cursor + uint64(len(small))
	written := []int64{int64(session.Cursor + 1), int64(through)}
	assertLiveJournalInserts(t, store, written...)
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1`, session.ID); got != 0 {
		t.Fatalf("short commit installed %d blocks", got)
	}
	prefix := eventFrames(t, store, session.ID, 1, through)
	assertFramesEqual(t, prefix[session.Cursor:], small)

	pending := make([][]byte, 8)
	for i := range pending {
		pending[i] = shared
	}
	want := append(prefix, appendLiveTestEvents(t, store, session.ID, pending...)...)
	last := uint64(len(want))
	assertLiveJournalInserts(t, store, written...)
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block
		WHERE session_id=$1 AND first_sequence=1 AND last_sequence=$2`, session.ID, last); got != 1 {
		t.Fatalf("partial commit installed %d expected blocks", got)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event WHERE session_id=$1`, session.ID); got != 0 {
		t.Fatalf("partial commit retained %d ordinary rows", got)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, 1, last), want)
	// The exporter can start a page inside the block at its acknowledged cursor.
	assertFramesEqual(t, eventFrames(t, store, session.ID, through, through+2), want[through-1:through+2])
}

func TestLiveJournalKeepsIneligiblePartialTailsOpen(t *testing.T) {
	for _, name := range []string{"large prior frame", "low compression savings"} {
		t.Run(name, func(t *testing.T) {
			store := newTestStore(t)
			session := openSessionForStore(t, store, "")
			through := session.Cursor
			random := rand.New(rand.NewSource(17))
			shared := bytes.Repeat([]byte("parsed provider event "), 36)
			pending := make([][]byte, 8)
			if name == "large prior frame" {
				catalog := make([]byte, 2400)
				_, _ = random.Read(catalog)
				appendLiveTestEvents(t, store, session.ID, catalog)
				through++
				for i := range pending {
					pending[i] = shared
				}
			} else {
				for i := range pending {
					pending[i] = make([]byte, len(shared))
					_, _ = random.Read(pending[i])
				}
			}
			store.eventBlockV2Writes = true
			store.eventBlockProfile = eventblock.DefaultProfile(32)
			traceLiveJournalInserts(t, store)

			open := appendLiveTestEvents(t, store, session.ID, pending...)
			var written []int64
			for i := range pending {
				written = append(written, int64(through)+int64(i)+1)
			}
			assertLiveJournalInserts(t, store, written...)
			if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1`, session.ID); got != 0 {
				t.Fatalf("partial commit installed %d blocks", got)
			}

			// Both partial runs can still share a later full block.
			more := make([][]byte, 32-int(through)-len(pending))
			for i := range more {
				more[i] = shared
			}
			want := append(open, appendLiveTestEvents(t, store, session.ID, more...)...)
			assertLiveJournalInserts(t, store, written...)
			if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block
				WHERE session_id=$1 AND first_sequence=1 AND last_sequence=32`, session.ID); got != 1 {
				t.Fatalf("full commit installed %d expected blocks", got)
			}
			assertFramesEqual(t, eventFrames(t, store, session.ID, through+1, 32), want)
		})
	}
}

func TestLiveJournalKeepsOversizedAndUnprofitableRows(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	replaceRowsWithBlock(t, store, session.ID, 1, session.Cursor)
	traceLiveJournalInserts(t, store)
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 1024, TargetEntries: 2, Level: 3}

	incompressible := make([]byte, 1500)
	random := rand.New(rand.NewSource(17))
	_, _ = random.Read(incompressible)
	oversized := bytes.Repeat([]byte{'x'}, eventblock.MaxBytes)
	shared := bytes.Repeat([]byte("pending "), 30)
	want := appendLiveTestEvents(t, store, session.ID, incompressible, oversized, shared, shared, []byte("partial"))

	through := int64(session.Cursor)
	assertLiveJournalInserts(t, store, through+1, through+2, through+5)
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block
		WHERE session_id=$1 AND first_sequence=$2 AND last_sequence=$3`, session.ID, through+3, through+4); got != 1 {
		t.Fatalf("installed %d blocks for the profitable run, want 1", got)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, session.Cursor+1, session.Cursor+5), want)
}

func TestLiveTailGuardReturnsNoPayloadForSmallTail(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	profile := eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 4, Level: 3}

	rows := queryLiveTail(t, store, session.ID, 3, profile)
	if len(rows) != 0 {
		t.Fatalf("small-tail query returned payload rows: %+v", rows)
	}
}

func TestLiveTailGuardFallsBackAtThresholdsAndUnknownBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, store *Store, sessionID string, profile *eventblock.Profile)
	}{
		{
			name: "entry threshold",
			mutate: func(_ *testing.T, _ *Store, _ string, profile *eventblock.Profile) {
				profile.TargetEntries = 3
			},
		},
		{
			name: "byte threshold",
			mutate: func(t *testing.T, store *Store, sessionID string, profile *eventblock.Profile) {
				frames := eventFrames(t, store, sessionID, 1, 3)
				profile.TargetBytes = 0
				for _, frame := range frames {
					profile.TargetBytes += len(frame) + 4
				}
			},
		},
		{
			name: "gzip row",
			mutate: func(t *testing.T, store *Store, sessionID string, _ *eventblock.Profile) {
				frame := eventFrames(t, store, sessionID, 1, 1)[0]
				var compressed bytes.Buffer
				writer := gzip.NewWriter(&compressed)
				if _, err := writer.Write(frame); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				postgres.Exec(t, store.DB(), `UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2`, sessionID, 1, compressed.Bytes())
			},
		},
		{
			name: "sequence gap",
			mutate: func(t *testing.T, store *Store, sessionID string, _ *eventblock.Profile) {
				postgres.Exec(t, store.DB(), `DELETE FROM sampler_event WHERE session_id=$1 AND sequence=2`, sessionID)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := newTestStore(t)
			session := openSessionForStore(t, store, "")
			appendAPBTestJournalThrough(t, store, session.ID, 3)
			profile := eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 128, Level: 3}
			test.mutate(t, store, session.ID, &profile)

			rows := queryLiveTail(t, store, session.ID, 3, profile)
			if len(rows) == 0 {
				t.Fatal("fallback returned no rows")
			}
			if rows[0].standaloneWire == nil {
				t.Fatalf("fallback omitted the first bounded payload: %+v", rows)
			}
		})
	}
}

func TestLiveTailGuardPreservesCountSealAndReplay(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	wantPrefix := eventFrames(t, store, session.ID, 1, 3)
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 5, Level: 3}

	if rows := queryLiveTail(t, store, session.ID, 3, store.eventBlockProfile); len(rows) != 0 {
		t.Fatalf("pre-threshold tail did not take fast path: %+v", rows)
	}
	if err := appendOneJournalEvent(t.Context(), store, session.ID); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1`, session.ID); got != 0 {
		t.Fatalf("below-threshold append installed %d blocks", got)
	}
	if err := appendOneJournalEvent(t.Context(), store, session.ID); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1 AND first_sequence=1 AND last_sequence=5`, session.ID); got != 1 {
		t.Fatalf("count threshold installed %d expected blocks", got)
	}
	got := eventFrames(t, store, session.ID, 1, 5)
	assertFramesEqual(t, got[:3], wantPrefix)
}

func TestLiveTailGuardPreservesByteCuts(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 4)
	wantPrefix := eventFrames(t, store, session.ID, 1, 4)
	profile := eventblock.Profile{TargetBytes: len(wantPrefix[0]) + len(wantPrefix[1]) + 8, TargetEntries: 10, Level: 3}
	store.eventBlockV2Writes = true
	store.eventBlockProfile = profile

	if err := appendOneJournalEvent(t.Context(), store, session.ID); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1 AND
		((first_sequence=1 AND last_sequence=2) OR (first_sequence=3 AND last_sequence=4))`, session.ID); got != 2 {
		t.Fatalf("byte threshold produced %d expected blocks", got)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event WHERE session_id=$1 AND sequence=5`, session.ID); got != 1 {
		t.Fatalf("partial tail row count=%d, want 1", got)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, 1, 4), wantPrefix)
}

func TestLiveTailGuardPreservesRollbackOnMalformedCompressedRow(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	postgres.Exec(t, store.DB(), `UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2`, session.ID, 1, []byte{0x1f, 0x8b, 0xff})
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 4, Level: 3}

	if err := appendOneJournalEvent(t.Context(), store, session.ID); err == nil {
		t.Fatal("append accepted an invalid compressed row")
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event WHERE session_id=$1`, session.ID); got != 3 {
		t.Fatalf("failed append left %d rows, want 3", got)
	}
	if cursor, err := store.CurrentCursor(t.Context(), session.ID); err != nil || cursor != 3 {
		t.Fatalf("failed append cursor=%d err=%v, want cursor 3", cursor, err)
	}
}

func TestPartialJournalSealRollsBackOnShortDelete(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	prefix := eventFrames(t, store, session.ID, 1, 3)
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.DefaultProfile(32)
	const pending = 8
	appendPartial := func() error {
		return store.transaction(t.Context(), "sampler.test_partial_append", func(ctx context.Context, tx *sql.Tx) error {
			_, locked, err := lockSessionHeader(ctx, tx, session.ID)
			if err != nil {
				return err
			}
			for range pending {
				if _, err := store.appendEvent(ctx, tx, locked, &eventpb.Event{Observation: &eventpb.Event_TextDelta{
					TextDelta: &eventpb.TextDelta{ItemId: "item", Text: strings.Repeat("observation", 40)},
				}}); err != nil {
					return err
				}
			}
			return nil
		})
	}
	observe := wakeups.Observe(t, store.DB(), dsn, OutboxChannel)

	// Suppress one deletion after the block has been installed. The delete count
	// must still abort the transaction before publishing the cursor and wakeup.
	postgres.Exec(t, store.DB(), `
		CREATE FUNCTION keep_row() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RETURN NULL; END $$;
		CREATE TRIGGER keep_second BEFORE DELETE ON sampler_event
		FOR EACH ROW WHEN (OLD.sequence = 2) EXECUTE FUNCTION keep_row()`)
	failed := observe(func() {
		err := appendPartial()
		if err == nil || !strings.Contains(err.Error(), "deleted 2 live journal rows") {
			t.Fatalf("short delete error = %v", err)
		}
	})
	if failed[OutboxChannel] {
		t.Fatal("aborted seal woke the exporter")
	}
	if cursor, err := store.CurrentCursor(t.Context(), session.ID); err != nil || cursor != 3 {
		t.Fatalf("aborted seal cursor=%d err=%v, want cursor 3", cursor, err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1`, session.ID); got != 0 {
		t.Fatalf("aborted seal left %d blocks", got)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, 1, 3), prefix)

	postgres.Exec(t, store.DB(), `DROP TRIGGER keep_second ON sampler_event`)
	committed := observe(func() {
		if err := appendPartial(); err != nil {
			t.Fatal(err)
		}
	})
	if !committed[OutboxChannel] {
		t.Fatal("committed seal did not wake the exporter")
	}
	last := uint64(3 + pending)
	if cursor, err := store.CurrentCursor(t.Context(), session.ID); err != nil || cursor != last {
		t.Fatalf("committed partial seal cursor=%d err=%v, want %d", cursor, err, last)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, 1, last)[:3], prefix)
}

func TestJournalPackingBoundaries(t *testing.T) {
	profile := eventblock.Profile{TargetBytes: 1024, TargetEntries: 8, Level: 1}
	entries := []packingEntry{
		{sequence: 1, frame: []byte("a")},
		{sequence: 3, frame: []byte("b")},
		{sequence: 4, standaloneWire: []byte("opaque")},
		{sequence: 5, frame: []byte("c")},
		{sequence: 6, frame: []byte("d")},
		{sequence: 7, frame: []byte("e")},
	}
	type cut struct {
		first, last uint64
		block       bool
	}
	check := func(through uint64, flush bool, want []cut) {
		t.Helper()
		var got []cut
		packer, err := eventblock.NewPacker(profile)
		if err != nil {
			t.Fatal(err)
		}
		err = packJournal(entries, packer, through, flush, func(source []packingEntry, block []byte) error {
			got = append(got, cut{source[0].sequence, source[len(source)-1].sequence, block != nil})
			return nil
		})
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("through %d, flush %t: got %v, %v, want %v", through, flush, got, err, want)
		}
	}
	closed := []cut{{1, 1, true}, {3, 3, true}, {4, 4, false}}
	check(7, false, closed)
	check(6, true, append(closed, cut{5, 6, true}, cut{7, 7, true}))
}

func TestLiveJournalPackerReuse(t *testing.T) {
	store := New(nil, 0, testSettings())
	store.eventBlockProfile = eventblock.DefaultProfile(2)
	pack := func(value byte, hold func()) error {
		entries := []packingEntry{
			{sequence: 1, standaloneWire: bytes.Repeat([]byte{value}, 4096)},
			{sequence: 2, standaloneWire: []byte("end")},
		}
		sealed := false
		err := store.packLiveJournal(slices.Values(entries), 0, 2, func(source []packingEntry, payload []byte) error {
			if hold != nil {
				hold()
			}
			sealed = true
			return verifyJournalBlock(blockReadLimits{}, payload, 1, 2, source)
		})
		if err != nil {
			return err
		}
		if !sealed {
			return errors.New("expected a sealed block")
		}
		return nil
	}
	if err := pack('a', nil); err != nil {
		t.Fatal(err)
	}
	first := store.idleJournalPacker.Load()
	if err := pack('b', nil); err != nil {
		t.Fatal(err)
	}
	if first == nil || store.idleJournalPacker.Load() != first {
		t.Fatal("sequential flushes did not reuse the packer")
	}

	// Hold the first block write open until a second flush has finished.
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- pack('c', func() { close(entered); <-release }) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("flush ended before the write: %v", err)
	}
	err := pack('d', nil)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if cached := store.idleJournalPacker.Load(); cached == nil || cached == first {
		t.Fatal("expected to retain the first packer returned")
	}

	store.eventBlockProfile.TargetEntries = 3
	entries := []packingEntry{{sequence: 1, standaloneWire: []byte("a")}, {sequence: 2, standaloneWire: []byte("b")}}
	if err := store.packLiveJournal(slices.Values(entries), 0, 2, func([]packingEntry, []byte) error {
		return errors.New("sealed a partial tail with the old profile")
	}); err != nil {
		t.Fatal(err)
	}
}
