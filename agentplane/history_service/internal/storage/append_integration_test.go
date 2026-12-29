package storage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// A final count of zero ordinary rows would also pass if Append inserted and
// immediately deleted every frame. Refuse even transient inserts for this range.
func forbidOrdinaryInserts(t *testing.T, store *Store, id uuid.UUID, first, last uint64) {
	t.Helper()
	_, err := store.db.ExecContext(t.Context(), fmt.Sprintf(`ALTER TABLE session_event ADD CONSTRAINT no_transient_rows
		CHECK (session_id <> '%s' OR cursor NOT BETWEEN %d AND %d) NOT VALID`, id, first, last))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := store.db.Exec("ALTER TABLE session_event DROP CONSTRAINT no_transient_rows"); err != nil {
			t.Error(err)
		}
	})
}

func TestAppendPacksNewFramesDirectlyAcrossSparseTail(t *testing.T) {
	p, err := eventblock.NewPacker(eventblock.DefaultProfile(4))
	if err != nil {
		t.Fatal(err)
	}
	const kind = historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: map[historypb.EventKind]*eventblock.Packer{kind: p}})
	id := opened(t, store)
	var events []*eventlogpb.EventEntry
	for i := uint64(1); i <= 10; i++ {
		e := executionEvidenceEntry(i, true)
		e.Event.GetBoundaryRecord().Payload = bytes.Repeat([]byte("provider evidence\x00"), 64)
		events = append(events, e)
	}
	events[1] = entry(2) // A different kind may sit inside a block's cursor range.
	appendEntries(t, store, id, events[:2]...)
	forbidOrdinaryInserts(t, store, id, 3, 9)
	// Fail checkpoint publication after both blocks and the remaining tail
	// have been written. The next append must find the original partial tail.
	if _, err := store.db.ExecContext(t.Context(), fmt.Sprintf(`ALTER TABLE session_history ADD CONSTRAINT fail_checkpoint
		CHECK (id <> '%s' OR last_cursor < 10) NOT VALID`, id)); err != nil {
		t.Fatal(err)
	}
	_, err = store.Append(t.Context(), id, events[2:])
	if _, dropErr := store.db.ExecContext(t.Context(), "ALTER TABLE session_history DROP CONSTRAINT fail_checkpoint"); dropErr != nil {
		t.Fatal(dropErr)
	}
	if err == nil || !strings.Contains(err.Error(), "fail_checkpoint") {
		t.Fatalf("checkpoint failure: %v", err)
	}
	if raw, blocks := packedRows(t, store, id); raw != 2 || blocks != 0 {
		t.Fatalf("rollback left %d rows and %d blocks", raw, blocks)
	}
	assertEntries(t, readPage(t, store, id, 0, 20).Entries, events[:2]...)

	conflict := append(slices.Clone(events[2:]), entry(3))
	_, err = store.Append(t.Context(), id, conflict)
	assertError(t, err, ErrConflict)
	// Include a replay of both a persisted cursor and a pending cursor.
	appendEntries(t, store, id, append(slices.Clone(events[1:]), proto.CloneOf(events[2]))...)
	if raw, blocks := packedRows(t, store, id); raw != 2 || blocks != 2 {
		t.Fatalf("got %d rows and %d blocks", raw, blocks)
	}
	reader := NewStore(store.db, Options{FollowLimits: testFollowLimits})
	assertEntries(t, readPage(t, reader, id, 0, 20).Entries, events...)
	assertEntries(t, followPage(t, reader, id, 3, kind).Entries, events[3:]...)
	// An acknowledgement lost after commit permits an exact replay.
	if got := appendEntries(t, store, id, events...); got != 10 {
		t.Fatalf("replay cursor %d", got)
	}
}

func TestAppendReplayAcrossPagesAndRemovedRange(t *testing.T) {
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: repackTestPackers(t)})
	id := opened(t, store)
	const last = eventblock.MaxEntries + 5
	batch := repackTestEntries(last)
	// The removed range straddles a replay page boundary. Keep it unpacked.
	for _, event := range batch[eventblock.MaxEntries-1:] {
		event.Event = nil
	}
	appendEntries(t, store, id, batch...)
	removeEntries(t, store.db, id, eventblock.MaxEntries, eventblock.MaxEntries+1)
	if got := appendEntries(t, store, id, batch...); got != last {
		t.Fatalf("replay cursor %d, want %d", got, last)
	}

	if _, err := store.db.ExecContext(t.Context(), `DELETE FROM session_event WHERE session_id=$1 AND cursor=$2`, id, last-1); err != nil {
		t.Fatal(err)
	}
	// An unaccounted gap conflicts and leaves any new events uncommitted.
	replay := append([]*eventlogpb.EventEntry{entry(last + 1)}, batch...)
	_, err := store.Append(t.Context(), id, replay)
	assertError(t, err, ErrConflict)
	page := readPage(t, store, id, last, 1)
	if page.LastCursor != last {
		t.Fatalf("cursor after rejected replay %d, want %d", page.LastCursor, last)
	}
}

func TestAppendReplaySkipsUnrequestedCursors(t *testing.T) {
	store := testStore(t)
	id := opened(t, store)
	appendEntries(t, store, id, entries(1, 4)...)
	// A malformed payload makes a read of the skipped cursor observable.
	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_event SET payload=$3 WHERE session_id=$1 AND cursor=$2`, id, 2, []byte{0x80}); err != nil {
		t.Fatal(err)
	}
	if got := appendEntries(t, store, id, entry(3), entry(4), entry(1), entry(3), entry(5), entry(5)); got != 5 {
		t.Fatalf("replay cursor %d, want 5", got)
	}
}

func TestAppendReplayAcceptsOversizedSingleton(t *testing.T) {
	store := testStore(t)
	id := opened(t, store)
	batch := []*eventlogpb.EventEntry{entry(1), nativeEntry(2, strings.Repeat("x", eventblock.MaxBytes)), entry(3)}
	appendEntries(t, store, id, batch...)
	if got := appendEntries(t, store, id, batch...); got != 3 {
		t.Fatalf("replay cursor %d, want 3", got)
	}
}

func TestAppendSettlesAcrossPendingPagesBeforeWriting(t *testing.T) {
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, SettleDeltas: true, EventPackers: repackTestPackers(t)})
	id := opened(t, store)
	chunks := make([]string, 160)
	for i := range chunks {
		chunks[i] = "hello"
	}
	span := textSpan(chunks...).Entries
	// Split a pair across commits. A single settlement spans stored and new
	// cursors, with more pending events than one reverse scan page.
	appendEntries(t, store, id, span[:3]...)
	lastDelta := uint64(len(span) - 2)
	forbidOrdinaryInserts(t, store, id, 4, lastDelta)
	appendEntries(t, store, id, span[3:]...)
	page := readPage(t, store, id, 0, 1000)
	assertEntries(t, page.Entries, span[0], span[1], span[lastDelta], span[lastDelta+1])
	if !slices.Equal(settledRanges(page), [][2]uint64{{3, lastDelta}}) {
		t.Fatalf("settled ranges %v", settledRanges(page))
	}
	appendEntries(t, store, id, span...)
}

func TestAppendLeavesUneconomicalGroupsOutsideTail(t *testing.T) {
	p, err := eventblock.NewPacker(eventblock.DefaultProfile(2))
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: map[historypb.EventKind]*eventblock.Packer{historypb.EventKind(observationNumber(entry(1))): p}})
	id := opened(t, store)
	appendEntries(t, store, id, entry(1))
	appendEntries(t, store, id, entries(2, 5)...)
	var count, compactable int
	if err := store.db.QueryRowContext(t.Context(), `SELECT count(*),count(*) FILTER (WHERE compactable)
		FROM session_event WHERE session_id=$1`, id).Scan(&count, &compactable); err != nil {
		t.Fatal(err)
	}
	if count != 5 || compactable != 1 {
		t.Fatalf("got %d rows with %d still eligible", count, compactable)
	}
	assertEntries(t, readPage(t, store, id, 0, 10).Entries, entries(1, 5)...)
}

func TestDirectBlockStoresCanonicalProviderReferences(t *testing.T) {
	store, id, _ := samplerHTTPBodyStore(t)
	store.options.EventPackers = repackTestPackers(t)
	var batch []*eventlogpb.EventEntry
	for cursor := uint64(1); cursor <= 32; cursor++ {
		batch = append(batch, samplerHTTPBodyEntry(cursor, []byte("provider read"), true, time.Unix(123, 0)))
	}
	forbidOrdinaryInserts(t, store, id, 1, 32)
	replay := proto.CloneOf(batch[0])
	replay.Event.GetBoundaryRecord().Payload = nil
	appendEntries(t, store, id, append(slices.Clone(batch), replay)...)
	fold, err := store.ReadFoldPage(t.Context(), id, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	if len(fold.Entries) != len(batch) {
		t.Fatalf("fold returned %d entries", len(fold.Entries))
	}
	digest := sha256.Sum256([]byte("provider read"))
	for i, entry := range fold.Entries {
		reference := proto.CloneOf(batch[i])
		reference.Event.GetBoundaryRecord().Payload = nil
		reference.Event.GetBoundaryRecord().HttpBodySha256 = digest[:]
		if !proto.Equal(entry, reference) {
			t.Fatalf("unexpected provider reference at cursor %d", entry.Cursor)
		}
	}
	assertEntries(t, readPage(t, store, id, 0, 32).Entries, fold.Entries...)
}

func nativePackingStore(t *testing.T, targetEntries int) *Store {
	t.Helper()
	p, err := eventblock.NewPacker(eventblock.DefaultProfile(targetEntries))
	if err != nil {
		t.Fatal(err)
	}
	return NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: map[historypb.EventKind]*eventblock.Packer{historypb.EventKind_EVENT_KIND_NATIVE: p}})
}

func TestAppendSealsProfitablePartialTail(t *testing.T) {
	store := nativePackingStore(t, 32)
	id := opened(t, store)
	events := []*eventlogpb.EventEntry{nativeEntry(1, strings.Repeat("tail payload ", 64)), entry(2)}
	appendEntries(t, store, id, events...)
	if raw, blocks := packedRows(t, store, id); raw != 2 || blocks != 0 {
		t.Fatalf("small append: got %d rows and %d blocks", raw, blocks)
	}
	for cursor := uint64(3); cursor <= 17; cursor++ {
		events = append(events, nativeEntry(cursor, strings.Repeat("tail payload ", 64)))
	}
	forbidOrdinaryInserts(t, store, id, 3, 17)
	appendEntries(t, store, id, events[2:]...)
	if raw, blocks := packedRows(t, store, id); raw != 1 || blocks != 1 {
		t.Fatalf("partial seal: got %d rows and %d blocks", raw, blocks)
	}
	reader := NewStore(store.db, Options{FollowLimits: testFollowLimits})
	assertEntries(t, readPage(t, reader, id, 0, 20).Entries, events...)
	assertEntries(t, followPage(t, reader, id, 2, historypb.EventKind_EVENT_KIND_NATIVE).Entries, events[2:]...)
	if cursor := appendEntries(t, store, id, events...); cursor != 17 {
		t.Fatalf("replay cursor %d, want 17", cursor)
	}
}

func TestAppendPreservesUneconomicalPartialTailForFullSeal(t *testing.T) {
	store := nativePackingStore(t, 32)
	id := opened(t, store)
	var events []*eventlogpb.EventEntry
	for cursor := uint64(1); cursor <= 32; cursor++ {
		line := "short"
		if cursor > 16 {
			line = strings.Repeat("tail payload ", 64)
		}
		events = append(events, nativeEntry(cursor, line))
	}
	appendEntries(t, store, id, events[:16]...)
	if raw, blocks := packedRows(t, store, id); raw != 16 || blocks != 0 {
		t.Fatalf("uneconomical partial tail: got %d rows and %d blocks", raw, blocks)
	}
	forbidOrdinaryInserts(t, store, id, 17, 32)
	appendEntries(t, store, id, events[16:]...)
	if raw, blocks := packedRows(t, store, id); raw != 0 || blocks != 1 {
		t.Fatalf("full seal: got %d rows and %d blocks", raw, blocks)
	}
	assertEntries(t, readPage(t, store, id, 0, 32).Entries, events...)
}

func TestAppendKeepsLargeSharedPrefixInTail(t *testing.T) {
	store := nativePackingStore(t, 16)
	id := opened(t, store)

	// Zstd shares this prefix across frames, but each new block would pay for it again.
	var prefix [3800]byte
	rand.NewChaCha8([32]byte{}).Read(prefix[:])
	line := hex.EncodeToString(prefix[:])
	var batch []*eventlogpb.EventEntry
	for cursor := uint64(1); cursor <= 8; cursor++ {
		batch = append(batch, nativeEntry(cursor, line))
	}
	appendEntries(t, store, id, batch...)
	if raw, blocks := packedRows(t, store, id); raw != 8 || blocks != 0 {
		t.Fatalf("got %d rows and %d blocks", raw, blocks)
	}
	assertEntries(t, readPage(t, store, id, 0, 32).Entries, batch...)
}
