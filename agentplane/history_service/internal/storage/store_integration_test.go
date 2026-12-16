package storage

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/httpbody"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var testWriter = ServiceAccountWriter{Namespace: "testing", Name: "worker", UID: "test-worker-account-uid"}

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	return db
}

func testStore(t *testing.T) *Store { return NewStore(testDB(t), Options{}) }

func entryFrom(source string, cursor uint64, resumed bool) *eventlogpb.EventEntry {
	return &eventlogpb.EventEntry{
		Cursor: cursor,
		Origin: &eventlogpb.EventOrigin{SourceId: source, Sequence: cursor},
		Event:  &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{Resumed: resumed}}},
	}
}

func entry(cursor uint64) *eventlogpb.EventEntry { return entryFrom("source", cursor, false) }

func nativeEntry(cursor uint64, line string) *eventlogpb.EventEntry {
	native := entry(cursor)
	native.Event.Observation = &eventpb.Event_Native{Native: &eventpb.Native{Line: line}}
	return native
}

func entries(first, last uint64) []*eventlogpb.EventEntry {
	var result []*eventlogpb.EventEntry
	for cursor := first; cursor <= last; cursor++ {
		result = append(result, entry(cursor))
	}
	return result
}

func opened(t *testing.T, store *Store) uuid.UUID {
	t.Helper()
	sessionID := uuid.New()
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); err != nil {
		t.Fatal(err)
	}
	return sessionID
}

func appendEntries(t *testing.T, store *Store, sessionID uuid.UUID, batch ...*eventlogpb.EventEntry) uint64 {
	t.Helper()
	last, err := store.Append(t.Context(), sessionID, batch)
	if err != nil {
		t.Fatal(err)
	}
	return last
}

func readPage(t *testing.T, store *Store, sessionID uuid.UUID, after uint64, limit int) *historypb.ReadSessionEventsResponse {
	t.Helper()
	page, err := store.ReadPage(t.Context(), sessionID, after, limit)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func observationPage(t *testing.T, store *Store, sessionID uuid.UUID, before, after *uint64, limit int) *historypb.ReadSessionObservationsResponse {
	t.Helper()
	page, err := store.ReadObservations(t.Context(), sessionID, before, after, limit)
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func pointer(cursor uint64) *uint64 { return &cursor }

func assertEntries(t *testing.T, got []*eventlogpb.EventEntry, want ...*eventlogpb.EventEntry) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d entries %v, want %d", len(got), got, len(want))
	}
	for i := range want {
		if !proto.Equal(got[i], want[i]) {
			t.Fatalf("entry %d: got %v, want %v", i, got[i], want[i])
		}
	}
}

func assertError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got error %v, want %v", err, want)
	}
}

func assertFeedState(t *testing.T, store *Store, sessionID uuid.UUID, want *historypb.SessionFeedState) {
	t.Helper()
	got := readPage(t, store, sessionID, 0, 1).FeedState
	if !proto.Equal(got, want) {
		t.Fatalf("feed state: got %v, want %v", got, want)
	}
}

func cursors(page *historypb.ReadSessionEventsResponse) []uint64 {
	var result []uint64
	for _, entry := range page.Entries {
		result = append(result, entry.Cursor)
	}
	return result
}

func stoppedAt(sessionID uuid.UUID, cursor uint64) *historypb.SessionFeedState {
	return &historypb.SessionFeedState{Attached: &sessionpb.Attached{
		SessionId: sessionID.String(), LastCursor: cursor, HarnessState: sessionpb.HarnessState_HARNESS_STATE_STOPPED,
	}}
}

// removeEntries leaves the Session's stored history as a cleanup migration does: the entries deleted,
// their cursors removed.
func removeEntries(t *testing.T, db *sql.DB, sessionID uuid.UUID, removed ...uint64) {
	t.Helper()
	slices.Sort(removed)
	for i, cursor := range removed {
		if _, err := db.Exec("DELETE FROM session_event WHERE session_id = $1 AND cursor = $2", sessionID, cursor); err != nil {
			t.Fatal(err)
		}
		if i > 0 && removed[i-1]+1 == cursor {
			continue
		}
		last := cursor
		for _, next := range removed[i+1:] {
			if next != last+1 {
				break
			}
			last = next
		}
		if _, err := db.Exec("INSERT INTO session_event_removed_range (session_id, first_cursor, last_cursor) VALUES ($1, $2, $3)",
			sessionID, cursor, last); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAppendReplaysDuplicatesAndReadsPages(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := opened(t, store)
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); err != nil {
		t.Fatal(err)
	}
	resumed := entryFrom("source", 2, true)
	native := nativeEntry(3, "frame with a NUL\x00 and provider bytes")
	if last := appendEntries(t, store, sessionID, entry(1), resumed); last != 2 {
		t.Fatalf("last cursor %d", last)
	}
	// A second replica replays the prefix and extends it.
	if last := appendEntries(t, NewStore(db, Options{}), sessionID, entry(1), resumed, native); last != 3 {
		t.Fatalf("last cursor %d", last)
	}
	page := readPage(t, NewStore(db, Options{}), sessionID, 1, 2)
	if page.LastCursor != 3 {
		t.Fatalf("last cursor %d", page.LastCursor)
	}
	assertEntries(t, page.Entries, resumed, native)
	page = readPage(t, NewStore(db, Options{}), sessionID, 3, 128)
	if page.LastCursor != 3 {
		t.Fatalf("last cursor %d", page.LastCursor)
	}
	assertEntries(t, page.Entries)
	_, err := store.ReadPage(t.Context(), sessionID, 4, 128)
	assertError(t, err, ErrInvalidArgument)
}

func TestBadBatchRollsBackAndConflictingDuplicateIsRejected(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	_, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{entry(1), entry(3)})
	assertError(t, err, ErrConflict)
	assertEntries(t, readPage(t, store, sessionID, 0, 128).Entries)
	if last := appendEntries(t, store, sessionID, entry(1), entry(2)); last != 2 {
		t.Fatalf("last cursor %d", last)
	}
	for _, bad := range [][]*eventlogpb.EventEntry{{entryFrom("source", 2, true)}, {entryFrom("other", 3, false)}, {entry(4)}} {
		_, err := store.Append(t.Context(), sessionID, bad)
		assertError(t, err, ErrConflict)
	}
	assertEntries(t, readPage(t, store, sessionID, 0, 128).Entries, entry(1), entry(2))
	_, err = store.Append(t.Context(), uuid.New(), []*eventlogpb.EventEntry{entry(1)})
	assertError(t, err, ErrNotFound)
}

func TestAppendStoresObservationFieldNumbers(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := opened(t, store)
	batch := []*eventlogpb.EventEntry{entry(1), nativeEntry(2, "test-frame"), entry(3)}
	batch[2].Event = nil
	appendEntries(t, store, sessionID, batch...)
	// The numbers are the Event's wire fields, independent of observation names.
	for cursor, want := range []int{4, 20, 0} {
		var kind int
		if err := db.QueryRowContext(t.Context(), "SELECT kind FROM session_event WHERE session_id = $1 AND cursor = $2", sessionID, cursor+1).Scan(&kind); err != nil {
			t.Fatal(err)
		}
		if kind != want {
			t.Errorf("cursor %d kind = %d, want %d", cursor+1, kind, want)
		}
	}
}

func TestTwoReplicaWritersSerializeOnTheHistoryRow(t *testing.T) {
	db := testDB(t)
	left, right := NewStore(db, Options{}), NewStore(db, Options{})
	sessionID := opened(t, left)
	var wg sync.WaitGroup
	results := make([]uint64, 2)
	errs := make([]error, 2)
	for i, store := range []*Store{left, right} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{entry(1), entry(2)})
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil || results[0] != 2 || results[1] != 2 {
		t.Fatalf("results %v, errors %v", results, errs)
	}
	assertEntries(t, readPage(t, right, sessionID, 0, 128).Entries, entry(1), entry(2))
}

func TestASessionBindsToItsFirstWriter(t *testing.T) {
	store := testStore(t)
	sessionID := uuid.New()
	for range 2 {
		if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); err != nil {
			t.Fatal(err)
		}
	}
	recreated := testWriter
	recreated.UID = "test-recreated-uid"
	_, err := store.BindWriter(t.Context(), sessionID, recreated, "")
	assertError(t, err, ErrWriterMismatch)
}

func TestASessionBindsToItsFirstSandboxUID(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := uuid.New()
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "sandbox-uid-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "sandbox-uid-first"); err != nil {
		t.Fatalf("same Sandbox reconnect: %v", err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "sandbox-uid-replacement"); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("same-name replacement: %v, want ErrEnvironmentMismatch", err)
	}
	var got string
	if err := db.QueryRowContext(t.Context(), `SELECT environment_uid FROM session_history WHERE id = $1`, sessionID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "sandbox-uid-first" {
		t.Fatalf("recorded Sandbox UID = %q, want the original UID", got)
	}
}

func TestAReconnectedWriterFillsAnUnknownSandboxUIDOnce(t *testing.T) {
	store := testStore(t)
	sessionID := uuid.New()
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "sandbox-uid-first"); err != nil {
		t.Fatalf("fill unknown UID: %v", err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "sandbox-uid-replacement"); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("replacement after fill: %v, want ErrEnvironmentMismatch", err)
	}
}

func TestRecordedSessionsListInRecordingOrder(t *testing.T) {
	store := testStore(t)
	first, second := opened(t, store), opened(t, store)
	all, err := store.RecordedSessions(t.Context(), 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	index := func(sessionID uuid.UUID) int {
		return slices.IndexFunc(all, func(session RecordedSession) bool { return session.SessionID == sessionID })
	}
	i, j := index(first), index(second)
	if i < 0 || j < 0 || all[i].Position >= all[j].Position {
		t.Fatalf("sessions %v do not list %s before %s", all, first, second)
	}
	rest, err := store.RecordedSessions(t.Context(), all[i].Position, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(rest, func(session RecordedSession) bool { return session.SessionID == first }) || !slices.ContainsFunc(rest, func(session RecordedSession) bool { return session.SessionID == second }) {
		t.Fatalf("sessions after the first: %v", rest)
	}
	_, err = store.RecordedSessions(t.Context(), 0, 0)
	assertError(t, err, ErrInvalidArgument)
}

type notification struct{ channel, payload string }

// notifications counts each channel and payload notified while `operate` ran. A barrier notified after
// `operate` returns marks where its commits end in the notification queue, so counting needs no timing.
func notifications(t *testing.T, db *sql.DB, operate func()) map[notification]int {
	t.Helper()
	const barrier = "agentplane_test_barrier"
	listener := pq.NewListener(integrationDatabase.URL, time.Second, time.Minute, nil)
	defer listener.Close()
	for _, channel := range []string{ChannelHistory, ChannelSessions, barrier} {
		if err := listener.Listen(channel); err != nil {
			t.Fatal(err)
		}
	}
	operate()
	if _, err := db.Exec("SELECT pg_notify($1, '')", barrier); err != nil {
		t.Fatal(err)
	}
	counts := map[notification]int{}
	timeout := time.After(30 * time.Second)
	for {
		select {
		case received := <-listener.Notify:
			switch {
			case received == nil:
				t.Fatal("listener reconnected")
			case received.Channel == barrier:
				return counts
			default:
				counts[notification{channel: received.Channel, payload: received.Extra}]++
			}
		case <-timeout:
			t.Fatal("barrier notification never arrived")
		}
	}
}

func TestHistoryNotifiesAfterCommitAndNotAfterRollbackOrNoOp(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := uuid.New()
	// Followers subscribe by Session ID, so each notification names its Session.
	history := notification{channel: ChannelHistory, payload: sessionID.String()}
	sessions := notification{channel: ChannelSessions, payload: sessionID.String()}
	for _, step := range []struct {
		name    string
		operate func()
		want    map[notification]int
	}{
		{"binding a new Session", func() {
			if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); err != nil {
				t.Fatal(err)
			}
		}, map[notification]int{history: 1, sessions: 1}},
		{"binding it again", func() {
			if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); err != nil {
				t.Fatal(err)
			}
		}, map[notification]int{}},
		{"a rejected batch", func() {
			_, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{entry(1), entry(3)})
			assertError(t, err, ErrConflict)
		}, map[notification]int{}},
		{"appending", func() { appendEntries(t, store, sessionID, entry(1)) }, map[notification]int{history: 1}},
		{"replaying", func() { appendEntries(t, store, sessionID, entry(1)) }, map[notification]int{}},
		{"recording a snapshot", func() {
			if err := store.RecordFeedState(t.Context(), sessionID, stoppedAt(sessionID, 1)); err != nil {
				t.Fatal(err)
			}
		}, map[notification]int{history: 1}},
		{"recording it again", func() {
			if err := store.RecordFeedState(t.Context(), sessionID, stoppedAt(sessionID, 1)); err != nil {
				t.Fatal(err)
			}
		}, map[notification]int{}},
	} {
		if got := notifications(t, db, step.operate); !reflect.DeepEqual(got, step.want) {
			t.Errorf("%s notified %v, want %v", step.name, got, step.want)
		}
	}
}

func TestObservationPagesSeekTheRetainedPrefix(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	if page := observationPage(t, store, sessionID, nil, nil, 30); !proto.Equal(page, &historypb.ReadSessionObservationsResponse{}) {
		t.Fatalf("empty history: %v", page)
	}
	appendEntries(t, store, sessionID, entry(1), entry(2), nativeEntry(3, "retained\x00native"), entry(4), entry(5))
	started, native := historypb.EventKind_EVENT_KIND_HARNESS_STARTED, historypb.EventKind_EVENT_KIND_NATIVE
	for _, test := range []struct {
		name          string
		before, after *uint64
		limit         int
		want          []*historypb.SessionObservation
	}{
		{"tail", nil, nil, 2, []*historypb.SessionObservation{{Cursor: 4, Kind: started}, {Cursor: 5, Kind: started}}},
		{"before", pointer(4), nil, 2, []*historypb.SessionObservation{{Cursor: 2, Kind: started}, {Cursor: 3, Kind: native}}},
		{"after", nil, pointer(2), 2, []*historypb.SessionObservation{{Cursor: 3, Kind: native}, {Cursor: 4, Kind: started}}},
		{"before the first cursor", pointer(0), nil, 30, nil},
		{"after the last cursor", nil, pointer(9), 30, nil},
	} {
		want := &historypb.ReadSessionObservationsResponse{LastCursor: 5, Observations: test.want}
		if got := observationPage(t, store, sessionID, test.before, test.after, test.limit); !proto.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", test.name, got, want)
		}
	}
	_, err := store.ReadObservations(t.Context(), sessionID, pointer(3), pointer(1), 30)
	assertError(t, err, ErrInvalidArgument)
	_, err = store.ReadObservations(t.Context(), sessionID, nil, nil, 201)
	assertError(t, err, ErrInvalidArgument)
	_, err = store.ReadObservations(t.Context(), uuid.New(), nil, nil, 30)
	assertError(t, err, ErrNotFound)
}

func TestFeedSnapshotNeedsCoveredBoundHistoryAndCannotRegress(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := opened(t, store)
	if readPage(t, store, sessionID, 0, 128).FeedState != nil {
		t.Fatal("a fresh Session has a feed state")
	}
	feed := stoppedAt(sessionID, 1)
	assertError(t, store.RecordFeedState(t.Context(), sessionID, feed), ErrConflict)
	appendEntries(t, store, sessionID, entry(1))
	record := func(feed *historypb.SessionFeedState) {
		t.Helper()
		if err := store.RecordFeedState(t.Context(), sessionID, feed); err != nil {
			t.Fatal(err)
		}
	}
	record(feed)
	conflicting := proto.CloneOf(feed)
	conflicting.Attached.Spec = &sessionpb.SessionSpec{Cwd: "/another-workspace"}
	assertError(t, store.RecordFeedState(t.Context(), sessionID, conflicting), ErrConflict)

	feed.Attached.HarnessState = sessionpb.HarnessState_HARNESS_STATE_RUNNING
	record(feed)
	assertFeedState(t, NewStore(db, Options{}), sessionID, feed)

	// A stopped snapshot at the cursor of a running one belongs to the previous run.
	record(stoppedAt(sessionID, 1))
	assertFeedState(t, NewStore(db, Options{}), sessionID, feed)

	appendEntries(t, store, sessionID, entryFrom("source", 2, true))
	feed.Attached.LastCursor = 2
	record(feed)
	record(&historypb.SessionFeedState{Attached: &sessionpb.Attached{SessionId: sessionID.String(), LastCursor: 1}})
	page := readPage(t, store, sessionID, 2, 128)
	if page.LastCursor != 2 || len(page.Entries) != 0 || !proto.Equal(page.FeedState, feed) {
		t.Fatalf("page %v does not carry the newer snapshot", page)
	}

	feed.Attached.SessionId = "replacement-runner"
	assertError(t, store.RecordFeedState(t.Context(), sessionID, feed), ErrConflict)
}

func TestSealEndsCommittedHistoryAndIsSticky(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entry(1), entry(2))
	attachedAt := func(cursor uint64) *sessionpb.Attached {
		return &sessionpb.Attached{SessionId: sessionID.String(), LastCursor: cursor}
	}
	sealedAt := func(cursor uint64) *historypb.SessionFeedState {
		return &historypb.SessionFeedState{Attached: attachedAt(cursor), Sealed: &sessionpb.Sealed{Cursor: cursor}}
	}
	// A seal that stops short of the committed history is refused.
	assertError(t, store.RecordFeedState(t.Context(), sessionID, &historypb.SessionFeedState{
		Attached: attachedAt(1), Sealed: &sessionpb.Sealed{Cursor: 1},
	}), ErrConflict)
	if err := store.RecordFeedState(t.Context(), sessionID, sealedAt(2)); err != nil {
		t.Fatal(err)
	}
	direct := &historypb.SessionFeedState{Attached: attachedAt(2)}
	if err := store.RecordFeedState(t.Context(), sessionID, direct); err != nil {
		t.Fatal(err)
	}
	stored := readPage(t, store, sessionID, 0, 1).FeedState
	if !proto.Equal(stored.Attached, direct.Attached) || stored.Sealed.GetCursor() != 2 {
		t.Fatalf("a snapshot without a seal dropped it: %v", stored)
	}
	assertError(t, store.RecordFeedState(t.Context(), sessionID, &historypb.SessionFeedState{
		Attached: attachedAt(2), Sealed: &sessionpb.Sealed{Cursor: 3},
	}), ErrConflict)
}

func TestReopeningASealNeedsASnapshotThatReachesIt(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entry(1), entry(2))
	incarnation := "test-incarnation-1"
	sealed := &historypb.SessionFeedState{
		Attached: &sessionpb.Attached{SessionId: sessionID.String(), LastCursor: 2},
		Sealed:   &sessionpb.Sealed{Cursor: 2, IncarnationUid: &incarnation},
	}
	if err := store.RecordFeedState(t.Context(), sessionID, sealed); err != nil {
		t.Fatal(err)
	}
	_, err := store.ReopenSealed(t.Context(), sessionID, "test-incarnation-2", 1)
	assertError(t, err, ErrConflict)
	// The sealing incarnation itself cannot continue past its seal.
	checkpoint, err := store.ReopenSealed(t.Context(), sessionID, incarnation, 2)
	if err != nil || checkpoint.Seal == nil {
		t.Fatalf("checkpoint %v, error %v", checkpoint, err)
	}
	checkpoint, err = store.ReopenSealed(t.Context(), sessionID, "test-incarnation-2", 2)
	if err != nil || checkpoint.Seal != nil || checkpoint.Cursor != 2 {
		t.Fatalf("checkpoint %v, error %v", checkpoint, err)
	}
	if readPage(t, store, sessionID, 0, 1).FeedState.GetSealed() != nil {
		t.Fatal("the stored feed state keeps the seal")
	}
}

func TestObservationWindowAccountsForRemovedPrefix(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entries(1, 5)...)
	removeEntries(t, db, sessionID, 1, 2, 5)
	for _, tc := range []struct {
		name          string
		before, after *uint64
		limit         int
		want          [][2]uint64
	}{
		{"short tail", nil, nil, 3, [][2]uint64{{1, 2}, {5, 5}}},
		{"full tail", nil, nil, 2, [][2]uint64{{5, 5}}},
		{"only removed", pointer(3), nil, 3, [][2]uint64{{1, 2}}},
		{"before history", pointer(0), nil, 3, nil},
		{"past history", nil, pointer(math.MaxInt64), 3, nil},
	} {
		page := observationPage(t, store, sessionID, tc.before, tc.after, tc.limit)
		if !slices.Equal(rangeBounds(page.Settled), tc.want) {
			t.Errorf("%s: reported gaps %v, want %v", tc.name, page.Settled, tc.want)
		}
	}
}

func TestRemovedCursorsAreReportedWhereAPageReachesThem(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entries(1, 5)...)
	removeEntries(t, db, sessionID, 3, 5)
	for _, test := range []struct {
		after       uint64
		limit       int
		wantCursors []uint64
		wantRemoved [][2]uint64
	}{
		{0, 10, []uint64{1, 2, 4}, [][2]uint64{{3, 3}, {5, 5}}},
		{0, 2, []uint64{1, 2}, nil},
		{2, 1, []uint64{4}, [][2]uint64{{3, 3}}},
		{4, 1, nil, [][2]uint64{{5, 5}}},
		{5, 1, nil, nil},
	} {
		page := readPage(t, store, sessionID, test.after, test.limit)
		if !reflect.DeepEqual(cursors(page), test.wantCursors) || !slices.Equal(rangeBounds(page.Removed), test.wantRemoved) {
			t.Errorf("after %d limit %d: cursors %v removed %v, want %v and %v",
				test.after, test.limit, cursors(page), rangeBounds(page.Removed), test.wantCursors, test.wantRemoved)
		}
	}
	// A writer replaying its journal sends the removed entries again; they are no longer stored to compare.
	if last := appendEntries(t, store, sessionID, entries(1, 5)...); last != 5 {
		t.Fatalf("last cursor %d", last)
	}
	if got := cursors(readPage(t, store, sessionID, 0, 128)); !reflect.DeepEqual(got, []uint64{1, 2, 4}) {
		t.Fatalf("replay stored cursors %v", got)
	}
	started := historypb.EventKind_EVENT_KIND_HARNESS_STARTED
	retained := []*historypb.SessionObservation{{Cursor: 1, Kind: started}, {Cursor: 2, Kind: started}, {Cursor: 4, Kind: started}}
	removed := []*historypb.CursorRange{{First: 3, Last: 3}, {First: 5, Last: 5}}
	for _, test := range []struct {
		name  string
		after *uint64
		limit int
		want  *historypb.ReadSessionObservationsResponse
	}{
		{"all", pointer(0), 30, &historypb.ReadSessionObservationsResponse{LastCursor: 5, Observations: retained, Settled: removed}},
		{"first three", pointer(0), 3, &historypb.ReadSessionObservationsResponse{LastCursor: 5, Observations: retained, Settled: removed[:1]}},
		{"tail", nil, 2, &historypb.ReadSessionObservationsResponse{LastCursor: 5, Observations: retained[1:], Settled: removed}},
	} {
		if got := observationPage(t, store, sessionID, nil, test.after, test.limit); !proto.Equal(got, test.want) {
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
}

func settledRanges(page *historypb.ReadSessionEventsResponse) [][2]uint64 {
	var result [][2]uint64
	for _, settlement := range page.Settlements {
		result = append(result, rangeBounds(settlement.GetRanges())...)
	}
	return result
}

func TestSettlingStoreDropsMatchedChunksOnceTheirItemCompletes(t *testing.T) {
	store := NewStore(testDB(t), Options{SettleDeltas: true})
	sessionID := opened(t, store)
	// Cursors 1-2 start the item, 3-6 are two chunk pairs, 7-8 complete it; the completion arrives in a
	// later batch.
	span := textSpan("Hel", "lo").Entries
	if last := appendEntries(t, store, sessionID, span[:6]...); last != 6 {
		t.Fatalf("last cursor %d", last)
	}
	if got := cursors(readPage(t, store, sessionID, 0, 128)); !reflect.DeepEqual(got, []uint64{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("cursors before the completion %v", got)
	}
	pageFollow := followPage(t, store, sessionID, 0)
	if len(pageFollow.Settlements) != 0 {
		t.Fatalf("follow page reported a settlement before its completion committed: %v", pageFollow.Settlements)
	}
	if last := appendEntries(t, store, sessionID, span[6:]...); last != 8 {
		t.Fatalf("last cursor %d", last)
	}
	pageFollow = followPage(t, store, sessionID, 0)
	if len(pageFollow.Settlements) != 1 || pageFollow.Settlements[0].GetCompletionCursor() != 8 {
		t.Fatalf("follow page did not return the settlement with its completion: %v", pageFollow.Settlements)
	}
	page := readPage(t, store, sessionID, 0, 128)
	if got := cursors(page); !reflect.DeepEqual(got, []uint64{1, 2, 7, 8}) || !slices.Equal(settledRanges(page), [][2]uint64{{3, 6}}) ||
		page.Settlements[0].CompletionCursor != 8 {
		t.Fatalf("cursors %v, settled %v", got, settledRanges(page))
	}
	// A writer replaying the whole span, settled chunks included, is still an exact duplicate.
	if last := appendEntries(t, store, sessionID, span...); last != 8 {
		t.Fatalf("last cursor %d", last)
	}
	replay := append(append([]*eventlogpb.EventEntry{}, span[:6]...), entry(7))
	_, err := store.Append(t.Context(), sessionID, replay)
	assertError(t, err, ErrConflict)
	// A page whose window holds the gap or the completion reports the settlement.
	for after, want := range map[uint64][]uint64{2: {7}, 7: {8}} {
		page := readPage(t, store, sessionID, after, 1)
		if got := cursors(page); !reflect.DeepEqual(got, want) || !slices.Equal(settledRanges(page), [][2]uint64{{3, 6}}) {
			t.Errorf("after %d: cursors %v, settled %v", after, got, settledRanges(page))
		}
	}
	if got := settledRanges(readPage(t, store, sessionID, 0, 2)); got != nil {
		t.Fatalf("a page before the gap reports settlement %v", got)
	}
	native, started, completed := historypb.EventKind_EVENT_KIND_NATIVE, historypb.EventKind_EVENT_KIND_ITEM_STARTED, historypb.EventKind_EVENT_KIND_ITEM_COMPLETED
	retained := []*historypb.SessionObservation{
		{Cursor: 1, Kind: native}, {Cursor: 2, Kind: started}, {Cursor: 7, Kind: native}, {Cursor: 8, Kind: completed},
	}
	all := &historypb.ReadSessionObservationsResponse{
		LastCursor: 8, Observations: retained, Settled: []*historypb.CursorRange{{First: 3, Last: 6}},
	}
	if got := observationPage(t, store, sessionID, nil, pointer(0), 30); !proto.Equal(got, all) {
		t.Fatalf("observations %v, want %v", got, all)
	}
	tail := &historypb.ReadSessionObservationsResponse{LastCursor: 8, Observations: retained[2:]}
	if got := observationPage(t, store, sessionID, nil, nil, 2); !proto.Equal(got, tail) {
		t.Fatalf("tail observations %v, want %v", got, tail)
	}
	if got := observationPage(t, store, sessionID, nil, nil, 3).Settled; !slices.Equal(rangeBounds(got), [][2]uint64{{3, 6}}) {
		t.Fatalf("tail settled %v", got)
	}
}

func TestSettlingStoreRetainsStderrAndCompletionWhileDroppingReasoningDeltas(t *testing.T) {
	store := NewStore(testDB(t), Options{SettleDeltas: true})
	sessionID := opened(t, store)
	span := reasoningSpanWithStderr().Entries
	appendEntries(t, store, sessionID, span[:8]...)
	assertEntries(t, readPage(t, store, sessionID, 0, 128).Entries, span[:8]...)

	appendEntries(t, store, sessionID, span[8])
	page := readPage(t, store, sessionID, 0, 128)
	assertEntries(t, page.Entries, span[0], span[1], span[6], span[7], span[8])
	if got := settledRanges(page); !reflect.DeepEqual(got, [][2]uint64{{3, 6}}) {
		t.Fatalf("settled ranges %v", got)
	}
	// Replayed journal deltas must remain covered without duplicating the diagnostic.
	appendEntries(t, store, sessionID, span...)
	assertEntries(t, readPage(t, store, sessionID, 0, 128).Entries, page.Entries...)
}

func TestAnItemWithoutNativeFramesCompletesUnsettled(t *testing.T) {
	store := NewStore(testDB(t), Options{SettleDeltas: true})
	sessionID := opened(t, store)
	var batch []*eventlogpb.EventEntry
	for i, event := range []*eventpb.Event{
		{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "test-reply"}}},
		{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{ItemId: "test-reply", Text: "Hi"}}},
		{Observation: &eventpb.Event_ItemCompleted{ItemCompleted: &eventpb.ItemCompleted{
			ItemId: "test-reply", Outcome: &eventpb.ItemCompleted_Text{Text: "Hi"},
		}}},
	} {
		cursor := uint64(i + 1)
		batch = append(batch, &eventlogpb.EventEntry{Cursor: cursor, Origin: &eventlogpb.EventOrigin{SourceId: "source", Sequence: cursor}, Event: event})
	}
	if last := appendEntries(t, store, sessionID, batch...); last != 3 {
		t.Fatalf("last cursor %d", last)
	}
	if page := readPage(t, store, sessionID, 0, 128); len(page.Entries) != 3 || settledRanges(page) != nil {
		t.Fatalf("entries %d, settled %v", len(page.Entries), settledRanges(page))
	}
}

func TestDefaultStoreKeepsEveryEntry(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, textSpan("Hel", "lo").Entries...)
	if page := readPage(t, store, sessionID, 0, 128); len(page.Entries) != 8 || settledRanges(page) != nil {
		t.Fatalf("entries %d, settled %v", len(page.Entries), settledRanges(page))
	}
}

func TestReadSequencesRequiresAPositiveBatchAndNonzeroSequences(t *testing.T) {
	store := NewStore(nil, Options{})
	for _, batchSize := range []int{0, -1} {
		_, err := store.ReadSequences(t.Context(), uuid.New(), []uint64{1}, batchSize)
		assertError(t, err, ErrInvalidArgument)
	}
	for _, sequences := range [][]uint64{nil, {}, {0}} {
		_, err := store.ReadSequences(t.Context(), uuid.New(), sequences, 1)
		assertError(t, err, ErrInvalidArgument)
	}
}

var (
	testIdentityWriter  = IdentityWriter{Identity{Name: "test-agent", UID: "test-agent-uid"}}
	testIdentitySandbox = Environment{Name: "test-sandbox", UID: "test-sandbox-uid"}
)

func TestTransferRequiresExactSealAndRetainsHistory(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	id := uuid.New()
	owner := testIdentityWriter.Identity
	old := testIdentitySandbox
	next := Environment{Name: old.Name, UID: uuid.NewString()}
	if _, err := store.BindIdentityWriter(ctx, id, testIdentityWriter, old, &owner); err != nil {
		t.Fatal(err)
	}
	appendEntries(t, store, id, entry(1))
	incarnation := uuid.NewString()
	seal := &sessionpb.Sealed{Cursor: 1, IncarnationUid: &incarnation}
	assertError(t, store.TransferSealedNative(ctx, id, owner, old.UID, next, seal), ErrConflict)
	attached := &sessionpb.Attached{SessionId: id.String(), LastCursor: 1, Spec: &sessionpb.SessionSpec{
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
			EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: old.Name, Uid: old.UID}},
		}},
	}}
	if err := store.RecordFeedState(ctx, id, &historypb.SessionFeedState{Attached: attached, Sealed: seal}); err != nil {
		t.Fatal(err)
	}
	bad := proto.CloneOf(seal)
	bad.Cursor++
	assertError(t, store.TransferSealedNative(ctx, id, owner, old.UID, next, bad), ErrConflict)
	if err := store.TransferSealedNative(ctx, id, owner, old.UID, next, seal); err != nil {
		t.Fatal(err)
	}
	if err := store.TransferSealedNative(ctx, id, owner, old.UID, next, seal); err != nil {
		t.Fatalf("retry after lost transfer response: %v", err)
	}
	assertError(t, store.TransferSealedNative(ctx, id, owner, old.UID, next, bad), ErrConflict)
	_, err := store.BindIdentityWriter(ctx, id, testIdentityWriter, old, &owner)
	assertError(t, err, ErrEnvironmentMismatch)
	checkpoint, err := store.BindIdentityWriter(ctx, id, testIdentityWriter, next, &owner)
	if err != nil || checkpoint.Cursor != 1 || !proto.Equal(checkpoint.Seal, seal) {
		t.Fatalf("transferred checkpoint: %+v %v", checkpoint, err)
	}
}

func TestNativeStreamCannotWriteAfterHostChange(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	id := uuid.New()
	if _, err := store.BindIdentityWriter(ctx, id, testIdentityWriter, testIdentitySandbox, nil); err != nil {
		t.Fatal(err)
	}
	old := store.ForNativeStream(id, testIdentityWriter, testIdentitySandbox)
	if _, err := store.db.ExecContext(ctx, "UPDATE session_history SET environment_uid=$2 WHERE id=$1", id, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	_, err := old.Append(ctx, id, nil)
	assertError(t, err, ErrEnvironmentMismatch)
	_, err = old.ReopenSealed(ctx, id, uuid.NewString(), 0)
	assertError(t, err, ErrEnvironmentMismatch)
	assertError(t, old.RecordFeedState(ctx, id, nil), ErrEnvironmentMismatch)
}

func TestAnIdentityWriterBindsByIncarnationAndSandbox(t *testing.T) {
	store := testStore(t)
	sessionID := uuid.New()
	for range 2 {
		if _, err := store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentitySandbox, nil); err != nil {
			t.Fatal(err)
		}
	}
	successor := testIdentityWriter
	successor.UID = "test-successor-uid"
	_, err := store.BindIdentityWriter(t.Context(), sessionID, successor, testIdentitySandbox, nil)
	assertError(t, err, ErrWriterMismatch)
	// One Identity may run several Sandboxes; a Session stays with the one it began in.
	otherSandbox := testIdentitySandbox
	otherSandbox.Name, otherSandbox.UID = "test-other-sandbox", "test-other-sandbox-uid"
	_, err = store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, otherSandbox, nil)
	assertError(t, err, ErrEnvironmentMismatch)
	_, err = store.BindWriter(t.Context(), sessionID, testWriter, "")
	assertError(t, err, ErrWriterMismatch)

	accountSession := opened(t, store)
	_, err = store.BindIdentityWriter(t.Context(), accountSession, testIdentityWriter, testIdentitySandbox, nil)
	assertError(t, err, ErrWriterMismatch)
}

func TestAServiceWriterKeepsItsCertificateAndExecutionIdentitySeparate(t *testing.T) {
	store := testStore(t)
	db := store.db
	serviceWriter := ServiceWriter{SPIFFEID: "spiffe://agentplane/central-sampler"}
	identity := Identity{Name: "test-central-agent", UID: "test-central-agent-uid"}
	sessionID := uuid.New()
	for range 2 {
		if _, err := store.BindServiceWriter(t.Context(), sessionID, serviceWriter, testIdentitySandbox, &identity); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.BindServiceWriter(t.Context(), sessionID, serviceWriter, Environment{}, &identity); err != nil {
		t.Fatalf("reconnect without Sandbox provenance: %v", err)
	}
	replacementSandbox := testIdentitySandbox
	replacementSandbox.UID = "replacement-sandbox-uid"
	if _, err := store.BindServiceWriter(t.Context(), sessionID, serviceWriter, replacementSandbox, &identity); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("replacement Sandbox UID: %v, want ErrEnvironmentMismatch", err)
	}
	var serviceURI, identityName, identityUID string
	var accountUID, environmentName, environmentUID sql.NullString
	if err := db.QueryRowContext(t.Context(), `SELECT writer_service_uri, writer_uid, execution_identity_name, execution_identity_uid,
		environment_name, environment_uid FROM session_history WHERE id=$1`, sessionID).Scan(
		&serviceURI, &accountUID, &identityName, &identityUID, &environmentName, &environmentUID,
	); err != nil {
		t.Fatal(err)
	}
	if serviceURI != serviceWriter.SPIFFEID || accountUID.Valid || identityName != identity.Name || identityUID != identity.UID ||
		!environmentName.Valid || environmentName.String != testIdentitySandbox.Name ||
		!environmentUID.Valid || environmentUID.String != testIdentitySandbox.UID {
		t.Fatalf("writer=%q account=%v execution identity=%s/%s environment=%v/%v", serviceURI, accountUID,
			identityName, identityUID, environmentName, environmentUID)
	}

	listed := func(scope ReadScope) bool {
		t.Helper()
		sessions, err := store.WithReadScope(scope).RecordedSessions(t.Context(), 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(sessions, func(session RecordedSession) bool { return session.SessionID == sessionID })
	}
	if !listed(OwnedByIdentity(identity)) || listed(OwnedByIdentity(Identity{Name: identity.Name, UID: "successor"})) || listed(ReadScope{}) {
		t.Fatal("service writer provenance widened or replaced the Session's execution Identity scope")
	}

	otherService := ServiceWriter{SPIFFEID: "spiffe://agentplane/actions"}
	if _, err := store.BindServiceWriter(t.Context(), sessionID, otherService, testIdentitySandbox, &identity); !errors.Is(err, ErrWriterMismatch) {
		t.Fatalf("different service writer: %v", err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); !errors.Is(err, ErrWriterMismatch) {
		t.Fatalf("ServiceAccount replaced service writer: %v", err)
	}
}

func TestAServiceWriterMayBindWithoutSandboxProvenance(t *testing.T) {
	store := testStore(t)
	serviceWriter := ServiceWriter{SPIFFEID: "spiffe://agentplane/central-sampler"}
	sessionID := uuid.New()
	for range 2 {
		if _, err := store.BindServiceWriter(t.Context(), sessionID, serviceWriter, Environment{}, nil); err != nil {
			t.Fatal(err)
		}
	}
	var serviceURI string
	var environmentName, environmentUID sql.NullString
	if err := store.db.QueryRowContext(t.Context(), `SELECT writer_service_uri, environment_name, environment_uid
		FROM session_history WHERE id=$1`, sessionID).Scan(&serviceURI, &environmentName, &environmentUID); err != nil {
		t.Fatal(err)
	}
	if serviceURI != serviceWriter.SPIFFEID || environmentName.Valid || environmentUID.Valid {
		t.Fatalf("service writer=%q environment=%v/%v", serviceURI, environmentName, environmentUID)
	}
	if _, err := store.BindServiceWriter(t.Context(), uuid.New(), serviceWriter, Environment{UID: "test-environment-uid"}, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("environment UID without a name: %v", err)
	}
}

// A replica predating Identity writers reads an Identity-bound row as unbound; the schema refuses
// the ServiceAccount bind it would then write.
func TestAnIdentityBoundRowRefusesAnOlderReplicasServiceAccountBind(t *testing.T) {
	db := testDB(t)
	sessionID := uuid.New()
	if _, err := NewStore(db, Options{}).BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentitySandbox, nil); err != nil {
		t.Fatal(err)
	}
	postgres.RejectWrite(t, db, `UPDATE session_history SET writer_namespace = $2, writer_name = $3, writer_uid = $4
		WHERE id = $1`, sessionID, testWriter.Namespace, testWriter.Name, testWriter.UID)
}

func TestAnIdentityRunSessionReadsByItsExecutionIdentityIncarnation(t *testing.T) {
	store := testStore(t)
	sessionID := uuid.New()
	identity := testIdentityWriter.Identity
	if _, err := store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentitySandbox, &identity); err != nil {
		t.Fatal(err)
	}
	listed := func(scope ReadScope) bool {
		t.Helper()
		sessions, err := store.WithReadScope(scope).RecordedSessions(t.Context(), 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(sessions, func(session RecordedSession) bool { return session.SessionID == sessionID })
	}
	successor := Identity{Name: identity.Name, UID: "test-successor-uid"}
	if !listed(OwnedByIdentity(identity)) || listed(OwnedByIdentity(successor)) ||
		listed(OwnedByIdentity(Identity{Name: "test-other-agent", UID: identity.UID})) {
		t.Fatal("an Identity-run Session is read by exactly its execution Identity incarnation")
	}
	if listed(ReadScope{}) {
		t.Fatal("an empty scope read an Identity-run Session")
	}
	_, err := store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentitySandbox, &successor)
	assertError(t, err, ErrExecutionIdentityMismatch)

	// The execution Identity is fixed by the first push; a snapshot may omit it but not change it.
	if _, err := store.Append(t.Context(), sessionID, entries(1, 1)); err != nil {
		t.Fatal(err)
	}
	// A successor must not learn even the committed cursor of the prior Identity's Session.
	successorStore := store.WithReadScope(OwnedByIdentity(successor))
	_, err = successorStore.ReadSequences(t.Context(), sessionID, []uint64{1}, 1)
	assertError(t, err, ErrNotFound)
	_, err = successorStore.ReadObservations(t.Context(), sessionID, nil, nil, 1)
	assertError(t, err, ErrNotFound)
	_, err = successorStore.ReadFollowEntries(t.Context(), sessionID, 0, nil, true)
	assertError(t, err, ErrNotFound)
	attached := &sessionpb.Attached{SessionId: sessionID.String(), LastCursor: 1}
	if err := store.RecordFeedState(t.Context(), sessionID, &historypb.SessionFeedState{Attached: attached}); err != nil {
		t.Fatal(err)
	}
	attached.ExecutionIdentity = &identitypb.Identity{Name: successor.Name, Uid: successor.UID}
	err = store.RecordFeedState(t.Context(), sessionID, &historypb.SessionFeedState{Attached: attached})
	assertError(t, err, ErrExecutionIdentityMismatch)
}

func TestLegacyHistoryCannotAcquireAnIdentityFromALaterWriter(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{})
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entries(1, 1)...)
	if _, err := db.ExecContext(t.Context(), `UPDATE session_history SET execution_principal_namespace=$2,
		execution_principal_name=$3, execution_principal_uid=$4 WHERE id=$1`,
		sessionID, testWriter.Namespace, testWriter.Name, testWriter.UID); err != nil {
		t.Fatal(err)
	}
	identity := Identity{Name: testWriter.Name, UID: "new-identity-uid"}
	_, err := store.BindSamplerWriter(t.Context(), sessionID, testWriter, testIdentitySandbox, &identity)
	assertError(t, err, ErrExecutionIdentityMismatch)
	err = store.RecordFeedState(t.Context(), sessionID, &historypb.SessionFeedState{Attached: &sessionpb.Attached{
		SessionId: sessionID.String(), LastCursor: 1,
		ExecutionIdentity: &identitypb.Identity{Name: identity.Name, Uid: identity.UID},
	}})
	assertError(t, err, ErrExecutionIdentityMismatch)
	if page := readPage(t, store.WithReadScope(AllSessions()), sessionID, 0, 10); len(page.GetEntries()) != 1 {
		t.Fatalf("retained legacy entries = %v", page)
	}
	if _, err := store.WithReadScope(OwnedByIdentity(identity)).ReadPage(t.Context(), sessionID, 0, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a same-named Identity read legacy history: %v", err)
	}
	var namespace, name, uid string
	var identityName, identityUID sql.NullString
	if err := db.QueryRowContext(t.Context(), `SELECT execution_principal_namespace, execution_principal_name,
		execution_principal_uid, execution_identity_name, execution_identity_uid FROM session_history WHERE id=$1`, sessionID).
		Scan(&namespace, &name, &uid, &identityName, &identityUID); err != nil {
		t.Fatal(err)
	}
	if namespace != testWriter.Namespace || name != testWriter.Name || uid != testWriter.UID || identityName.Valid || identityUID.Valid {
		t.Fatalf("retained legacy ownership was rewritten: %s/%s/%s, %v/%v", namespace, name, uid, identityName, identityUID)
	}
}

const testSamplerSPIFFEID = "spiffe://agentplane/central-sampler"

func samplerHTTPBodyStore(t *testing.T, policy *HTTPBodyRetentionPolicy) (*Store, uuid.UUID, Identity) {
	t.Helper()
	store := NewStore(testDB(t), Options{HTTPBodyRetention: policy, SamplerServiceActor: testSamplerSPIFFEID})
	sessionID := uuid.New()
	identity := Identity{Name: "http-body-test", UID: uuid.NewString()}
	if _, err := store.BindServiceWriter(t.Context(), sessionID, ServiceWriter{SPIFFEID: testSamplerSPIFFEID}, Environment{}, &identity); err != nil {
		t.Fatal(err)
	}
	return store, sessionID, identity
}

func samplerHTTPBodyEntry(cursor uint64, payload []byte, withDigest bool, capturedAt time.Time) *eventlogpb.EventEntry {
	var digest []byte
	if withDigest {
		sum := sha256.Sum256(payload)
		digest = sum[:]
	}
	return &eventlogpb.EventEntry{
		Cursor: cursor,
		Origin: &eventlogpb.EventOrigin{SourceId: "sampler-http-body-journal", Sequence: cursor},
		Event: &eventpb.Event{
			At: timestamppb.New(capturedAt),
			Observation: &eventpb.Event_BoundaryRecord{BoundaryRecord: &eventpb.BoundaryRecord{
				Boundary: "provider_wire", Direction: "received", Payload: append([]byte(nil), payload...), HttpBodySha256: digest,
			}},
		},
	}
}

func storedHTTPBodyReference(t *testing.T, store *Store, sessionID uuid.UUID, cursor uint64) *eventlogpb.EventEntry {
	t.Helper()
	var encoded []byte
	if err := store.db.QueryRowContext(t.Context(), `SELECT payload FROM session_event WHERE session_id=$1 AND cursor=$2`, sessionID, cursor).
		Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	entry := &eventlogpb.EventEntry{}
	if err := proto.Unmarshal(encoded, entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func httpBodyCount(t *testing.T, store *Store, sessionID uuid.UUID) int {
	t.Helper()
	return postgres.Count(t, store.db, `SELECT count(*) FROM session_http_body WHERE session_id=$1`, sessionID)
}

func TestCentralSamplerHTTPBodiesRehydrateAndExpireWithoutChangingJournalReferences(t *testing.T) {
	policy, err := ParseHTTPBodyRetention("1h")
	if err != nil {
		t.Fatal(err)
	}
	store, sessionID, identity := samplerHTTPBodyStore(t, &policy)
	payload := []byte(`{"bytes":"` + strings.Repeat("YWFh", 512) + `"}`)
	original := samplerHTTPBodyEntry(1, payload, true, time.Now().UTC().Truncate(time.Millisecond))
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{original}); err != nil {
		t.Fatal(err)
	}
	reference := storedHTTPBodyReference(t, store, sessionID, 1)
	digest := sha256.Sum256(payload)
	if len(reference.GetEvent().GetBoundaryRecord().GetPayload()) != 0 ||
		!slices.Equal(reference.GetEvent().GetBoundaryRecord().GetHttpBodySha256(), digest[:]) {
		t.Fatalf("stored event is not a hash-only reference: %v", reference.GetEvent().GetBoundaryRecord())
	}
	if count := httpBodyCount(t, store, sessionID); count != 1 {
		t.Fatalf("retained HTTP bodies = %d, want 1", count)
	}
	var storedPayload []byte
	var format httpbody.Format
	var originalBytes int
	if err := store.db.QueryRowContext(t.Context(), `SELECT payload, payload_format, original_bytes FROM session_http_body WHERE session_id=$1 AND cursor=1`, sessionID).
		Scan(&storedPayload, &format, &originalBytes); err != nil {
		t.Fatal(err)
	}
	if format != httpbody.Zstd || bytes.Equal(storedPayload, payload) || len(storedPayload) >= len(payload) || originalBytes != len(payload) {
		t.Fatalf("stored HTTP body is not compressed with its original size: stored=%d original_bytes=%d input=%d", len(storedPayload), originalBytes, len(payload))
	}
	decoded, err := httpbody.Decode(storedPayload, format, originalBytes)
	if err != nil || !bytes.Equal(decoded, payload) {
		t.Fatalf("stored canonical JSON body did not decode exactly: err=%v", err)
	}

	reader := store.WithReadScope(OwnedByIdentity(identity))
	page := readPage(t, reader, sessionID, 0, 10)
	assertEntries(t, page.GetEntries(), original)
	follow, err := reader.ReadFollowEntries(t.Context(), sessionID, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	assertEntries(t, follow.Entries, original)
	sequences, err := reader.ReadSequences(t.Context(), sessionID, []uint64{1}, 1)
	if err != nil || len(sequences.Reads) != 1 || !proto.Equal(sequences.Reads[0].NextEntry, original) {
		t.Fatalf("sequence read = %+v, err=%v; want rehydrated entry", sequences, err)
	}
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{original}); err != nil {
		t.Fatalf("compressed body replay: %v", err)
	}
	var replayPayload []byte
	var replayFormat httpbody.Format
	var replayOriginalBytes int
	if err := store.db.QueryRowContext(t.Context(), `SELECT payload, payload_format, original_bytes FROM session_http_body WHERE session_id=$1 AND cursor=1`, sessionID).
		Scan(&replayPayload, &replayFormat, &replayOriginalBytes); err != nil {
		t.Fatal(err)
	}
	if replayFormat != format || !bytes.Equal(replayPayload, storedPayload) || replayOriginalBytes != originalBytes {
		t.Fatal("replay rewrote the compressed HTTP body")
	}
	if _, err := store.WithReadScope(OwnedByIdentity(Identity{Name: "other", UID: "other-uid"})).
		ReadPage(t.Context(), sessionID, 0, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unauthorized body read returned %v, want ErrNotFound", err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_http_body SET payload='bad' WHERE session_id=$1 AND cursor=1`, sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadPage(t.Context(), sessionID, 0, 10); err == nil {
		t.Fatal("read a malformed compressed HTTP body")
	}
	wrongPayload := bytes.Clone(payload)
	wrongPayload[len(`{"bytes":"`)] = 'x'
	wrongStoredPayload, err := httpbody.Encode(wrongPayload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_http_body SET payload=$3 WHERE session_id=$1 AND cursor=$2`, sessionID, 1, wrongStoredPayload); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.ReadPage(t.Context(), sessionID, 0, 10); err == nil {
		t.Fatal("read compressed HTTP body whose content disagrees with its journal digest")
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_http_body SET payload=$3 WHERE session_id=$1 AND cursor=$2`, sessionID, 1, storedPayload); err != nil {
		t.Fatal(err)
	}

	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_http_body
		SET captured_at=statement_timestamp()-interval '2 hours'
		WHERE session_id=$1 AND cursor=1`, sessionID); err != nil {
		t.Fatal(err)
	}
	assertExpired := func() {
		t.Helper()
		page := readPage(t, reader, sessionID, 0, 10)
		if got := page.GetEntries()[0].GetEvent().GetBoundaryRecord(); len(got.GetPayload()) != 0 ||
			!slices.Equal(got.GetHttpBodySha256(), digest[:]) {
			t.Fatalf("expired read = %v, want hash reference without body", got)
		}
	}
	assertExpired()
	expiredFollow, err := reader.ReadFollowEntries(t.Context(), sessionID, 0, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(expiredFollow.Entries) != 1 || len(expiredFollow.Entries[0].GetEvent().GetBoundaryRecord().GetPayload()) != 0 {
		t.Fatalf("follow read rehydrated expired body: %v", expiredFollow.Entries)
	}
	if sequences, err = reader.ReadSequences(t.Context(), sessionID, []uint64{1}, 1); err != nil ||
		len(sequences.Reads) != 1 || len(sequences.Reads[0].NextEntry.GetEvent().GetBoundaryRecord().GetPayload()) != 0 {
		t.Fatalf("expired sequence read = %+v, err=%v", sequences, err)
	}

	// A replay carrying the original bytes compares through its immutable digest but cannot recreate
	// an expired copy, either before or after bounded cleanup deletes the side row.
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{original}); err != nil {
		t.Fatalf("replay before body deletion: %v", err)
	}
	if count := httpBodyCount(t, store, sessionID); count != 1 {
		t.Fatalf("replay refreshed expired HTTP body, count=%d", count)
	}
	deleted, err := store.DeleteExpiredHTTPBodies(t.Context(), 1)
	if err != nil || deleted != 1 {
		t.Fatalf("expired body deletion = %d, err=%v; want one", deleted, err)
	}
	if count := postgres.Count(t, store.db, `SELECT count(*) FROM session_event WHERE session_id=$1`, sessionID); count != 1 {
		t.Fatalf("body cleanup changed ordinary journal rows: count=%d", count)
	}
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{original}); err != nil {
		t.Fatalf("replay after body deletion: %v", err)
	}
	if count := httpBodyCount(t, store, sessionID); count != 0 {
		t.Fatalf("replay resurrected deleted HTTP body, count=%d", count)
	}
	assertExpired()
	changed := proto.CloneOf(original)
	changed.GetEvent().GetBoundaryRecord().Payload = []byte(`{"different":true}`)
	changedDigest := sha256.Sum256(changed.GetEvent().GetBoundaryRecord().GetPayload())
	changed.GetEvent().GetBoundaryRecord().HttpBodySha256 = changedDigest[:]
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{changed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting HTTP replay = %v, want ErrConflict", err)
	}
}

func TestLegacyInlineSamplerReplayRemainsCompatibleAndDoesNotRewriteRows(t *testing.T) {
	store, sessionID, _ := samplerHTTPBodyStore(t, nil)
	payload := []byte(`{"legacy":"inline"}`)
	legacy := samplerHTTPBodyEntry(1, payload, false, time.Now().UTC())
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{legacy}); err != nil {
		t.Fatal(err)
	}
	digestBearing := samplerHTTPBodyEntry(1, payload, true, legacy.GetEvent().GetAt().AsTime())
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{digestBearing}); err != nil {
		t.Fatalf("old inline event did not compare against its digest-bearing replay: %v", err)
	}
	if stored := storedHTTPBodyReference(t, store, sessionID, 1); !proto.Equal(stored, legacy) {
		t.Fatalf("replay rewrote the old inline row: got %v, want %v", stored, legacy)
	}
	if count := httpBodyCount(t, store, sessionID); count != 0 {
		t.Fatalf("legacy replay created an HTTP body row: %d", count)
	}

	otherStore := NewStore(testDB(t), Options{SamplerServiceActor: testSamplerSPIFFEID})
	otherID := uuid.New()
	otherActor := ServiceWriter{SPIFFEID: "spiffe://agentplane/another-service"}
	if _, err := otherStore.BindServiceWriter(t.Context(), otherID, otherActor, Environment{}, nil); err != nil {
		t.Fatal(err)
	}
	otherLegacy := samplerHTTPBodyEntry(1, payload, false, time.Now().UTC())
	if _, err := otherStore.Append(t.Context(), otherID, []*eventlogpb.EventEntry{otherLegacy}); err != nil {
		t.Fatal(err)
	}
	if _, err := otherStore.Append(t.Context(), otherID, []*eventlogpb.EventEntry{samplerHTTPBodyEntry(1, payload, true, otherLegacy.GetEvent().GetAt().AsTime())}); !errors.Is(err, ErrConflict) {
		t.Fatalf("non-Sampler replay equivalence = %v, want ErrConflict", err)
	}
}

func TestRetentionNoneAndExpiredOnArrivalKeepOnlyTheDigestReference(t *testing.T) {
	none, err := ParseHTTPBodyRetention("none")
	if err != nil {
		t.Fatal(err)
	}
	store, sessionID, _ := samplerHTTPBodyStore(t, &none)
	payload := []byte(`{"body":"drop"}`)
	entry := samplerHTTPBodyEntry(1, payload, true, time.Now().UTC())
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{entry}); err != nil {
		t.Fatal(err)
	}
	ref := readPage(t, store, sessionID, 0, 10).GetEntries()[0].GetEvent().GetBoundaryRecord()
	if len(ref.GetPayload()) != 0 || !slices.Equal(ref.GetHttpBodySha256(), entry.GetEvent().GetBoundaryRecord().GetHttpBodySha256()) || httpBodyCount(t, store, sessionID) != 0 {
		t.Fatalf("none policy returned body %q, hash %x, side rows %d", ref.GetPayload(), ref.GetHttpBodySha256(), httpBodyCount(t, store, sessionID))
	}

	duration, err := ParseHTTPBodyRetention("1h")
	if err != nil {
		t.Fatal(err)
	}
	lateStore, lateID, _ := samplerHTTPBodyStore(t, &duration)
	late := samplerHTTPBodyEntry(1, payload, true, time.Now().Add(-2*time.Hour))
	if _, err := lateStore.Append(t.Context(), lateID, []*eventlogpb.EventEntry{late}); err != nil {
		t.Fatal(err)
	}
	if count := httpBodyCount(t, lateStore, lateID); count != 0 {
		t.Fatalf("expired-on-arrival body rows = %d, want 0", count)
	}
	lateRef := readPage(t, lateStore, lateID, 0, 10).GetEntries()[0].GetEvent().GetBoundaryRecord()
	if len(lateRef.GetPayload()) != 0 || len(lateRef.GetHttpBodySha256()) != sha256.Size {
		t.Fatalf("expired-on-arrival entry = %v", lateRef)
	}
}

func TestHTTPBodyCleanupDeletesBoundedExpiredBatchesOnly(t *testing.T) {
	policy, err := ParseHTTPBodyRetention("1h")
	if err != nil {
		t.Fatal(err)
	}
	store, sessionID, _ := samplerHTTPBodyStore(t, &policy)
	for cursor := uint64(1); cursor <= 2; cursor++ {
		entry := samplerHTTPBodyEntry(cursor, []byte(`{"cursor":1}`), true, time.Now().UTC())
		if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{entry}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_http_body
		SET captured_at=statement_timestamp()-interval '2 hours'
		WHERE session_id=$1`, sessionID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		deleted, err := store.DeleteExpiredHTTPBodies(t.Context(), 1)
		if err != nil || deleted != 1 {
			t.Fatalf("bounded cleanup deleted %d, err=%v; want one", deleted, err)
		}
		if count := postgres.Count(t, store.db, `SELECT count(*) FROM session_event WHERE session_id=$1`, sessionID); count != 2 {
			t.Fatalf("cleanup changed ordinary journal row count: %d", count)
		}
	}
	if count := httpBodyCount(t, store, sessionID); count != 0 {
		t.Fatalf("expired body rows remain after two batches: %d", count)
	}
}

func TestHTTPBodyDeadlineUsesCaptureTime(t *testing.T) {
	policy := HTTPBodyRetentionPolicy{Retain: true, ExpiresAfter: time.Hour}
	store, id, _ := samplerHTTPBodyStore(t, &policy)
	captured := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Millisecond)
	dated := samplerHTTPBodyEntry(1, []byte("dated"), false, captured)
	undated := samplerHTTPBodyEntry(2, []byte("undated"), false, captured)
	undated.Event.At = nil
	appendEntries(t, store, id, dated, undated)
	var deadline time.Time
	if err := store.db.QueryRowContext(t.Context(), "SELECT expires_at FROM session_http_body WHERE session_id=$1 AND cursor=1", id).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	if !deadline.Equal(captured.Add(time.Hour)) || httpBodyCount(t, store, id) != 1 {
		t.Fatalf("expected only the dated body with a capture-based deadline, got deadline=%s, rows=%d", deadline, httpBodyCount(t, store, id))
	}
}

func TestHTTPBodyFollowBudgetAndDigest(t *testing.T) {
	store, id, _ := samplerHTTPBodyStore(t, nil)
	body := make([]byte, FollowBytesLimit/2)
	first := samplerHTTPBodyEntry(1, body, true, time.Now())
	second := samplerHTTPBodyEntry(2, body, true, time.Now())
	appendEntries(t, store, id, first, second)
	// Model a pre-codec row: its bytes are raw and original_bytes was not present.
	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_http_body SET payload=$3, payload_format='identity', original_bytes=NULL WHERE session_id=$1 AND cursor=$2`, id, 1, body); err != nil {
		t.Fatal(err)
	}
	page := followPage(t, store, id, 0)
	if page.ThroughCursor != 1 || len(page.Entries) != 1 || !proto.Equal(page.Entries[0], first) {
		t.Fatalf("hydrated Follow budget returned %d entries through %d", len(page.Entries), page.ThroughCursor)
	}
	if _, err := store.db.ExecContext(t.Context(), "UPDATE session_http_body SET payload='bad' WHERE session_id=$1 AND cursor=2", id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadPage(t.Context(), id, 1, 1); err == nil {
		t.Fatal("read a body that disagrees with its journal digest")
	}
	fold, err := store.ReadFoldPage(t.Context(), id, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(fold.Entries) != 2 || len(fold.Entries[0].GetEvent().GetBoundaryRecord().GetPayload()) != 0 {
		t.Fatal("fold should read both references without loading diagnostic copies")
	}
}

func TestHTTPBodyRetentionAppliesToSurvivingCopies(t *testing.T) {
	ctx := t.Context()
	long := HTTPBodyRetentionPolicy{Retain: true, ExpiresAfter: 14 * 24 * time.Hour}
	short := HTTPBodyRetentionPolicy{Retain: true, ExpiresAfter: 7 * 24 * time.Hour}
	forever := HTTPBodyRetentionPolicy{Retain: true}
	none := HTTPBodyRetentionPolicy{}
	store, id, identity := samplerHTTPBodyStore(t, &long)
	captured := time.Now().Add(-10 * 24 * time.Hour)
	entry := samplerHTTPBodyEntry(1, []byte(`{"bytes":"YQ=="}`), true, captured)
	appendEntries(t, store, id, entry)

	// Reopen the same database as a separate read store for each configuration.
	check := func(policy *HTTPBodyRetentionPolicy, visible bool) {
		t.Helper()
		reader := NewStore(store.db, Options{HTTPBodyRetention: policy}).WithReadScope(OwnedByIdentity(identity))
		want := entry
		if !visible {
			want = proto.CloneOf(entry)
			want.GetEvent().GetBoundaryRecord().Payload = nil
		}
		assertEntries(t, readPage(t, reader, id, 0, 1).GetEntries(), want)
		assertEntries(t, followPage(t, reader, id, 0).Entries, want)
		result, err := reader.ReadSequences(ctx, id, []uint64{1}, 1)
		if err != nil || len(result.Reads) != 1 || !proto.Equal(result.Reads[0].NextEntry, want) {
			t.Fatalf("sequence visibility = %v, want visible=%v, err=%v", result, visible, err)
		}
	}
	check(&long, true)
	check(&short, false)
	check(&none, false)
	check(&forever, true)
	// A lengthened window must also override an already elapsed original
	// deadline, right up until a cleanup transaction actually removes the row.
	if _, err := store.db.ExecContext(ctx, `UPDATE session_http_body SET expires_at=captured_at + interval '1 day' WHERE session_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	check(nil, false)
	check(&long, true)
	for _, policy := range []*HTTPBodyRetentionPolicy{&forever, &long} {
		worker := NewStore(store.db, Options{HTTPBodyRetention: policy})
		if deleted, err := worker.DeleteExpiredHTTPBodies(ctx, 10); err != nil || deleted != 0 {
			t.Fatalf("extended policy removed a surviving copy: deleted=%d err=%v", deleted, err)
		}
	}
	worker := NewStore(store.db, Options{HTTPBodyRetention: &short})
	if deleted, err := worker.DeleteExpiredHTTPBodies(ctx, 10); err != nil || deleted != 1 {
		t.Fatalf("shortened policy deleted=%d err=%v", deleted, err)
	}
	appendEntries(t, store, id, entry)
	check(&forever, false)
}

func TestNoHTTPBodyRetentionClearsDetachedCopiesOnly(t *testing.T) {
	store, id, _ := samplerHTTPBodyStore(t, nil)
	inline := samplerHTTPBodyEntry(1, []byte("inline"), false, time.Now())
	detached := samplerHTTPBodyEntry(2, []byte("detached"), true, time.Now())
	appendEntries(t, store, id, inline, detached)
	worker := NewStore(store.db, Options{HTTPBodyRetention: &HTTPBodyRetentionPolicy{}})
	if deleted, err := worker.DeleteExpiredHTTPBodies(t.Context(), 1); err != nil || deleted != 1 {
		t.Fatalf("none deleted=%d err=%v", deleted, err)
	}
	if !proto.Equal(storedHTTPBodyReference(t, store, id, 1), inline) {
		t.Fatal("expiry changed legacy inline evidence")
	}
}
