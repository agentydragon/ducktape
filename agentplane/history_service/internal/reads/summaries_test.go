package reads

import (
	"errors"
	"slices"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// uniqueEnvironmentUID is an Environment UID no other test's Sessions have.
func uniqueEnvironmentUID(prefix string) string { return prefix + uuid.NewString()[:8] }

func idsOf(sessionIDs ...uuid.UUID) []string {
	ids := make([]string, len(sessionIDs))
	for index, sessionID := range sessionIDs {
		ids[index] = sessionID.String()
	}
	return ids
}

func batch(t *testing.T, f fixture, sessionIDs ...string) map[string]*historypb.SessionSummary {
	t.Helper()
	response, err := f.reader.BatchGetSessionSummaries(t.Context(), &historypb.BatchGetSessionSummariesRequest{SessionIds: sessionIDs})
	if err != nil {
		t.Fatal(err)
	}
	summaries := map[string]*historypb.SessionSummary{}
	for _, summary := range response.Summaries {
		summaries[summary.SessionId] = summary
	}
	return summaries
}

// startedAt is a harness start as the first entry of a Session, `after` the test origin.
func startedAt(after time.Duration) *eventlogpb.EventEntry {
	started := harnessStarted(1)
	started.Event.At = timestamppb.New(testOrigin.Add(after))
	return started
}

func TestASummaryReportsTheFoldBesideCommittedHistory(t *testing.T) {
	f := newFixture(t)
	environment := uniqueEnvironmentUID("folded-")
	folded := f.session(t, f.history, environment, startedAt(20*time.Minute))
	f.fold(t, folded)
	// Committed after the fold ran, so the fold lags it.
	lagging := f.session(t, f.history, uniqueEnvironmentUID("lagging-"), startedAt(30*time.Minute))

	summaries := batch(t, f, idsOf(folded, lagging)...)

	got := summaries[folded.String()]
	if got.GetProjectionEpoch() != testEpoch || got.FoldedThrough != 1 || got.CommittedCursor != 1 {
		t.Fatalf("folded summary = %v", got)
	}
	if !got.FirstEventAt.AsTime().Equal(testOrigin.Add(20 * time.Minute)) {
		t.Fatalf("first event at %v", got.FirstEventAt.AsTime())
	}
	if got.GetEnvironmentUid() != environment {
		t.Fatalf("environment UID = %q, want %q", got.GetEnvironmentUid(), environment)
	}
	lag := summaries[lagging.String()]
	if lag.ProjectionEpoch != nil || lag.FoldedThrough != 0 || lag.CommittedCursor != 1 || lag.FirstEventAt != nil {
		t.Fatalf("lagging summary = %v", lag)
	}
}

func TestSummaryFieldsComeFromTheirColumns(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session(t, f.history, uniqueEnvironmentUID("columns-"))
	firstExecutor, secondExecutor := uuid.New(), uuid.New()
	moment := func(seconds int) time.Time { return testOrigin.Add(time.Duration(seconds) * time.Second) }
	if _, err := f.db.Exec(`UPDATE session_history_summary SET first_event_at = $2, last_event_at = $3,
		last_model_activity_at = $4, idle_since = $5, last_turn_status = $6,
		executor_environment_uids = ARRAY[$7::uuid, $8::uuid] WHERE session_id = $1`,
		sessionID, moment(1), moment(2), moment(3), moment(4), int32(eventpb.TurnStatus_TURN_STATUS_COMPLETED), firstExecutor, secondExecutor); err != nil {
		t.Fatal(err)
	}

	got := batch(t, f, sessionID.String())[sessionID.String()]

	if want := idsOf(firstExecutor, secondExecutor); !slices.Equal(got.GetExecutorEnvironmentUids(), want) {
		t.Fatalf("executor Environment UIDs = %v, want %v", got.GetExecutorEnvironmentUids(), want)
	}

	times := []time.Time{got.FirstEventAt.AsTime(), got.LastEventAt.AsTime(), got.LastModelActivityAt.AsTime(), got.IdleSince.AsTime()}
	if want := []time.Time{moment(1), moment(2), moment(3), moment(4)}; !slices.EqualFunc(times, want, time.Time.Equal) {
		t.Fatalf("first, last, model activity, idle = %v, want %v", times, want)
	}
	if got.GetLastTurnStatus() != eventpb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("last turn status = %v", got.LastTurnStatus)
	}
}

func TestSummaryPreservesUnknownPlacementFields(t *testing.T) {
	f := newFixture(t)
	id := f.session(t, f.history, uniqueEnvironmentUID("legacy-"))
	central := &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: proto.String("uid")}
	central.ProtoReflect().SetUnknown([]byte{0xa0, 6, 7})
	attached, err := proto.Marshal(&sessionpb.Attached{Spec: &sessionpb.SessionSpec{
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: central}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE session_history_summary SET attached = $2 WHERE session_id = $1", id, attached); err != nil {
		t.Fatal(err)
	}
	summary := batch(t, f, id.String())[id.String()]
	if got := summary.GetAttached().GetSpec().GetPlacement().GetCentralSamplerV1(); !proto.Equal(got, central) {
		t.Fatalf("returned placement = %v", got)
	}
}

func TestTheFeedStatusFollowsHowTheStreamEnded(t *testing.T) {
	f := newFixture(t)
	attached, err := proto.Marshal(&sessionpb.Attached{LastCursor: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name       string
		attached   []byte
		ended      bool
		wantStatus historypb.FeedStatus
		wantCursor uint64
	}{
		{name: "no attachment yet", wantStatus: historypb.FeedStatus_FEED_STATUS_UNSPECIFIED},
		{name: "running", attached: attached, wantStatus: historypb.FeedStatus_FEED_STATUS_ACTIVE, wantCursor: 3},
		{name: "ended", attached: attached, ended: true, wantStatus: historypb.FeedStatus_FEED_STATUS_ENDED, wantCursor: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			sessionID := f.session(t, f.history, uniqueEnvironmentUID("feed-"))
			if _, err := f.db.Exec(`UPDATE session_history_summary SET attached = $2, ended = $3 WHERE session_id = $1`,
				sessionID, test.attached, test.ended); err != nil {
				t.Fatal(err)
			}

			got, err := f.reader.GetSessionSummary(t.Context(), &historypb.GetSessionSummaryRequest{SessionId: sessionID.String()})
			if err != nil {
				t.Fatal(err)
			}

			if got.FeedStatus != test.wantStatus || got.FeedError != nil {
				t.Fatalf("feed status %v error %v, want %v", got.FeedStatus, got.FeedError, test.wantStatus)
			}
			if (got.Attached != nil) != (test.wantCursor != 0) || got.Attached.GetLastCursor() != test.wantCursor {
				t.Fatalf("attached = %v", got.Attached)
			}
		})
	}
}

func TestABatchReadLeavesOutSessionsWithoutHistory(t *testing.T) {
	f := newFixture(t)
	named := []uuid.UUID{
		f.session(t, f.history, uniqueEnvironmentUID("named-"), harnessStarted(1)),
		f.session(t, f.history, uniqueEnvironmentUID("named-"), harnessStarted(1)),
	}
	f.session(t, f.history, uniqueEnvironmentUID("unnamed-"), harnessStarted(1))

	summaries := batch(t, f, append(idsOf(named...), named[0].String(), uuid.NewString())...)

	if len(summaries) != 2 || summaries[named[0].String()] == nil || summaries[named[1].String()] == nil {
		t.Fatalf("summaries = %v, want the two named Sessions once each", summaries)
	}
}

func TestABatchReadIsBoundedByTheSessionsItNames(t *testing.T) {
	f := newFixture(t)
	distinct := func(count int) []string {
		ids := make([]string, count)
		for index := range ids {
			ids[index] = uuid.NewString()
		}
		return ids
	}
	repeated := slices.Repeat([]string{uuid.NewString()}, 201)

	if _, err := f.reader.BatchGetSessionSummaries(t.Context(), &historypb.BatchGetSessionSummariesRequest{SessionIds: distinct(200)}); err != nil {
		t.Errorf("200 Sessions: %v", err)
	}
	if _, err := f.reader.BatchGetSessionSummaries(t.Context(), &historypb.BatchGetSessionSummariesRequest{SessionIds: repeated}); err != nil {
		t.Errorf("one Session named 201 times: %v", err)
	}
	if _, err := f.reader.BatchGetSessionSummaries(t.Context(), &historypb.BatchGetSessionSummariesRequest{SessionIds: distinct(201)}); !errors.Is(err, storage.ErrInvalidArgument) {
		t.Errorf("201 Sessions: %v, want ErrInvalidArgument", err)
	}
}

func TestASingleSummaryNeedsAnExistingSession(t *testing.T) {
	f := newFixture(t)
	for _, test := range []struct {
		sessionID string
		want      error
	}{{uuid.NewString(), storage.ErrNotFound}, {"not-a-uuid", storage.ErrInvalidArgument}} {
		_, err := f.reader.GetSessionSummary(t.Context(), &historypb.GetSessionSummaryRequest{SessionId: test.sessionID})
		if !errors.Is(err, test.want) {
			t.Errorf("summary of %q: %v, want %v", test.sessionID, err, test.want)
		}
	}
}

// findIDs reads one full page.
func findIDs(t *testing.T, f fixture, request *historypb.FindSessionsRequest) []string {
	t.Helper()
	request.Limit = maxSummaries
	response, err := f.reader.FindSessions(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, found := range response.Sessions {
		if found.GetEnvironmentUid() != request.EnvironmentUid {
			t.Fatalf("session %s has environment UID %q, want %q", found.SessionId, found.GetEnvironmentUid(), request.EnvironmentUid)
		}
		ids = append(ids, found.SessionId)
	}
	slices.Sort(ids)
	return ids
}

func TestSessionsExposeAndFilterByEnvironmentUID(t *testing.T) {
	f := newFixture(t)
	first, second := uuid.New(), uuid.New()
	for index, environmentUID := range []string{"environment-uid-first", "environment-uid-replacement"} {
		sessionID := []uuid.UUID{first, second}[index]
		writer := storage.ServiceWriter{SPIFFEID: "spiffe://agentplane/test-history-writer"}
		if _, err := f.history.BindServiceWriter(t.Context(), sessionID, writer,
			storage.Environment{UID: environmentUID}, nil); err != nil {
			t.Fatal(err)
		}
		summary, err := f.reader.GetSessionSummary(t.Context(), &historypb.GetSessionSummaryRequest{SessionId: sessionID.String()})
		if err != nil {
			t.Fatal(err)
		}
		if got := summary.GetEnvironmentUid(); got != environmentUID {
			t.Errorf("summary UID = %q, want %q", got, environmentUID)
		}
		if found := findIDs(t, f, &historypb.FindSessionsRequest{EnvironmentUid: environmentUID}); !slices.Equal(found, []string{sessionID.String()}) {
			t.Errorf("FindSessions(%q) = %v, want only %s", environmentUID, found, sessionID)
		}
	}
}

func TestFindingSessionsNeedsAnEnvironmentUID(t *testing.T) {
	f := newFixture(t)
	if _, err := f.reader.FindSessions(t.Context(), &historypb.FindSessionsRequest{Limit: 1}); !errors.Is(err, storage.ErrInvalidArgument) {
		t.Errorf("no environment UID: %v, want ErrInvalidArgument", err)
	}
}

func TestFindSessionsJoinsExecutorTargetsWithLegacyAttribution(t *testing.T) {
	f := newFixture(t)
	targetUID, otherUID := uuid.NewString(), uuid.NewString()
	owner, foreignOwner := storage.Identity{UID: uuid.NewString()}, storage.Identity{UID: uuid.NewString()}
	ids := idsOf(uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New())
	slices.Sort(ids)
	for i, row := range []struct {
		owner    storage.Identity
		legacy   *string
		executor *string
	}{
		{owner: owner, legacy: &targetUID},
		{owner: foreignOwner, legacy: &targetUID, executor: &targetUID},
		{owner: owner, executor: &targetUID},
		{owner: owner, legacy: &targetUID, executor: &targetUID},
		{owner: owner, legacy: &otherUID, executor: &otherUID},
	} {
		if _, err := f.db.ExecContext(t.Context(), `INSERT INTO session_history
 (id, last_cursor, environment_uid, execution_identity_uid) VALUES ($1, 0, $2, $3)`,
			ids[i], row.legacy, row.owner.UID); err != nil {
			t.Fatal(err)
		}
		if row.executor != nil {
			if _, err := f.db.ExecContext(t.Context(), `INSERT INTO session_history_summary
 (session_id, executor_environment_uids) VALUES ($1, ARRAY[$2::uuid])`, ids[i], *row.executor); err != nil {
				t.Fatal(err)
			}
		}
	}

	reader := f.reader.WithReadScope(storage.OwnedByIdentity(owner))
	checkPage := func(after string, wantIDs []string, wantNext string) {
		t.Helper()
		page, err := reader.FindSessions(t.Context(), &historypb.FindSessionsRequest{
			EnvironmentUid: targetUID, AfterSessionId: after, Limit: 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		var gotIDs []string
		for _, found := range page.Sessions {
			if found.GetEnvironmentUid() != targetUID {
				t.Errorf("Session %s matched UID %q, want %q", found.SessionId, found.GetEnvironmentUid(), targetUID)
			}
			gotIDs = append(gotIDs, found.SessionId)
		}
		if !slices.Equal(gotIDs, wantIDs) || page.NextAfterSessionId != wantNext {
			t.Errorf("after %q: IDs %v, next %q; want %v, next %q", after, gotIDs, page.NextAfterSessionId, wantIDs, wantNext)
		}
	}
	checkPage("", []string{ids[0], ids[2]}, ids[2])
	checkPage(ids[2], []string{ids[3]}, "")

	alias := "urn:uuid:" + targetUID
	if _, err := f.db.ExecContext(t.Context(), `UPDATE session_history SET environment_uid = $2 WHERE id = $1`, ids[0], alias); err != nil {
		t.Fatal(err)
	}
	page, err := reader.FindSessions(t.Context(), &historypb.FindSessionsRequest{EnvironmentUid: alias, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].GetSessionId() != ids[0] || page.Sessions[0].GetEnvironmentUid() != alias {
		t.Errorf("noncanonical UID %q matched %v, want only the exact legacy UID on Session %s", alias, page.Sessions, ids[0])
	}
}

func TestFindSessionsPagesOnlyVisibleRows(t *testing.T) {
	f := newFixture(t)
	environmentUID := uniqueEnvironmentUID("paged-")
	owner := storage.Identity{UID: uuid.NewString()}
	if _, err := f.db.ExecContext(t.Context(), `INSERT INTO session_history
 (id,last_cursor,environment_uid,execution_identity_uid)
 SELECT gen_random_uuid(),0,$1,$2 FROM generate_series(1,$3)`, environmentUID, owner.UID, maxSummaries+1); err != nil {
		t.Fatal(err)
	}
	reader := f.reader.WithReadScope(storage.OwnedByIdentity(owner))
	req := &historypb.FindSessionsRequest{EnvironmentUid: environmentUID}
	if _, err := reader.FindSessions(t.Context(), req); !errors.Is(err, storage.ErrInvalidArgument) {
		t.Fatalf("unpaged search: %v", err)
	}
	req.Limit = maxSummaries + 1
	if _, err := reader.FindSessions(t.Context(), req); !errors.Is(err, storage.ErrInvalidArgument) {
		t.Fatalf("oversized page: %v", err)
	}
	req.Limit = maxSummaries
	first, err := reader.FindSessions(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Sessions) != maxSummaries || first.NextAfterSessionId != first.Sessions[maxSummaries-1].SessionId {
		t.Fatal("wrong page boundary")
	}
	req.AfterSessionId = first.NextAfterSessionId
	other := f.reader.WithReadScope(storage.OwnedByIdentity(storage.Identity{UID: uuid.NewString()}))
	if page, err := other.FindSessions(t.Context(), req); err != nil || len(page.Sessions) != 0 || page.NextAfterSessionId != "" {
		t.Fatalf("other owner: %v, %v", page, err)
	}
	req.Limit = 1
	last, err := reader.FindSessions(t.Context(), req)
	if err != nil || len(last.Sessions) != 1 || last.Sessions[0].SessionId <= req.AfterSessionId || last.NextAfterSessionId != "" {
		t.Fatalf("last page: %v, %v", last, err)
	}
	req.AfterSessionId = "invalid"
	if _, err := reader.FindSessions(t.Context(), req); !errors.Is(err, storage.ErrInvalidArgument) {
		t.Fatalf("invalid cursor: %v", err)
	}
}
