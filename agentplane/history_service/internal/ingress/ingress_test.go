package ingress

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	session_ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	transport "github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const (
	testNamespace = "test-environment-namespace"
	// callDeadline only bounds a call that stopped making progress, so a hang fails the test.
	callDeadline = 30 * time.Second
	// admissionTimeout is staging's History request_timeout. Every heartbeat's acknowledgement re-reads the
	// caller's WorkloadCredential from the API server uncached; a tighter budget than production's turned
	// a slow envtest read into a DeadlineExceeded refusal.
	admissionTimeout = 15 * time.Second
)

var kube *kubeapiserver.Server

var defaultRunners sync.Map

// defaultRunnerOf is the workload a test's ingresses push as, an Identity of defaultPolicyOf(t): one per test, so that
// the ingresses a test serves in turn (as restarted processes) see the same writer.
func defaultRunnerOf(t *testing.T) workloadauthtesting.Workload {
	t.Helper()
	if runner, ok := defaultRunners.Load(t); ok {
		return runner.(workloadauthtesting.Workload)
	}
	runner := workloadauthtesting.NewWorkload(t, kube, defaultPolicyOf(t), testNamespace, "history-default-runner-"+uuid.NewString()[:8])
	defaultRunners.Store(t, runner)
	t.Cleanup(func() { defaultRunners.Delete(t) })
	return runner
}

// defaultPolicyOf is the PolicyService of test t over testPolicyNamespace.
func defaultPolicyOf(t *testing.T) *policyservice.Fixture {
	t.Helper()
	return policyservice.ForTest(t, testPolicyNamespace, transport.SessionsURI)
}

func useAPIServer(server *kubeapiserver.Server) error {
	kube = server
	return nil
}

// testSilenceLimit is short enough to wait out, long enough that a loaded journal writer does not end a live call.
const testSilenceLimit = time.Second

type testIngress struct {
	history *storage.Store
	client  session_ingresspb.SessionJournalIngressClient
}

// newIngress serves a fresh ingress over the shared database, as a restarted process would.
func newIngress(t *testing.T) testIngress { return newIngressSilencedAfter(t, testSilenceLimit) }

func newIngressSilencedAfter(t *testing.T, silenceLimit time.Duration) testIngress {
	t.Helper()
	service, _ := newService(t, silenceLimit)
	return serveIngress(t, service)
}

func serveIngress(t *testing.T, service *Service) testIngress {
	t.Helper()
	return serveSVIDIngress(t, service, testNamespace, defaultPolicyOf(t))(defaultRunnerOf(t).URI)
}

func newService(t *testing.T, silenceLimit time.Duration) (*Service, *sql.DB) {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	return &Service{CommitEntryLimit: 128, CommitByteLimit: 1 << 20, FrameQueueLimit: 16, History: storage.NewStore(db, storage.Options{SettleDeltas: true}), SilenceLimit: silenceLimit}, db
}

// call is a journal writer's Push call: frames go out as the test sends them, and acknowledgements are read back.
type call struct {
	t      *testing.T
	stream grpc.BidiStreamingClient[session_ingresspb.PushRequest, session_ingresspb.PushResponse]
	cancel context.CancelFunc
}

func (i testIngress) open(t *testing.T, token string) *call {
	t.Helper()
	ctx := t.Context()
	if token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
	}
	ctx, cancel := context.WithTimeout(ctx, callDeadline)
	t.Cleanup(cancel)
	stream, err := i.client.Push(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return &call{t: t, stream: stream, cancel: cancel}
}

func (i testIngress) push(t *testing.T, frames ...*session_ingresspb.PushRequest) *call {
	t.Helper()
	c := i.open(t, "")
	c.send(frames...)
	return c
}

func (c *call) send(frames ...*session_ingresspb.PushRequest) {
	c.t.Helper()
	for _, frame := range frames {
		if err := c.stream.Send(frame); err == io.EOF {
			// The ingress ended the call; the next receive reports why.
			return
		} else if err != nil {
			c.t.Fatal(err)
		}
	}
}

// acknowledged reads acknowledgements until one reaches cursor; none may decrease.
func (c *call) acknowledged(cursor uint64, sealed bool) {
	c.t.Helper()
	var previous uint64
	for {
		acknowledgement, err := c.stream.Recv()
		if err != nil {
			c.t.Fatalf("the call ended before acknowledging %d: %v", cursor, err)
		}
		if acknowledgement.GetCursor() < previous {
			c.t.Fatalf("acknowledgement decreased from %d to %d", previous, acknowledgement.GetCursor())
		}
		previous = acknowledgement.GetCursor()
		if previous >= cursor && acknowledgement.GetSealed() == sealed {
			if previous != cursor {
				c.t.Fatalf("acknowledged %d, want %d", previous, cursor)
			}
			return
		}
	}
}

// refused reads until the ingress ends the call with an error, and returns its code.
func (c *call) refused() codes.Code {
	c.t.Helper()
	for {
		if _, err := c.stream.Recv(); err == io.EOF {
			c.t.Fatal("the call ended without a refusal")
		} else if err != nil {
			return status.Code(err)
		}
	}
}

// acknowledgementsUntilRefused counts the acknowledgements before the ingress ends the call with an error.
func (c *call) acknowledgementsUntilRefused() (int, codes.Code) {
	c.t.Helper()
	var count int
	for {
		_, err := c.stream.Recv()
		if err == io.EOF {
			c.t.Fatal("the call ended without a refusal")
		} else if err != nil {
			return count, status.Code(err)
		}
		count++
	}
}

func (c *call) ended() {
	c.t.Helper()
	if _, err := c.stream.Recv(); err != io.EOF {
		c.t.Fatalf("want the call to end, received %v", err)
	}
}

// drained reads, and ignores, acknowledgements until the call ends cleanly.
func (c *call) drained() {
	c.t.Helper()
	for {
		if _, err := c.stream.Recv(); err == io.EOF {
			return
		} else if err != nil {
			c.t.Fatalf("want the call to end cleanly, received %v", err)
		}
	}
}

func testEntry(cursor uint64, text string) *eventlogpb.EventEntry {
	return &eventlogpb.EventEntry{
		Cursor: cursor,
		Origin: &eventlogpb.EventOrigin{SourceId: "test-runner-journal", Sequence: cursor},
		Event:  &eventpb.Event{Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte(text)}}},
	}
}

func announce(sessionID uuid.UUID, lastCursor uint64, incarnationUID string) *session_ingresspb.PushRequest {
	attached := &sessionpb.Attached{SessionId: sessionID.String(), LastCursor: lastCursor}
	if incarnationUID != "" {
		attached.IncarnationUid = &incarnationUID
	}
	return &session_ingresspb.PushRequest{Frame: &session_ingresspb.PushRequest_Announce{Announce: attached}}
}

func entries(cursors ...uint64) []*session_ingresspb.PushRequest {
	frames := make([]*session_ingresspb.PushRequest, len(cursors))
	for index, cursor := range cursors {
		frames[index] = entryFrame(testEntry(cursor, "journal"))
	}
	return frames
}

func entryFrame(entry *eventlogpb.EventEntry) *session_ingresspb.PushRequest {
	return &session_ingresspb.PushRequest{Frame: &session_ingresspb.PushRequest_Entry{Entry: entry}}
}

func sealed(cursor uint64, incarnationUID string) *session_ingresspb.PushRequest {
	seal := &sessionpb.Sealed{Cursor: cursor}
	if incarnationUID != "" {
		seal.IncarnationUid = &incarnationUID
	}
	return &session_ingresspb.PushRequest{Frame: &session_ingresspb.PushRequest_Sealed{Sealed: seal}}
}

func heartbeat() *session_ingresspb.PushRequest {
	return &session_ingresspb.PushRequest{Frame: &session_ingresspb.PushRequest_Heartbeat{Heartbeat: &session_ingresspb.Heartbeat{}}}
}

func concat(groups ...[]*session_ingresspb.PushRequest) []*session_ingresspb.PushRequest {
	var frames []*session_ingresspb.PushRequest
	for _, group := range groups {
		frames = append(frames, group...)
	}
	return frames
}

// committed is the text of the entries the Session retains, in cursor order.
func committed(t *testing.T, history *storage.Store, sessionID uuid.UUID) []string {
	t.Helper()
	page, err := history.ReadPage(t.Context(), sessionID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, entry := range page.GetEntries() {
		texts = append(texts, string(entry.GetEvent().GetHarnessStderr().GetData()))
	}
	return texts
}

func journalTexts(count int) []string {
	texts := make([]string, count)
	for index := range texts {
		texts[index] = "journal"
	}
	return texts
}

func TestEntriesAreAcknowledgedAfterCommitAndTheSealEndsTheJournal(t *testing.T) {
	ingress, sessionID := newIngress(t), uuid.New()
	c := ingress.push(t, announce(sessionID, 2, ""))
	c.acknowledged(0, false)
	c.send(entries(1, 2)...)
	c.acknowledged(2, false)
	if got := committed(t, ingress.history, sessionID); !slices.Equal(got, journalTexts(2)) {
		t.Fatalf("committed %q when the ingress acknowledged 2", got)
	}
	c.send(append(entries(3), sealed(3, ""))...)
	c.acknowledged(3, true)
	c.ended()
	page, err := ingress.history.ReadPage(t.Context(), sessionID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if attached, seal := page.GetFeedState().GetAttached().GetLastCursor(), page.GetFeedState().GetSealed().GetCursor(); attached != 2 || seal != 3 {
		t.Fatalf("feed state records attached %d and sealed %d, want 2 and 3", attached, seal)
	}
}

func TestResumeReplaysExactDuplicatesAndContinuesAfterARestart(t *testing.T) {
	sessionID := uuid.New()
	first := newIngress(t)
	c := first.push(t, concat([]*session_ingresspb.PushRequest{announce(sessionID, 0, "")}, entries(1, 2))...)
	c.acknowledged(2, false)
	c.cancel()
	// A new ingress process, and a journal writer that recorded only the first acknowledgement.
	second := newIngress(t)
	c = second.push(t, announce(sessionID, 3, ""))
	c.acknowledged(2, false)
	c.send(append(entries(1, 2, 3), sealed(3, ""))...)
	c.acknowledged(3, true)
	if got := committed(t, second.history, sessionID); !slices.Equal(got, journalTexts(3)) {
		t.Fatalf("committed %q, want three entries", got)
	}
	// A sealed Session takes nothing more: the announcement is answered and the call ends.
	c = newIngress(t).push(t, announce(sessionID, 3, ""))
	c.acknowledged(3, true)
	c.ended()
}

func TestALaterIncarnationContinuesASealedJournal(t *testing.T) {
	for name, sealingIncarnation := range map[string]string{"sealed-without-incarnation": "", "sealed-by-another-incarnation": "test-incarnation-1"} {
		t.Run(name, func(t *testing.T) {
			ingress, sessionID := newIngress(t), uuid.New()
			c := ingress.push(t, concat([]*session_ingresspb.PushRequest{announce(sessionID, 2, "")}, entries(1, 2), []*session_ingresspb.PushRequest{sealed(2, sealingIncarnation)})...)
			c.acknowledged(2, true)
			c = ingress.push(t, announce(sessionID, 3, "test-incarnation-2"))
			c.acknowledged(2, false)
			c.send(entries(3)...)
			c.acknowledged(3, false)
			c.send(sealed(3, "test-incarnation-2"))
			c.acknowledged(3, true)
			if got := committed(t, ingress.history, sessionID); !slices.Equal(got, journalTexts(3)) {
				t.Fatalf("committed %q, want three entries", got)
			}
			page, err := ingress.history.ReadPage(t.Context(), sessionID, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			if seal := page.GetFeedState().GetSealed(); seal.GetCursor() != 3 || seal.GetIncarnationUid() != "test-incarnation-2" {
				t.Fatalf("sealed %v, want cursor 3 by incarnation 2", seal)
			}
		})
	}
}

func TestALaterIncarnationAnnouncingAtTheSealCursorReplacesTheSnapshot(t *testing.T) {
	ingress, sessionID := newIngress(t), uuid.New()
	c := ingress.push(t, concat([]*session_ingresspb.PushRequest{announce(sessionID, 2, "")}, entries(1, 2), []*session_ingresspb.PushRequest{sealed(2, "test-incarnation-1")})...)
	c.acknowledged(2, true)
	// A resumed writer has appended nothing yet, so it announces the cursor the seal ended at.
	c = ingress.push(t, announce(sessionID, 2, "test-incarnation-2"))
	c.acknowledged(2, false)
	c.send(entries(3)...)
	c.acknowledged(3, false)
	page, err := ingress.history.ReadPage(t.Context(), sessionID, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := page.GetFeedState().GetAttached().GetIncarnationUid(); got != "test-incarnation-2" {
		t.Fatalf("snapshot of incarnation %q, want test-incarnation-2", got)
	}
	if page.GetFeedState().GetSealed() != nil {
		t.Fatalf("the earlier incarnation's seal outlived the continuation: %v", page.GetFeedState().GetSealed())
	}
}

func TestTheIncarnationThatSealedAJournalGetsTheSealBack(t *testing.T) {
	ingress, sessionID := newIngress(t), uuid.New()
	c := ingress.push(t, concat([]*session_ingresspb.PushRequest{announce(sessionID, 1, "")}, entries(1), []*session_ingresspb.PushRequest{sealed(1, "test-incarnation-1")})...)
	c.acknowledged(1, true)
	c = ingress.push(t, announce(sessionID, 1, "test-incarnation-1"))
	c.acknowledged(1, true)
	c.ended()
}

func TestResumeAnnounceAtStoppedCursorAcceptsTheNextJournalEntry(t *testing.T) {
	ingress, sessionID := newIngress(t), uuid.New()
	stopped, resumed := announce(sessionID, 1, ""), announce(sessionID, 1, "")
	stopped.GetAnnounce().HarnessState = sessionpb.HarnessState_HARNESS_STATE_STOPPED
	resumed.GetAnnounce().HarnessState = sessionpb.HarnessState_HARNESS_STATE_RUNNING
	c := ingress.push(t, append([]*session_ingresspb.PushRequest{stopped}, entries(1)...)...)
	c.acknowledged(1, false)
	c.cancel()
	c = ingress.push(t, resumed)
	c.acknowledged(1, false)
	// A heartbeat's acknowledgement follows the commit that records a snapshot history already covers.
	c.send(heartbeat())
	c.acknowledged(1, false)
	page, err := ingress.history.ReadPage(t.Context(), sessionID, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(page.GetFeedState().GetAttached(), resumed.GetAnnounce()) {
		t.Fatalf("snapshot %v, want the resumed announcement", page.GetFeedState().GetAttached())
	}
	c.send(entries(2)...)
	c.acknowledged(2, false)
	if page, err = ingress.history.ReadPage(t.Context(), sessionID, 1, 10); err != nil {
		t.Fatal(err)
	}
	if len(page.GetEntries()) != 1 || !proto.Equal(page.GetEntries()[0], testEntry(2, "journal")) {
		t.Fatalf("entries after cursor 1: %v", page.GetEntries())
	}
}

func TestOutOfOrderAndConflictingPushesAreRefused(t *testing.T) {
	for name, refusal := range map[string]struct {
		frames []*session_ingresspb.PushRequest
		code   codes.Code
	}{
		"first-entry-leaves-a-gap": {entries(3), codes.InvalidArgument},
		"first-entry-is-cursor-0":  {entries(0), codes.InvalidArgument},
		"entries-skip-a-cursor":    {entries(1, 3), codes.InvalidArgument},
		"seal-past-the-last-entry": {append(entries(1), sealed(2, "")), codes.InvalidArgument},
		"replay-differs":           {[]*session_ingresspb.PushRequest{entryFrame(testEntry(1, "rewritten"))}, codes.FailedPrecondition},
		"second-announcement":      {[]*session_ingresspb.PushRequest{announce(uuid.New(), 0, "")}, codes.InvalidArgument},
		"empty-frame":              {[]*session_ingresspb.PushRequest{{}}, codes.InvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			ingress, sessionID := newIngress(t), uuid.New()
			first := ingress.push(t, append([]*session_ingresspb.PushRequest{announce(sessionID, 0, "")}, entries(1)...)...)
			first.acknowledged(1, false)
			first.cancel()
			c := ingress.push(t, announce(sessionID, 0, ""))
			c.acknowledged(1, false)
			c.send(refusal.frames...)
			if got := c.refused(); got != refusal.code {
				t.Fatalf("refused with %v, want %v", got, refusal.code)
			}
			if got := committed(t, ingress.history, sessionID); !slices.Equal(got, journalTexts(1)) {
				t.Fatalf("committed %q, want the one entry from before", got)
			}
		})
	}
}

func TestASessionTakesPushesOnlyFromItsFirstWriter(t *testing.T) {
	service, _ := newService(t, testSilenceLimit)
	policy := defaultPolicyOf(t)
	firstWorkload := workloadauthtesting.NewWorkload(t, kube, policy, testNamespace, "first-writer-"+uuid.NewString()[:8])
	otherWorkload := workloadauthtesting.NewWorkload(t, kube, policy, testNamespace, "other-writer-"+uuid.NewString()[:8])
	connect := serveSVIDIngress(t, service, testNamespace, policy)
	ingress, sessionID := connect(firstWorkload.URI), uuid.New()
	first := ingress.open(t, "")
	first.send(append([]*session_ingresspb.PushRequest{announce(sessionID, 0, "")}, entries(1)...)...)
	first.acknowledged(1, false)
	other := connect(otherWorkload.URI).open(t, "")
	other.send(append([]*session_ingresspb.PushRequest{announce(sessionID, 0, "")}, entries(1, 2)...)...)
	if got := other.refused(); got != codes.PermissionDenied {
		t.Fatalf("refused with %v, want PermissionDenied", got)
	}
	if got := committed(t, ingress.history, sessionID); !slices.Equal(got, journalTexts(1)) {
		t.Fatalf("committed %q, want only the first writer's entry", got)
	}
}

func TestAWorkloadCertificateMixedWithAnUnknownBearerIsUnauthenticated(t *testing.T) {
	c := newIngress(t).open(t, "test-token-unknown")
	c.send(announce(uuid.New(), 0, ""))
	if got := c.refused(); got != codes.Unauthenticated {
		t.Fatalf("refused with %v, want Unauthenticated", got)
	}
}

func TestNativePlacementMatchesAuthenticatedEnvironment(t *testing.T) {
	ingress := newIngress(t)
	env := defaultRunnerOf(t).Environment
	uid, other := string(env.UID), uuid.NewString()
	// Old EnvironmentHostedPlacement field 1 contained a name (1) and UID (2).
	legacy := func(name, id string) []byte {
		var target []byte
		if name != "" {
			target = protowire.AppendString(protowire.AppendTag(target, 1, protowire.BytesType), name)
		}
		if id != "" {
			target = protowire.AppendString(protowire.AppendTag(target, 2, protowire.BytesType), id)
		}
		return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), target)
	}
	for _, tc := range []struct {
		name     string
		scalar   string
		retained []byte
		valid    bool
	}{
		{"scalar UID", uid, nil, true},
		{"legacy named", "", legacy(env.Name, uid), false},
		{"legacy UID only", "", legacy("", uid), false},
		{"wrong wire type", uid, []byte{8, 1}, false},
		{"unrelated unknown", uid, []byte{0xa0, 6, 7}, true},
		{"missing UID", "", nil, false},
		{"wrong scalar UID", other, nil, false},
		{"legacy name only", "", legacy(env.Name, ""), false},
		{"legacy wrong UID", "", legacy(env.Name, other), false},
		{"legacy wrong name", "", legacy("other", uid), false},
		{"mixed matching", uid, legacy(env.Name, uid), false},
		{"mixed conflicting", uid, legacy(env.Name, other), false},
		{"duplicate legacy targets", "", append(legacy(env.Name, uid), legacy(env.Name, other)...), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := uuid.New()
			frame := announce(id, 0, "")
			host := &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: tc.scalar, Harness: sessionpb.Harness_HARNESS_CODEX}
			host.ProtoReflect().SetUnknown(tc.retained)
			frame.GetAnnounce().Spec = &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{
				Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: host},
			}}
			c := ingress.push(t, frame)
			if tc.valid {
				c.acknowledged(0, false)
				return
			}
			if count, code := c.acknowledgementsUntilRefused(); count != 0 || code != codes.InvalidArgument {
				t.Fatalf("got %d acknowledgements, %v", count, code)
			}
			if _, err := ingress.history.ReadPage(t.Context(), id, 0, 1); !errors.Is(err, storage.ErrNotFound) {
				t.Fatalf("rejected announcement left history: %v", err)
			}
		})
	}
}

func TestACallThatDoesNotOpenWithAnAnnouncementIsRefused(t *testing.T) {
	upperCase := announce(uuid.New(), 0, "")
	upperCase.GetAnnounce().SessionId = "0A1B2C3D-4E5F-4A1B-8C2D-3E4F5A6B7C8D"
	notAUUID := announce(uuid.New(), 0, "")
	notAUUID.GetAnnounce().SessionId = "test-not-a-uuid"
	for name, frame := range map[string]*session_ingresspb.PushRequest{
		"entry-first":          entries(1)[0],
		"heartbeat-first":      heartbeat(),
		"not-a-uuid":           notAUUID,
		"not-the-canonical-id": upperCase,
	} {
		t.Run(name, func(t *testing.T) {
			c := newIngress(t).push(t, frame)
			if got := c.refused(); got != codes.InvalidArgument {
				t.Fatalf("refused with %v, want InvalidArgument", got)
			}
		})
	}
	t.Run("call-ended-unannounced", func(t *testing.T) {
		c := newIngress(t).open(t, "")
		if err := c.stream.CloseSend(); err != nil {
			t.Fatal(err)
		}
		if got := c.refused(); got != codes.InvalidArgument {
			t.Fatalf("refused with %v, want InvalidArgument", got)
		}
	})
	t.Run("silence", func(t *testing.T) {
		if got := newIngress(t).open(t, "").refused(); got != codes.Unavailable {
			t.Fatalf("refused with %v, want Unavailable", got)
		}
	})
}

// A Runtime heartbeats an idle call about every 10 s and counts it lost after 30 s without an
// acknowledgement, so each heartbeat needs its own answer however soon it follows the last frame.
func TestEveryHeartbeatIsAcknowledged(t *testing.T) {
	ingress, sessionID := newIngressSilencedAfter(t, time.Hour), uuid.New()
	c := ingress.push(t, append([]*session_ingresspb.PushRequest{announce(sessionID, 0, "")}, entries(1)...)...)
	c.acknowledged(1, false)
	for range 3 {
		c.send(heartbeat())
		c.acknowledged(1, false)
	}
}

func TestACallSilentForTheLimitEndsWithoutAcknowledging(t *testing.T) {
	ingress, sessionID := newIngress(t), uuid.New()
	c := ingress.push(t, append([]*session_ingresspb.PushRequest{announce(sessionID, 0, "")}, entries(1)...)...)
	c.acknowledged(1, false)
	if repeats, code := c.acknowledgementsUntilRefused(); code != codes.Unavailable || repeats != 0 {
		t.Fatalf("%d more acknowledgements and then %v, want none and Unavailable", repeats, code)
	}
}

func TestTheJournalWriterClosingItsSideKeepsWhatArrived(t *testing.T) {
	ingress, sessionID := newIngress(t), uuid.New()
	c := ingress.push(t, concat([]*session_ingresspb.PushRequest{announce(sessionID, 0, "")}, entries(1, 2))...)
	if err := c.stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	// What arrives together with the end of the call is committed, but no longer acknowledged.
	c.drained()
	if got := committed(t, ingress.history, sessionID); !slices.Equal(got, journalTexts(2)) {
		t.Fatalf("committed %q, want both entries", got)
	}
}

func TestALongBurstIsCommittedInOrderAndAcknowledgedThroughItsEnd(t *testing.T) {
	const count = 300
	// 300 entries of 20 KB overrun both the entry and the byte limit of one commit.
	text := strings.Repeat("x", 20*1024)
	ingress, sessionID := newIngress(t), uuid.New()
	c := ingress.push(t, announce(sessionID, 0, ""))
	for cursor := uint64(1); cursor <= count; cursor++ {
		c.send(entryFrame(testEntry(cursor, text)))
	}
	c.acknowledged(count, false)
	page, err := ingress.history.ReadPage(t.Context(), sessionID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.GetEntries()) != count {
		t.Fatalf("committed %d entries, want %d", len(page.GetEntries()), count)
	}
	for index, entry := range page.GetEntries() {
		if entry.GetCursor() != uint64(index)+1 {
			t.Fatalf("entry %d has cursor %d", index, entry.GetCursor())
		}
	}
}
