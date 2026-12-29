package reads

import (
	"errors"
	"slices"
	"strings"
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

// environmentName is an Environment name no other test's Sessions have.
func environmentName(prefix string) string { return prefix + uuid.NewString()[:8] }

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
	environment := environmentName("folded-")
	folded := f.session(t, f.history, environment, startedAt(20*time.Minute))
	f.fold(t, folded)
	// Committed after the fold ran, so the fold lags it.
	lagging := f.session(t, f.history, environmentName("lagging-"), startedAt(30*time.Minute))

	summaries := batch(t, f, idsOf(folded, lagging)...)

	got := summaries[folded.String()]
	if got.GetProjectionEpoch() != testEpoch || got.FoldedThrough != 1 || got.CommittedCursor != 1 {
		t.Fatalf("folded summary = %v", got)
	}
	if !got.FirstEventAt.AsTime().Equal(testOrigin.Add(20 * time.Minute)) {
		t.Fatalf("first event at %v", got.FirstEventAt.AsTime())
	}
	if got.GetEnvironmentName() != environment {
		t.Fatalf("environment name = %q, want %q", got.GetEnvironmentName(), environment)
	}
	lag := summaries[lagging.String()]
	if lag.ProjectionEpoch != nil || lag.FoldedThrough != 0 || lag.CommittedCursor != 1 || lag.FirstEventAt != nil {
		t.Fatalf("lagging summary = %v", lag)
	}
}

func TestSummaryFieldsComeFromTheirColumns(t *testing.T) {
	f := newFixture(t)
	sessionID := f.session(t, f.history, environmentName("columns-"))
	moment := func(seconds int) time.Time { return testOrigin.Add(time.Duration(seconds) * time.Second) }
	if _, err := f.db.Exec(`UPDATE session_history_summary SET first_event_at = $2, last_event_at = $3,
		last_model_activity_at = $4, idle_since = $5, last_turn_status = $6 WHERE session_id = $1`,
		sessionID, moment(1), moment(2), moment(3), moment(4), int32(eventpb.TurnStatus_TURN_STATUS_COMPLETED)); err != nil {
		t.Fatal(err)
	}

	got := batch(t, f, sessionID.String())[sessionID.String()]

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
	id := f.session(t, f.history, environmentName("legacy-"))
	central := &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: "uid"}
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
	text := func(document string) *string { return &document }
	attached, err := proto.Marshal(&sessionpb.Attached{LastCursor: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name       string
		attached   []byte
		end        *string
		wantStatus historypb.FeedStatus
		wantError  string
		wantCursor uint64
	}{
		{name: "no attachment yet", wantStatus: historypb.FeedStatus_FEED_STATUS_UNSPECIFIED},
		{name: "running", attached: attached, wantStatus: historypb.FeedStatus_FEED_STATUS_ACTIVE, wantCursor: 3},
		{name: "ended cleanly", attached: attached, end: text("{}"), wantStatus: historypb.FeedStatus_FEED_STATUS_ENDED, wantCursor: 3},
		{
			name: "failed", attached: attached, end: text(`{"message": "test rejection"}`),
			wantStatus: historypb.FeedStatus_FEED_STATUS_FAILED, wantError: "test rejection", wantCursor: 3,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			sessionID := f.session(t, f.history, environmentName("feed-"))
			if _, err := f.db.Exec(`UPDATE session_history_summary SET attached = $2, "end" = $3::jsonb WHERE session_id = $1`,
				sessionID, test.attached, test.end); err != nil {
				t.Fatal(err)
			}

			got, err := f.reader.GetSessionSummary(t.Context(), &historypb.GetSessionSummaryRequest{SessionId: sessionID.String()})
			if err != nil {
				t.Fatal(err)
			}

			if got.FeedStatus != test.wantStatus || got.GetFeedError() != test.wantError || (got.FeedError != nil) != (test.wantError != "") {
				t.Fatalf("feed status %v error %v, want %v %v", got.FeedStatus, got.FeedError, test.wantStatus, test.wantError)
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
		f.session(t, f.history, environmentName("named-"), harnessStarted(1)),
		f.session(t, f.history, environmentName("named-"), harnessStarted(1)),
	}
	f.session(t, f.history, environmentName("unnamed-"), harnessStarted(1))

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
		if found.EnvironmentName == "" {
			t.Fatalf("session %s has no environment name", found.SessionId)
		}
		ids = append(ids, found.SessionId)
	}
	slices.Sort(ids)
	return ids
}

func TestSessionsAreFoundByTheNameOfTheEnvironmentThatWroteThem(t *testing.T) {
	f := newFixture(t)
	unique := uuid.NewString()[:8]
	// Text with LIKE wildcards must match only itself.
	wildcards := f.session(t, f.history, "wild_%-"+unique)
	f.session(t, f.history, "wildXY-"+unique)
	plain := f.session(t, f.history, "plain-"+unique)

	exact := findIDs(t, f, &historypb.FindSessionsRequest{Environment: &historypb.FindSessionsRequest_EnvironmentName{EnvironmentName: "plain-" + unique}})
	wrongCase := findIDs(t, f, &historypb.FindSessionsRequest{Environment: &historypb.FindSessionsRequest_EnvironmentName{EnvironmentName: "PLAIN-" + unique}})
	partial := findIDs(t, f, &historypb.FindSessionsRequest{Environment: &historypb.FindSessionsRequest_EnvironmentNameContains{EnvironmentNameContains: "LAIN-" + unique}})
	literal := findIDs(t, f, &historypb.FindSessionsRequest{Environment: &historypb.FindSessionsRequest_EnvironmentNameContains{EnvironmentNameContains: strings.ToUpper("ild_%-" + unique)}})

	if !slices.Equal(exact, []string{plain.String()}) || len(wrongCase) != 0 || !slices.Equal(partial, exact) {
		t.Fatalf("exact %v, exact in another case %v, partial %v; want only %s", exact, wrongCase, partial, plain)
	}
	if !slices.Equal(literal, []string{wildcards.String()}) {
		t.Fatalf("a name containing wildcards found %v, want only %s", literal, wildcards)
	}
}

func TestSessionsExposeAndFilterByEnvironmentUID(t *testing.T) {
	f := newFixture(t)
	first, second := uuid.New(), uuid.New()
	for index, environmentUID := range []string{"environment-uid-first", "environment-uid-replacement"} {
		sessionID := []uuid.UUID{first, second}[index]
		writer := storage.ServiceAccountWriter{
			Namespace: "test-environment-namespace", Name: "same-name", UID: "writer-account-" + environmentUID,
		}
		if _, err := f.history.BindWriter(t.Context(), sessionID, writer, environmentUID); err != nil {
			t.Fatal(err)
		}
		summary, err := f.reader.GetSessionSummary(t.Context(), &historypb.GetSessionSummaryRequest{SessionId: sessionID.String()})
		if err != nil {
			t.Fatal(err)
		}
		if got := summary.GetEnvironmentUid(); got != environmentUID {
			t.Errorf("summary UID = %q, want %q", got, environmentUID)
		}
		for _, request := range []*historypb.FindSessionsRequest{
			{Environment: &historypb.FindSessionsRequest_EnvironmentUid{EnvironmentUid: environmentUID}},
		} {
			if found := findIDs(t, f, request); !slices.Equal(found, []string{sessionID.String()}) {
				t.Errorf("FindSessions(%v) = %v, want only %s", request, found, sessionID)
			}
		}
	}
}

func TestFindingSessionsNeedsANonEmptyName(t *testing.T) {
	f := newFixture(t)
	for name, request := range map[string]*historypb.FindSessionsRequest{
		"no match":       {},
		"empty exact":    {Environment: &historypb.FindSessionsRequest_EnvironmentName{}},
		"empty contains": {Environment: &historypb.FindSessionsRequest_EnvironmentNameContains{}},
		"empty UID":      {Environment: &historypb.FindSessionsRequest_EnvironmentUid{}},
	} {
		if _, err := f.reader.FindSessions(t.Context(), request); !errors.Is(err, storage.ErrInvalidArgument) {
			t.Errorf("%s: %v, want ErrInvalidArgument", name, err)
		}
	}
}

func TestFindSessionsPagesOnlyVisibleRows(t *testing.T) {
	f := newFixture(t)
	name := environmentName("paged-")
	owner := storage.Identity{Name: "owner", UID: uuid.NewString()}
	if _, err := f.db.ExecContext(t.Context(), `INSERT INTO session_history
 (id,last_cursor,environment_name,execution_identity_name,execution_identity_uid)
 SELECT gen_random_uuid(),0,$1,$2,$3 FROM generate_series(1,$4)`, name, owner.Name, owner.UID, maxSummaries+1); err != nil {
		t.Fatal(err)
	}
	reader := f.reader.WithReadScope(storage.OwnedByIdentity(owner))
	req := &historypb.FindSessionsRequest{Environment: &historypb.FindSessionsRequest_EnvironmentName{EnvironmentName: name}}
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
	other := f.reader.WithReadScope(storage.OwnedByIdentity(storage.Identity{Name: owner.Name, UID: uuid.NewString()}))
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
