package storage

import (
	"database/sql"
	"math"
	"slices"
	"strings"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func followPage(t *testing.T, store *Store, sessionID uuid.UUID, after uint64, kinds ...historypb.EventKind) FollowPage {
	t.Helper()
	page, err := store.ReadFollowEntries(t.Context(), sessionID, after, kinds, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func TestFollowStarts(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entry(1), nativeEntry(2, "a"), entry(3), nativeEntry(4, "b"))
	for _, test := range []struct {
		name    string
		request *historypb.FollowSessionRequest
		want    uint64
		wantErr error
	}{
		{"beginning", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{}}, 0, nil},
		{"cursor", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 2}}, 2, nil},
		{"tail", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_Tail{Tail: &emptypb.Empty{}}}, 4, nil},
		{"held window", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 2}, View: &historypb.ViewFilter{WindowContext: true}, WindowHeld: true}, 2, nil},
		{"held window without window context", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 2}, WindowHeld: true}, 0, ErrInvalidArgument},
		{"held window from the tail", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_Tail{Tail: &emptypb.Empty{}}, View: &historypb.ViewFilter{WindowContext: true}, WindowHeld: true}, 0, ErrInvalidArgument},
		{"no start", &historypb.FollowSessionRequest{}, 0, ErrInvalidArgument},
		{"unknown kind", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{}, Kinds: []historypb.EventKind{9999}}, 0, ErrInvalidArgument},
		{"unspecified filter", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{}, Kinds: []historypb.EventKind{0}}, 0, ErrInvalidArgument},
		{"above tail", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 5}}, 0, ErrOutOfRange},
		{"unsigned overflow", &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: math.MaxUint64}}, 0, ErrOutOfRange},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := store.ResolveFollowStart(t.Context(), sessionID, test.request)
			if got != test.want {
				t.Fatalf("start %d, want %d", got, test.want)
			}
			if test.wantErr != nil {
				assertError(t, err, test.wantErr)
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
	_, err := store.ResolveFollowStart(t.Context(), uuid.New(), &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_AfterCursor{}})
	assertError(t, err, ErrNotFound)
	tail, err := store.ResolveFollowStart(t.Context(), sessionID, &historypb.FollowSessionRequest{Start: &historypb.FollowSessionRequest_Tail{Tail: &emptypb.Empty{}}})
	if err != nil {
		t.Fatal(err)
	}
	appendEntries(t, store, sessionID, entry(5))
	assertEntries(t, followPage(t, store, sessionID, tail).Entries, entry(5))
}

func TestFollowEntryBoundsAndFilteredCursor(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	batch := entries(1, 260)
	batch[128] = nativeEntry(129, "selected")
	appendEntries(t, store, sessionID, batch...)
	first := followPage(t, store, sessionID, 0)
	if len(first.Entries) != testFollowEntries || first.ThroughCursor != 128 || first.LastCursor != 260 {
		t.Fatalf("first page: %d entries through %d of %d", len(first.Entries), first.ThroughCursor, first.LastCursor)
	}
	second := followPage(t, store, sessionID, first.ThroughCursor)
	if len(second.Entries) != testFollowEntries || second.ThroughCursor != 256 {
		t.Fatalf("second page: %d entries through %d", len(second.Entries), second.ThroughCursor)
	}
	last := followPage(t, store, sessionID, second.ThroughCursor)
	assertEntries(t, last.Entries, batch[256:]...)
	if last.ThroughCursor != 260 {
		t.Fatalf("last page through %d", last.ThroughCursor)
	}
	filtered := followPage(t, store, sessionID, 0, historypb.EventKind_EVENT_KIND_NATIVE)
	assertEntries(t, filtered.Entries, batch[128])
	if filtered.ThroughCursor != 260 {
		t.Fatalf("filtered page through %d", filtered.ThroughCursor)
	}
	// Repeated kinds are set membership, and merging multiple indexed kinds preserves cursor order.
	multiple := followPage(t, store, sessionID, 120, historypb.EventKind_EVENT_KIND_NATIVE,
		historypb.EventKind_EVENT_KIND_HARNESS_STARTED, historypb.EventKind_EVENT_KIND_NATIVE)
	assertEntries(t, multiple.Entries, batch[120:248]...)
	if multiple.ThroughCursor != 248 {
		t.Fatalf("multiple kinds through %d", multiple.ThroughCursor)
	}
	empty := followPage(t, store, sessionID, 0, historypb.EventKind_EVENT_KIND_TURN_COMPLETED)
	if len(empty.Entries) != 0 || empty.ThroughCursor != 260 {
		t.Fatalf("filtered empty page: %+v", empty)
	}
	_, err := store.ReadFollowEntries(t.Context(), sessionID, math.MaxUint64, nil, true, nil)
	assertError(t, err, ErrOutOfRange)
	_, err = store.ReadFollowEntries(t.Context(), uuid.New(), 0, nil, true, nil)
	assertError(t, err, ErrNotFound)
}

func TestFollowByteBoundAndOversizedEntry(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	batch := []*eventlogpb.EventEntry{
		nativeEntry(1, strings.Repeat("a", testFollowBytes/2)),
		nativeEntry(2, strings.Repeat("b", testFollowBytes/2)),
		nativeEntry(3, strings.Repeat("c", testFollowBytes+1)),
		entry(4),
	}
	appendEntries(t, store, sessionID, batch...)
	for i := range batch {
		page := followPage(t, store, sessionID, uint64(i))
		assertEntries(t, page.Entries, batch[i])
		wantThrough := uint64(i + 1)
		if page.ThroughCursor != wantThrough {
			t.Fatalf("page after %d through %d, want %d", i, page.ThroughCursor, wantThrough)
		}
		if i != 2 && proto.Size(page.Entries[0]) > testFollowBytes {
			t.Fatal("normal frame exceeds byte bound")
		}
	}
}

func TestFollowResumesAcrossConfiguredLimits(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: FollowLimits{Entries: 3, Settlements: 1, MaxBytes: 512}})
	sessionID := opened(t, store)
	batch := entries(1, 7)
	batch[0] = nativeEntry(1, strings.Repeat("x", 1024))
	appendEntries(t, store, sessionID, batch...)
	for _, cursor := range []uint64{2, 3} {
		if err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			return recordSettlement(t.Context(), blockReadLimits{}, tx, sessionID, &historypb.SettledDeltas{CompletionCursor: cursor}, nil)
		}); err != nil {
			t.Fatal(err)
		}
	}

	// First the oversized entry, then settlement overflow before cursor 3,
	// then a full page of three entries, and finally the remaining two.
	var after uint64
	for _, through := range []uint64{1, 2, 5, 7} {
		page := followPage(t, store, sessionID, after)
		if page.ThroughCursor != through || page.LastCursor != 7 {
			t.Fatalf("after %d: through %d, last %d", after, page.ThroughCursor, page.LastCursor)
		}
		assertEntries(t, page.Entries, batch[after:through]...)
		if through == 2 || through == 5 {
			if len(page.Settlements) != 1 || page.Settlements[0].GetCompletionCursor() != after+1 {
				t.Fatalf("after %d: settlements %v", after, page.Settlements)
			}
		} else if len(page.Settlements) != 0 {
			t.Fatalf("unexpected settlements after %d: %v", after, page.Settlements)
		}
		after = page.ThroughCursor
	}
	frames := store.ContextFrames(batch, nil)
	if len(frames) != 3 {
		t.Fatalf("got %d context frames, want 3", len(frames))
	}
	assertEntries(t, frames[0].GetEntries(), batch[0])
	assertEntries(t, frames[1].GetEntries(), batch[1:4]...)
	assertEntries(t, frames[2].GetEntries(), batch[4:]...)
}

func TestFollowFilterDoesNotDecodeOtherKinds(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
	sessionID := opened(t, store)
	native := nativeEntry(2, "selected")
	appendEntries(t, store, sessionID, entry(1), native, entry(3))
	// Nonmatching payloads must stay in the database; an invalid one makes accidental decoding
	// fail instead of merely returning an extra entry the caller could filter afterward.
	if _, err := db.Exec("UPDATE session_event SET payload = $2 WHERE session_id = $1 AND cursor <> 2", sessionID, []byte{0xff}); err != nil {
		t.Fatal(err)
	}
	page := followPage(t, store, sessionID, 0, historypb.EventKind_EVENT_KIND_NATIVE)
	assertEntries(t, page.Entries, native)
	if page.ThroughCursor != 3 {
		t.Fatalf("through %d, want filtered tail 3", page.ThroughCursor)
	}
}

func TestFollowMetadataReplaysLateCorrectionsWithBoundedPagination(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entries(1, 10)...)
	page := followPage(t, store, sessionID, 0)
	if page.ThroughCursor != 10 {
		t.Fatalf("through %d", page.ThroughCursor)
	}
	wantRemovals := func(position, through uint64, wantPosition uint64, want ...*historypb.CursorRange) {
		t.Helper()
		removed, err := store.ReadFollowRemoved(t.Context(), sessionID, position, through)
		if err != nil || removed.Position != wantPosition ||
			!proto.Equal(&historypb.ReadSessionEventsResponse{Removed: removed.Ranges}, &historypb.ReadSessionEventsResponse{Removed: want}) {
			t.Fatalf("removals after position %d through %d: %+v, error %v; want %v at position %d", position, through, removed, err, want, wantPosition)
		}
	}
	wantRemovals(0, 10, 0)
	removeEntries(t, db, sessionID, 2, 3, 8)
	wantRemovals(0, page.ThroughCursor, 2, &historypb.CursorRange{First: 2, Last: 3}, &historypb.CursorRange{First: 8, Last: 8})
	wantRemovals(2, page.ThroughCursor, 2)
	// A removal past the follower's cursor waits for it, and so does every later removal.
	wantRemovals(0, 5, 1, &historypb.CursorRange{First: 2, Last: 3})
	// A later cleanup below the earlier removals gets the next position, so it is found past them.
	removeEntries(t, db, sessionID, 1)
	wantRemovals(2, page.ThroughCursor, 3, &historypb.CursorRange{First: 1, Last: 1})
	settlements := []*historypb.SettledDeltas{
		{ItemId: "first", CompletionCursor: 6, Ranges: []*historypb.CursorRange{{First: 4, Last: 5}}},
		{ItemId: "second", CompletionCursor: 10, Ranges: []*historypb.CursorRange{{First: 7, Last: 7}}},
	}
	for _, settlement := range settlements {
		if err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			return recordSettlement(t.Context(), blockReadLimits{}, tx, sessionID, settlement, nil)
		}); err != nil {
			t.Fatal(err)
		}
	}
	page = followPage(t, store, sessionID, 0)
	if len(page.Settlements) != 2 || !proto.Equal(page.Settlements[0], settlements[0]) || !proto.Equal(page.Settlements[1], settlements[1]) {
		t.Fatalf("follow settlements %v, want %v", page.Settlements, settlements)
	}
	page, err := store.ReadFollowEntries(t.Context(), sessionID, 6, nil, true, nil)
	if err != nil || len(page.Settlements) != 1 || !proto.Equal(page.Settlements[0], settlements[1]) {
		t.Fatalf("settlements after completion 6: %v, error %v", page.Settlements, err)
	}
	page, err = store.ReadFollowEntries(t.Context(), sessionID, 10, nil, true, nil)
	if err != nil || len(page.Settlements) != 0 {
		t.Fatalf("settlements at or before the resume cursor: %v, error %v", page.Settlements, err)
	}
	page, err = store.ReadFollowEntries(t.Context(), sessionID, 0, nil, false, nil)
	if err != nil || len(page.Settlements) != 0 {
		t.Fatalf("excluded settlements: %v, error %v", page.Settlements, err)
	}
}

func TestFollowPageBoundsSettlementsWhenKindsFilterOutCompletions(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entries(1, testFollowSettlements+1)...)
	for cursor := uint64(1); cursor <= testFollowSettlements+1; cursor++ {
		settled := &historypb.SettledDeltas{CompletionCursor: cursor}
		if err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			return recordSettlement(t.Context(), blockReadLimits{}, tx, sessionID, settled, nil)
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.ReadFollowEntries(t.Context(), sessionID, 0, []historypb.EventKind{historypb.EventKind_EVENT_KIND_TEXT_DELTA}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 0 || len(page.Settlements) != testFollowSettlements || page.ThroughCursor != testFollowSettlements {
		t.Fatalf("bounded page: entries %d, settlements %d, through %d", len(page.Entries), len(page.Settlements), page.ThroughCursor)
	}
	page, err = store.ReadFollowEntries(t.Context(), sessionID, page.ThroughCursor, []historypb.EventKind{historypb.EventKind_EVENT_KIND_TEXT_DELTA}, true, nil)
	if err != nil || len(page.Entries) != 0 || len(page.Settlements) != 1 || page.ThroughCursor != testFollowSettlements+1 {
		t.Fatalf("remaining page: entries %d, settlements %d, through %d, error %v", len(page.Entries), len(page.Settlements), page.ThroughCursor, err)
	}
}

func TestFollowedContextSendsEntriesAfterHeldCursorsWhole(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	journal := []*eventlogpb.EventEntry{
		reasoningStarted(1, "reasoning-item"), textDelta(2, "reasoning-item", "éa"), textDelta(3, "reasoning-item", "éb"),
		itemStarted(4, "unheld-item"), textDelta(5, "unheld-item", "éc"), nativeEntry(6, compressible),
		textDelta(7, "reasoning-item", "éd"),
	}
	appendEntries(t, store, sessionID, journal...)
	cutText := []*historypb.BodyBudget{{Field: historypb.BodyField_BODY_FIELD_TEXT}}
	view := NewFollowView(&historypb.ViewFilter{Bodies: cutText, FollowItems: []*historypb.FollowedItem{
		{ItemId: "reasoning-item", HeldThroughCursor: 2}, {ItemId: "unheld-item"},
	}}, 7, false)
	for _, test := range []struct {
		name  string
		kinds []historypb.EventKind
		want  []uint64
	}{
		{"every kind", nil, []uint64{3, 7}},
		{"no item kinds", []historypb.EventKind{historypb.EventKind_EVENT_KIND_NATIVE}, nil},
	} {
		page, err := store.ReadFollowContext(t.Context(), sessionID, test.kinds, view, 0, 7)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if got := cursors(&historypb.ReadSessionEventsResponse{Entries: page.Entries}); !slices.Equal(got, test.want) || page.ThroughCursor != 7 {
			t.Errorf("%s: %v through %d, want %v through 7", test.name, got, page.ThroughCursor, test.want)
		}
		if len(page.Entries) > 0 && page.Entries[0].GetEvent().GetTextDelta().GetText() != "éb" {
			t.Errorf("%s: held-back delta %v came cut", test.name, page.Entries[0])
		}
	}

	// A context longer than a frame comes in pages.
	start := uint64(len(journal))
	for cursor := start + 1; cursor <= start+testFollowEntries+1; cursor++ {
		appendEntries(t, store, sessionID, textDelta(cursor, "reasoning-item", "é"))
	}
	start += testFollowEntries + 1
	view = NewFollowView(&historypb.ViewFilter{FollowItems: []*historypb.FollowedItem{{ItemId: "reasoning-item", HeldThroughCursor: 7}}}, start, false)
	var paged []uint64
	for after := uint64(0); after < start; {
		page, err := store.ReadFollowContext(t.Context(), sessionID, nil, view, after, start)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Entries) > testFollowEntries {
			t.Fatalf("context page holds %d entries", len(page.Entries))
		}
		paged = append(paged, cursors(&historypb.ReadSessionEventsResponse{Entries: page.Entries})...)
		after = page.ThroughCursor
	}
	if len(paged) != testFollowEntries+1 || paged[0] != 8 || paged[len(paged)-1] != start {
		t.Errorf("paged context %v", paged)
	}
}
