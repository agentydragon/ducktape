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

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var testWriter = ServiceAccountWriter{Namespace: "testing", Name: "worker", UID: "test-worker-account-uid"}

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	return db
}

// The page budgets staging deploys.
const (
	testFollowEntries     = 128
	testFollowSettlements = 128
	testFollowBytes       = 1 << 20
)

var testFollowLimits = FollowLimits{Entries: testFollowEntries, Settlements: testFollowSettlements, MaxBytes: testFollowBytes}

func testStore(t *testing.T) *Store {
	return NewStore(testDB(t), Options{FollowLimits: testFollowLimits})
}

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

func toolOutput(cursor uint64, text string) *eventlogpb.EventEntry {
	entry := entry(cursor)
	entry.Event.Observation = &eventpb.Event_ToolOutputDelta{ToolOutputDelta: &eventpb.ToolOutputDelta{ItemId: "tool-item", Text: text}}
	return entry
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
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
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
	if last := appendEntries(t, NewStore(db, Options{FollowLimits: testFollowLimits}), sessionID, entry(1), resumed, native); last != 3 {
		t.Fatalf("last cursor %d", last)
	}
	page := readPage(t, NewStore(db, Options{FollowLimits: testFollowLimits}), sessionID, 1, 2)
	if page.LastCursor != 3 {
		t.Fatalf("last cursor %d", page.LastCursor)
	}
	assertEntries(t, page.Entries, resumed, native)
	page = readPage(t, NewStore(db, Options{FollowLimits: testFollowLimits}), sessionID, 3, 128)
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
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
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
	left, right := NewStore(db, Options{FollowLimits: testFollowLimits}), NewStore(db, Options{FollowLimits: testFollowLimits})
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

func TestASessionBindsToItsFirstEnvironmentUID(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
	sessionID := uuid.New()
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "environment-uid-first"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "environment-uid-first"); err != nil {
		t.Fatalf("same Environment reconnect: %v", err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "environment-uid-replacement"); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("same-name replacement: %v, want ErrEnvironmentMismatch", err)
	}
	var got string
	if err := db.QueryRowContext(t.Context(), `SELECT environment_uid FROM session_history WHERE id = $1`, sessionID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "environment-uid-first" {
		t.Fatalf("recorded Environment UID = %q, want the original UID", got)
	}
}

func TestAReconnectedWriterFillsAnUnknownEnvironmentUIDOnce(t *testing.T) {
	store := testStore(t)
	sessionID := uuid.New()
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "environment-uid-first"); err != nil {
		t.Fatalf("fill unknown UID: %v", err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, "environment-uid-replacement"); !errors.Is(err, ErrEnvironmentMismatch) {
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
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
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
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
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
	assertFeedState(t, NewStore(db, Options{FollowLimits: testFollowLimits}), sessionID, feed)

	// A stopped snapshot at the cursor of a running one belongs to the previous run.
	record(stoppedAt(sessionID, 1))
	assertFeedState(t, NewStore(db, Options{FollowLimits: testFollowLimits}), sessionID, feed)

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
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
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

func TestFilteredPageCountsMatchesAndReportsOnlyActualRemovals(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
	id := opened(t, store)
	appendEntries(t, store, id, entry(1), nativeEntry(2, "first"), entry(3), nativeEntry(4, "second"), entry(5))
	removeEntries(t, db, id, 3, 5)
	kinds := []historypb.EventKind{historypb.EventKind_EVENT_KIND_NATIVE}
	page, err := store.ReadPageKinds(t.Context(), id, 0, 1, kinds)
	if err != nil || !slices.Equal(cursors(page), []uint64{2}) || page.LastCursor != 5 || len(page.Removed) != 0 {
		t.Fatalf("first filtered page: %v, %v", page, err)
	}
	page, err = store.ReadPageKinds(t.Context(), id, 2, 2, kinds)
	if err != nil || !slices.Equal(cursors(page), []uint64{4}) || !slices.Equal(rangeBounds(page.Removed), [][2]uint64{{3, 3}, {5, 5}}) {
		t.Fatalf("short filtered page: %v, %v", page, err)
	}
}

func TestBeforeCursorReadsTheNewestEntriesBelowIt(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entry(1), entry(2), nativeEntry(3, "first"), entry(4), entry(5), nativeEntry(6, "second"))
	removeEntries(t, db, sessionID, 2, 5)
	native := []historypb.EventKind{historypb.EventKind_EVENT_KIND_NATIVE}
	for _, test := range []struct {
		before      uint64
		limit       int
		kinds       []historypb.EventKind
		wantCursors []uint64
		wantRemoved [][2]uint64
	}{
		{7, 2, nil, []uint64{4, 6}, [][2]uint64{{5, 5}}},
		{4, 10, nil, []uint64{1, 3}, [][2]uint64{{2, 2}}},
		{6, 1, nil, []uint64{4}, [][2]uint64{{5, 5}}},
		{1, 10, nil, nil, nil},
		// The window starts at the newest match, above the removed cursor.
		{7, 1, native, []uint64{6}, nil},
		{6, 10, native, []uint64{3}, [][2]uint64{{2, 2}, {5, 5}}},
	} {
		page, err := store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
			Select: &historypb.ReadSessionEventsRequest_BeforeCursor{BeforeCursor: test.before}, Limit: uint32(test.limit), Kinds: test.kinds,
		})
		if err != nil {
			t.Fatalf("before %d: %v", test.before, err)
		}
		if !reflect.DeepEqual(cursors(page), test.wantCursors) || !slices.Equal(rangeBounds(page.Removed), test.wantRemoved) || page.LastCursor != 6 {
			t.Errorf("before %d limit %d kinds %v: cursors %v removed %v last %d, want %v and %v",
				test.before, test.limit, test.kinds, cursors(page), rangeBounds(page.Removed), page.LastCursor, test.wantCursors, test.wantRemoved)
		}
	}
	for _, before := range []uint64{0, 8} {
		_, err := store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
			Select: &historypb.ReadSessionEventsRequest_BeforeCursor{BeforeCursor: before}, Limit: 1,
		})
		assertError(t, err, ErrInvalidArgument)
	}
}

func TestFoldCanPassAnEntryTooLargeForAnRPCPage(t *testing.T) {
	store := testStore(t)
	id := opened(t, store)
	appendEntries(t, store, id, nativeEntry(1, strings.Repeat("x", maxReadPageBytes+1)), entry(2))

	_, err := store.ReadSelectedPage(t.Context(), id, &historypb.ReadSessionEventsRequest{Limit: 2})
	assertError(t, err, ErrEntryTooLarge)
	page, err := store.ReadFoldPage(t.Context(), id, 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := cursors(page); !slices.Equal(got, []uint64{1, 2}) {
		t.Fatalf("fold cursors = %v, want [1 2]", got)
	}
}

func TestReadSelectedPageBoundsBytesInBothDirections(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	batch := make([]*eventlogpb.EventEntry, 0, 40)
	for cursor := uint64(1); cursor <= 40; cursor++ {
		if cursor%7 == 0 {
			batch = append(batch, toolOutput(cursor, strings.Repeat(string(rune('a'+cursor%20)), 600)))
			continue
		}
		batch = append(batch, entry(cursor))
	}
	appendEntries(t, store, sessionID, batch...)
	removeEntries(t, store.db, sessionID, 13, 14)
	const byteLimit = 800
	read := func(selectPage *historypb.ReadSessionEventsRequest) *historypb.ReadSessionEventsResponse {
		t.Helper()
		selectPage.Limit = 100
		selectPage.MaxBytes = byteLimit
		page, err := store.ReadSelectedPage(t.Context(), sessionID, selectPage)
		if err != nil {
			t.Fatal(err)
		}
		if size := pageEntryBytes(page.Entries); size > byteLimit {
			t.Fatalf("page entry size %d exceeds %d: %v", size, byteLimit, cursors(page))
		}
		return page
	}

	var forward []uint64
	after := uint64(0)
	for {
		page := read(&historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: after}})
		if page.NextAfterCursor == nil {
			forward = append(forward, cursors(page)...)
			break
		}
		forward = append(forward, cursors(page)...)
		after = *page.NextAfterCursor
	}
	want := make([]uint64, 0, 38)
	for cursor := uint64(1); cursor <= 40; cursor++ {
		if cursor != 13 && cursor != 14 {
			want = append(want, cursor)
		}
	}
	if !slices.Equal(forward, want) {
		t.Fatalf("forward pages lost or repeated cursors: %v", forward)
	}

	var reverse []uint64
	before := uint64(41)
	reversePages := 0
	for {
		page := read(&historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_BeforeCursor{BeforeCursor: before}})
		if len(page.Entries) == 0 {
			break
		}
		reversePages++
		cursorsOnPage := cursors(page)
		if !slices.IsSorted(cursorsOnPage) {
			t.Fatalf("reverse page entries are not in cursor order: %v", cursorsOnPage)
		}
		reverse = append(reverse, cursorsOnPage...)
		if page.NextBeforeCursor == nil {
			break
		}
		before = *page.NextBeforeCursor
	}
	slices.Sort(reverse)
	if reversePages < 2 || !slices.Equal(reverse, want) {
		t.Fatalf("reverse pages lost or repeated cursors: got %v, want %v", reverse, want)
	}

	_, err := store.ReadSelectedPage(t.Context(), sessionID, &historypb.ReadSessionEventsRequest{
		Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: 6}, Limit: 10, MaxBytes: 128,
	})
	assertError(t, err, ErrEntryTooLarge)
}

func TestRemovedCursorsAreReportedWhereAPageReachesThem(t *testing.T) {
	db := testDB(t)
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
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
		// The page holds the last stored entry, so it reaches the removed tail too.
		{2, 1, []uint64{4}, [][2]uint64{{3, 3}, {5, 5}}},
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
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, SettleDeltas: true})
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
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, SettleDeltas: true})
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
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, SettleDeltas: true})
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
	store := NewStore(nil, Options{FollowLimits: testFollowLimits})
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
	testIdentityWriter      = IdentityWriter{Identity{Name: "test-agent", UID: "test-agent-uid"}}
	testIdentityEnvironment = Environment{Name: "test-environment", UID: "test-environment-uid"}
)

func TestPlacedSuccessorReplaysBacklogAndFencesOpenStream(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	id := uuid.New()
	owner := testIdentityWriter.Identity
	old := testIdentityEnvironment
	next := Environment{Name: old.Name, UID: uuid.NewString()}
	a := store.ForPlacedStream(id, testIdentityWriter, old, 7)
	if _, err := a.BindIdentityWriter(ctx, id, testIdentityWriter, old, &owner); err != nil {
		t.Fatal(err)
	}
	original := entries(1, 501)
	for _, e := range original {
		e.Origin.PlacementGeneration = 7
	}
	original[500].Origin.PlacementGeneration = 8
	appendEntries(t, a, id, original[:480]...)
	b := store.ForPlacedStream(id, testIdentityWriter, next, 8)
	checkpoint, err := b.BindIdentityWriter(ctx, id, testIdentityWriter, next, &owner)
	if err != nil || checkpoint.Cursor != 480 {
		t.Fatalf("resume: %+v %v", checkpoint, err)
	}
	_, err = a.Append(ctx, id, original[480:481])
	assertError(t, err, ErrEnvironmentMismatch)
	_, err = a.BindIdentityWriter(ctx, id, testIdentityWriter, old, &owner)
	assertError(t, err, ErrEnvironmentMismatch)
	_, err = store.BindIdentityWriter(ctx, id, testIdentityWriter, next, &owner)
	assertError(t, err, ErrEnvironmentMismatch)
	appendEntries(t, b, id, original[480:]...)
	// The acknowledgement was lost. Replay both producer generations.
	appendEntries(t, b, id, original[480:]...)
	page := readPage(t, store, id, 480, 100)
	assertEntries(t, page.Entries, original[480:]...)
	if page.LastCursor != 501 {
		t.Fatalf("replay advanced cursor to %d", page.LastCursor)
	}
}

func TestFeedStateKeepsItsEnvironmentHostedPlacement(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	id := uuid.New()
	owner := testIdentityWriter.Identity
	old := testIdentityEnvironment
	if _, err := store.BindIdentityWriter(ctx, id, testIdentityWriter, old, &owner); err != nil {
		t.Fatal(err)
	}
	appendEntries(t, store, id, entry(1))
	incarnation := uuid.NewString()
	seal := &sessionpb.Sealed{Cursor: 1, IncarnationUid: &incarnation}
	attached := &sessionpb.Attached{SessionId: id.String(), LastCursor: 1, Spec: &sessionpb.SessionSpec{
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
			EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: old.UID},
		}},
	}}
	legacy := proto.CloneOf(attached)
	host := legacy.Spec.Placement.GetEnvironmentHosted()
	host.EnvironmentUid = ""
	target := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), old.Name)
	target = protowire.AppendString(protowire.AppendTag(target, 2, protowire.BytesType), old.UID)
	host.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), target))
	assertError(t, store.RecordFeedState(ctx, id, &historypb.SessionFeedState{Attached: legacy, Sealed: seal}), ErrConflict)
	different := proto.CloneOf(attached)
	different.Spec.Placement.GetEnvironmentHosted().EnvironmentUid = uuid.NewString()
	assertError(t, mergeFeedState(&historypb.SessionFeedState{Attached: different}, &historypb.SessionFeedState{Attached: attached}), ErrConflict)
	if err := store.RecordFeedState(ctx, id, &historypb.SessionFeedState{Attached: attached, Sealed: seal}); err != nil {
		t.Fatal(err)
	}
	page := readPage(t, store, id, 0, 1)
	if got := page.GetFeedState().GetAttached().GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironmentUid(); got != old.UID {
		t.Fatalf("historical page host = %q", got)
	}
}

func TestNativeStreamCannotWriteAfterHostChange(t *testing.T) {
	store := testStore(t)
	ctx := t.Context()
	id := uuid.New()
	if _, err := store.BindIdentityWriter(ctx, id, testIdentityWriter, testIdentityEnvironment, nil); err != nil {
		t.Fatal(err)
	}
	old := store.ForNativeStream(id, testIdentityWriter, testIdentityEnvironment)
	if _, err := store.db.ExecContext(ctx, "UPDATE session_history SET environment_uid=$2 WHERE id=$1", id, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	_, err := old.Append(ctx, id, nil)
	assertError(t, err, ErrEnvironmentMismatch)
	_, err = old.ReopenSealed(ctx, id, uuid.NewString(), 0)
	assertError(t, err, ErrEnvironmentMismatch)
	assertError(t, old.RecordFeedState(ctx, id, nil), ErrEnvironmentMismatch)
}

func TestAnIdentityWriterBindsByIncarnationAndEnvironment(t *testing.T) {
	store := testStore(t)
	sessionID := uuid.New()
	for range 2 {
		if _, err := store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentityEnvironment, nil); err != nil {
			t.Fatal(err)
		}
	}
	successor := testIdentityWriter
	successor.UID = "test-successor-uid"
	_, err := store.BindIdentityWriter(t.Context(), sessionID, successor, testIdentityEnvironment, nil)
	assertError(t, err, ErrWriterMismatch)
	// One Identity may run several Environments; a Session stays with the one it began in.
	otherEnvironment := testIdentityEnvironment
	otherEnvironment.Name, otherEnvironment.UID = "test-other-environment", "test-other-environment-uid"
	_, err = store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, otherEnvironment, nil)
	assertError(t, err, ErrEnvironmentMismatch)
	_, err = store.BindWriter(t.Context(), sessionID, testWriter, "")
	assertError(t, err, ErrWriterMismatch)

	accountSession := opened(t, store)
	_, err = store.BindIdentityWriter(t.Context(), accountSession, testIdentityWriter, testIdentityEnvironment, nil)
	assertError(t, err, ErrWriterMismatch)
}

func TestAServiceWriterKeepsItsCertificateAndExecutionIdentitySeparate(t *testing.T) {
	store := testStore(t)
	db := store.db
	serviceWriter := ServiceWriter{SPIFFEID: "spiffe://agentplane/central-sampler"}
	identity := Identity{Name: "test-central-agent", UID: "test-central-agent-uid"}
	sessionID := uuid.New()
	for range 2 {
		if _, err := store.BindServiceWriter(t.Context(), sessionID, serviceWriter, testIdentityEnvironment, &identity); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.BindServiceWriter(t.Context(), sessionID, serviceWriter, Environment{}, &identity); err != nil {
		t.Fatalf("reconnect without Environment provenance: %v", err)
	}
	replacementEnvironment := testIdentityEnvironment
	replacementEnvironment.UID = "replacement-environment-uid"
	if _, err := store.BindServiceWriter(t.Context(), sessionID, serviceWriter, replacementEnvironment, &identity); !errors.Is(err, ErrEnvironmentMismatch) {
		t.Fatalf("replacement Environment UID: %v, want ErrEnvironmentMismatch", err)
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
		!environmentName.Valid || environmentName.String != testIdentityEnvironment.Name ||
		!environmentUID.Valid || environmentUID.String != testIdentityEnvironment.UID {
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
	if _, err := store.BindServiceWriter(t.Context(), sessionID, otherService, testIdentityEnvironment, &identity); !errors.Is(err, ErrWriterMismatch) {
		t.Fatalf("different service writer: %v", err)
	}
	if _, err := store.BindWriter(t.Context(), sessionID, testWriter, ""); !errors.Is(err, ErrWriterMismatch) {
		t.Fatalf("ServiceAccount replaced service writer: %v", err)
	}
}

func TestAServiceWriterMayBindWithoutEnvironmentProvenance(t *testing.T) {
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
	if _, err := store.BindServiceWriter(t.Context(), uuid.New(), serviceWriter, Environment{UID: "test-environment-uid"}, nil); err != nil {
		t.Fatalf("environment UID without a name: %v", err)
	}
}

// A replica predating Identity writers reads an Identity-bound row as unbound; the schema refuses
// the ServiceAccount bind it would then write.
func TestAnIdentityBoundRowRefusesAnOlderReplicasServiceAccountBind(t *testing.T) {
	db := testDB(t)
	sessionID := uuid.New()
	if _, err := NewStore(db, Options{FollowLimits: testFollowLimits}).BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentityEnvironment, nil); err != nil {
		t.Fatal(err)
	}
	postgres.RejectWrite(t, db, `UPDATE session_history SET writer_namespace = $2, writer_name = $3, writer_uid = $4
		WHERE id = $1`, sessionID, testWriter.Namespace, testWriter.Name, testWriter.UID)
}

func TestAnIdentityRunSessionReadsByItsExecutionIdentityIncarnation(t *testing.T) {
	store := testStore(t)
	sessionID := uuid.New()
	identity := testIdentityWriter.Identity
	if _, err := store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentityEnvironment, &identity); err != nil {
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
		!listed(OwnedByIdentity(Identity{Name: "test-other-agent", UID: identity.UID})) || !listed(OwnedByIdentity(Identity{UID: identity.UID})) {
		t.Fatal("an Identity-run Session is read by exactly its execution Identity incarnation")
	}
	if listed(ReadScope{}) {
		t.Fatal("an empty scope read an Identity-run Session")
	}
	_, err := store.BindIdentityWriter(t.Context(), sessionID, testIdentityWriter, testIdentityEnvironment, &successor)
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
	_, err = successorStore.ReadFollowEntries(t.Context(), sessionID, 0, nil, true, nil)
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
	store := NewStore(db, Options{FollowLimits: testFollowLimits})
	sessionID := opened(t, store)
	appendEntries(t, store, sessionID, entries(1, 1)...)
	if _, err := db.ExecContext(t.Context(), `UPDATE session_history SET execution_principal_namespace=$2,
		execution_principal_name=$3, execution_principal_uid=$4 WHERE id=$1`,
		sessionID, testWriter.Namespace, testWriter.Name, testWriter.UID); err != nil {
		t.Fatal(err)
	}
	identity := Identity{Name: testWriter.Name, UID: "new-identity-uid"}
	_, err := store.BindSamplerWriter(t.Context(), sessionID, testWriter, testIdentityEnvironment, &identity)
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

func samplerHTTPBodyStore(t *testing.T) (*Store, uuid.UUID, Identity) {
	t.Helper()
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, SamplerServiceActor: testSamplerSPIFFEID})
	sessionID := uuid.New()
	identity := Identity{Name: "provider-body-test", UID: uuid.NewString()}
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

func storedEntry(t *testing.T, store *Store, sessionID uuid.UUID, cursor uint64) *eventlogpb.EventEntry {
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

func TestProviderHTTPBodyIsCanonicalizedAtIngressAndOnRead(t *testing.T) {
	ctx := t.Context()
	store, sessionID, _ := samplerHTTPBodyStore(t)
	payloads := [][]byte{
		bytes.Repeat([]byte{0, 0xff, 'x'}, 4096),
		bytes.Repeat([]byte{0xff, 0, 'y'}, 2048),
	}
	originals := []*eventlogpb.EventEntry{
		samplerHTTPBodyEntry(1, payloads[0], false, time.Now().UTC()),
		samplerHTTPBodyEntry(2, payloads[1], false, time.Now().UTC()),
	}
	wants := make([]*eventlogpb.EventEntry, len(originals))
	for i, original := range originals {
		wants[i] = proto.CloneOf(original)
		wants[i].GetEvent().GetBoundaryRecord().Payload = nil
		digest := sha256.Sum256(payloads[i])
		wants[i].GetEvent().GetBoundaryRecord().HttpBodySha256 = digest[:]
	}
	foldEntries := func() []*eventlogpb.EventEntry {
		t.Helper()
		fold, err := store.ReadFoldPage(ctx, sessionID, 0, 2)
		if err != nil {
			t.Fatal(err)
		}
		return fold.GetEntries()
	}

	appendEntries(t, store, sessionID, originals...)
	for cursor, want := range wants {
		if got := storedEntry(t, store, sessionID, uint64(cursor+1)); !proto.Equal(got, want) {
			t.Fatalf("stored event retained provider bytes at %d: got %v want %v", cursor+1, got.GetEvent().GetBoundaryRecord(), want.GetEvent().GetBoundaryRecord())
		}
	}
	assertEntries(t, readPage(t, store, sessionID, 0, 2).GetEntries(), wants...)
	assertEntries(t, foldEntries(), wants...)
	assertEntries(t, followPage(t, store, sessionID, 0).Entries, wants...)
	sequence, err := store.ReadSequences(ctx, sessionID, []uint64{1, 2}, 2)
	if err != nil || len(sequence.Reads) != 2 || !proto.Equal(sequence.Reads[0].NextEntry, wants[0]) || !proto.Equal(sequence.Reads[1].NextEntry, wants[1]) {
		t.Fatalf("sequence read = %v, want both digest references, err=%v", sequence, err)
	}

	// Simulate pre-canonicalization rows, including one packed block. Public
	// readers must redact both forms while internal journal verification keeps
	// the original bytes available for exact checks.
	for i, original := range originals {
		encodedOriginal, err := marshal(original)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx, `UPDATE session_event SET payload=$3 WHERE session_id=$1 AND cursor=$2`, sessionID, i+1, encodedOriginal); err != nil {
			t.Fatal(err)
		}
	}
	seedBlockFromRows(t, store.db, sessionID, []int64{2})
	assertEntries(t, readPage(t, store, sessionID, 0, 2).GetEntries(), wants...)
	assertEntries(t, foldEntries(), wants...)
	assertEntries(t, followPage(t, store, sessionID, 0).Entries, wants...)
	sequence, err = store.ReadSequences(ctx, sessionID, []uint64{1, 2}, 2)
	if err != nil || len(sequence.Reads) != 2 || !proto.Equal(sequence.Reads[0].NextEntry, wants[0]) || !proto.Equal(sequence.Reads[1].NextEntry, wants[1]) {
		t.Fatalf("historical inline rows escaped through sequence read: %v, err=%v", sequence, err)
	}

	// Replays from old producers may still include bytes; canonical comparison
	// preserves the cursor while changed content and mismatched hashes conflict.
	appendEntries(t, store, sessionID, originals...)
	appendEntries(t, store, sessionID, wants...)
	changed := proto.CloneOf(originals[0])
	changed.GetEvent().GetBoundaryRecord().Payload[0] = 1
	if _, err := store.Append(ctx, sessionID, []*eventlogpb.EventEntry{changed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed raw replay error = %v, want ErrConflict", err)
	}
	badDigest := proto.CloneOf(originals[1])
	badDigest.GetEvent().GetBoundaryRecord().HttpBodySha256 = bytes.Repeat([]byte{1}, sha256.Size)
	if _, err := store.Append(ctx, sessionID, []*eventlogpb.EventEntry{badDigest}); !errors.Is(err, ErrConflict) {
		t.Fatalf("mismatched digest error = %v, want ErrConflict", err)
	}
}
