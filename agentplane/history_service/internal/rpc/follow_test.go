package rpc

import (
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/history_service/testing/spans"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

type following struct {
	t      *testing.T
	stream grpc.ServerStreamingClient[historypb.FollowSessionResponse]
	cancel context.CancelFunc
}

func (s testServer) follow(t *testing.T, request *historypb.FollowSessionRequest) following {
	t.Helper()
	ctx, cancel := context.WithCancel(callContext(t))
	t.Cleanup(cancel)
	stream, err := s.client.FollowSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	return following{t: t, stream: stream, cancel: cancel}
}

func (f following) receive() *historypb.FollowSessionResponse {
	f.t.Helper()
	response, err := f.stream.Recv()
	if err != nil {
		f.t.Fatalf("FollowSession ended: %v", err)
	}
	return response
}

func (f following) wantEntries(cursors ...uint64) *historypb.FollowSessionResponse {
	f.t.Helper()
	response := f.receive()
	entries := response.GetEntries().GetEntries()
	if len(entries) != len(cursors) {
		f.t.Fatalf("entries frame has %d entries, want cursors %v: %v", len(entries), cursors, response)
	}
	for i, cursor := range cursors {
		if entries[i].GetCursor() != cursor {
			f.t.Fatalf("entries frame cursors do not match: %v, want %v", entries, cursors)
		}
	}
	return response
}

func (f following) wantCaughtUp(through uint64) *historypb.FollowSessionResponse {
	f.t.Helper()
	response := f.receive()
	if response.GetCaughtUp() == nil || response.GetThroughCursor() != through {
		f.t.Fatalf("want caught_up through %d, received %v", through, response)
	}
	return response
}

func (f following) wantReconnectAndCleanEnd() {
	f.t.Helper()
	response := f.receive()
	if response.GetReconnectRequired() == nil {
		f.t.Fatalf("want reconnect_required, received %v", response)
	}
	if _, err := f.stream.Recv(); err != io.EOF {
		f.t.Fatalf("want a clean stream end, received %v", err)
	}
}

func testTurnCompletedEntry(cursor uint64) *eventlogpb.EventEntry {
	entry := testEntry(cursor)
	entry.Event = &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{TurnId: "test-turn"}}}
	return entry
}

func appendFollowEntries(t *testing.T, server testServer, sessionID uuid.UUID, entries ...*eventlogpb.EventEntry) {
	t.Helper()
	if _, err := server.history.Append(t.Context(), sessionID, entries); err != nil {
		t.Fatal(err)
	}
}

func TestFollowSessionReadsFromCursorAndContinuesWithLiveEntries(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	appendFollowEntries(t, server, sessionID, testEntry(1), testEntry(2))

	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 1}, Follow: true,
	})
	follow.wantEntries(2)
	follow.wantCaughtUp(2)

	appendFollowEntries(t, server, sessionID, testEntry(3))
	follow.wantEntries(3)
	follow.wantCaughtUp(3)
}

func TestFollowSessionFilteredCursorReconnectHasNoGapOrDuplicate(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	appendFollowEntries(t, server, sessionID, testTurnCompletedEntry(1), testEntry(2))
	kinds := []historypb.EventKind{historypb.EventKind_EVENT_KIND_TURN_COMPLETED}

	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Kinds: kinds, Follow: true,
	})
	follow.wantEntries(1)
	follow.wantCaughtUp(2)
	appendFollowEntries(t, server, sessionID, testEntry(3))
	resume := follow.wantCaughtUp(3).GetThroughCursor()

	// Reconnect from the filtered cursor, then commit the next matching event.
	appendFollowEntries(t, server, sessionID, testTurnCompletedEntry(4))
	reconnected := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: resume}, Kinds: kinds,
	})
	reconnected.wantEntries(4)
	reconnected.wantCaughtUp(4)
	if _, err := reconnected.stream.Recv(); err != io.EOF {
		t.Fatalf("non-following reconnect should end after caught_up, got %v", err)
	}
}

func TestFollowSessionStartsAtTail(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	appendFollowEntries(t, server, sessionID, testEntry(1), testEntry(2), testTurnCompletedEntry(3), testEntry(4))

	tail := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_Tail{Tail: &emptypb.Empty{}}, Follow: true,
	})
	tail.wantCaughtUp(4)
	appendFollowEntries(t, server, sessionID, testEntry(5))
	tail.wantEntries(5)
	tail.wantCaughtUp(5)
}

func TestFollowSessionRejectsMissingHistoryAndInvalidInputs(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	unknownSession := uuid.NewString()
	tests := map[string]struct {
		request *historypb.FollowSessionRequest
		want    codes.Code
	}{
		"unknown Session": {
			request: &historypb.FollowSessionRequest{SessionId: unknownSession, Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}},
			want:    codes.NotFound,
		},
		"cursor past committed tail": {
			request: &historypb.FollowSessionRequest{SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 1}},
			want:    codes.OutOfRange,
		},
		"missing start": {request: &historypb.FollowSessionRequest{SessionId: sessionID.String()}, want: codes.InvalidArgument},
		"unknown kind filter": {
			request: &historypb.FollowSessionRequest{
				SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Kinds: []historypb.EventKind{historypb.EventKind(9999)},
			},
			want: codes.InvalidArgument,
		},
		"unspecified kind filter": {
			request: &historypb.FollowSessionRequest{
				SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Kinds: []historypb.EventKind{historypb.EventKind_EVENT_KIND_UNSPECIFIED},
			},
			want: codes.InvalidArgument,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			stream, err := server.client.FollowSession(callContext(t), test.request)
			if err == nil {
				_, err = stream.Recv()
			}
			if got := status.Code(err); got != test.want {
				t.Errorf("FollowSession error = %v, want %v", got, test.want)
			}
		})
	}
}

func TestFollowSessionStreamsSettlementAndLaterRemovalCorrections(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	span := spans.ClaudeText([]string{"hello", " world"}, spans.TextOptions{})
	appendFollowEntries(t, server, sessionID, span.Entries[:4]...)
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Follow: true,
	})
	follow.wantEntries(1, 2, 3, 4)
	follow.wantCaughtUp(4)

	// Appending the completion settles deltas that this follower already sent.
	appendFollowEntries(t, server, sessionID, span.Entries[4:]...)
	settlementFrame := follow.receive()
	settled := settlementFrame.GetSettled()
	if settled == nil || settlementFrame.GetThroughCursor() != 4 || settled.GetCompletionCursor() != 8 ||
		settled.GetChunkCount() != 2 || len(settled.GetRanges()) != 1 ||
		settled.GetRanges()[0].GetFirst() != 3 || settled.GetRanges()[0].GetLast() != 6 {
		t.Fatalf("settlement correction before progress: %v", settlementFrame)
	}
	// The client resumes from the last cursor it received. The correction may repeat, and it arrives
	// before the entries frame that advances past its completion cursor.
	follow.cancel()
	reconnected := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 4}, Follow: true,
	})
	replayed := reconnected.receive()
	if !proto.Equal(replayed.GetSettled(), settled) || replayed.GetThroughCursor() != 4 {
		t.Fatalf("resumed settlement %v, want correction at cursor 4", replayed)
	}
	reconnected.wantEntries(7, 8)
	reconnected.wantCaughtUp(8)

	// Cleanup can remove an entry after the follower passed it; the same covered window gets corrected.
	tx, err := server.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err := tx.ExecContext(t.Context(), "DELETE FROM session_event WHERE session_id = $1 AND cursor = 1", sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), "INSERT INTO session_event_removed_range (session_id, first_cursor, last_cursor) VALUES ($1, 1, 1)", sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), "SELECT pg_notify($1, $2)", storage.ChannelHistory, sessionID.String()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	removedFrame := reconnected.receive()
	if got := removedFrame.GetRemoved(); got == nil || got.GetFirst() != 1 || got.GetLast() != 1 {
		t.Fatalf("removed prior range correction: %v", removedFrame)
	}
	if response := reconnected.wantCaughtUp(8); response.GetSettled() != nil {
		t.Fatalf("cleanup refresh replayed a settlement below the resume cursor: %v", response)
	}
}

func TestFollowSessionSendsOnlyItsOwnSessionsNewFrames(t *testing.T) {
	server := newServer(t, time.Minute)
	followed, _ := server.record(t)
	other, _ := server.record(t)
	appendFollowEntries(t, server, followed, testEntry(1), testEntry(2))
	appendFollowEntries(t, server, other, testEntry(1))
	if _, err := server.db.ExecContext(t.Context(), "DELETE FROM session_event WHERE session_id = $1 AND cursor = 1", followed); err != nil {
		t.Fatal(err)
	}
	if _, err := server.db.ExecContext(t.Context(), "INSERT INTO session_event_removed_range (session_id, first_cursor, last_cursor) VALUES ($1, 1, 1)", followed); err != nil {
		t.Fatal(err)
	}
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: followed.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Follow: true,
	})
	follow.wantEntries(2)
	if removed := follow.receive().GetRemoved(); removed == nil || removed.GetFirst() != 1 || removed.GetLast() != 1 {
		t.Fatalf("opening catch-up removal: %v", removed)
	}
	follow.wantCaughtUp(2)

	// Another Session's commit sends nothing here; the followed Session's next commit sends only its
	// new entry, not the removal this stream already reported.
	appendFollowEntries(t, server, other, testEntry(2))
	appendFollowEntries(t, server, followed, testEntry(3))
	follow.wantEntries(3)
	follow.wantCaughtUp(3)
}

func TestFollowSessionDoesNotReplaySettlementsAtOrBeforeItsStartCursor(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	span := spans.ClaudeText([]string{"hello", " world"}, spans.TextOptions{})
	appendFollowEntries(t, server, sessionID, span.Entries...)
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 8},
	})
	follow.wantCaughtUp(8)
	if _, err := follow.stream.Recv(); err != io.EOF {
		t.Fatalf("resume at the completion cursor replayed a settlement: %v", err)
	}
}

type recordedFollowStream struct {
	grpc.ServerStream
	ctx       context.Context
	responses []*historypb.FollowSessionResponse
}

func (s *recordedFollowStream) Context() context.Context { return s.ctx }

func (s *recordedFollowStream) Send(response *historypb.FollowSessionResponse) error {
	s.responses = append(s.responses, response)
	return nil
}

func TestFollowSessionDoesNotRepeatCaughtUpForAnIdleRefresh(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	stream := &recordedFollowStream{ctx: t.Context()}
	call := &followCall{
		service: server.service, reader: server.service.reader, stream: stream, sessionID: sessionID,
		request: &historypb.FollowSessionRequest{Follow: true},
	}
	if err := call.catchUp(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if len(stream.responses) != 1 || stream.responses[0].GetCaughtUp() == nil || stream.responses[0].GetThroughCursor() != 0 {
		t.Fatalf("initial empty catch-up: %v", stream.responses)
	}
	stream.responses = nil
	if err := call.catchUp(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if len(stream.responses) != 0 {
		t.Fatalf("idle refresh emitted frames: %v", stream.responses)
	}
}

func TestFollowSessionOmitsSettlementForANonDeltaFilter(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	span := spans.ClaudeText([]string{"hello", " world"}, spans.TextOptions{})
	appendFollowEntries(t, server, sessionID, span.Entries...)
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0},
		Kinds: []historypb.EventKind{historypb.EventKind_EVENT_KIND_TURN_COMPLETED},
	})
	follow.wantCaughtUp(8)
	if _, err := follow.stream.Recv(); err != io.EOF {
		t.Fatalf("non-delta filter should end after caught_up without settlement, got %v", err)
	}
}

func TestFollowSessionContinuesAcrossProjectionEpochReplacement(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	if _, err := server.db.ExecContext(t.Context(), `INSERT INTO session_view_checkpoint
		(session_id, source_id, projection_epoch, through_cursor) VALUES ($1, NULL, 'old-epoch', 0)`, sessionID); err != nil {
		t.Fatal(err)
	}
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Follow: true,
	})
	follow.wantCaughtUp(0)
	if _, err := server.db.ExecContext(t.Context(), "UPDATE session_view_checkpoint SET projection_epoch = 'replacement-epoch' WHERE session_id = $1", sessionID); err != nil {
		t.Fatal(err)
	}
	appendFollowEntries(t, server, sessionID, testEntry(1))
	follow.wantEntries(1)
	follow.wantCaughtUp(1)
}

func TestFollowSessionReconnectsToAnotherReplicaAndHub(t *testing.T) {
	first := newServer(t, time.Hour)
	second := newServer(t, time.Hour)
	sessionID, _ := first.record(t)
	appendFollowEntries(t, first, sessionID, testEntry(1))

	follow := first.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Follow: true,
	})
	follow.wantEntries(1)
	follow.wantCaughtUp(1)
	first.service.Drain()
	follow.wantReconnectAndCleanEnd()

	reconnected := second.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 1}, Follow: true,
	})
	reconnected.wantCaughtUp(1)
	appendFollowEntries(t, second, sessionID, testEntry(2))
	reconnected.wantEntries(2)
	reconnected.wantCaughtUp(2)
}

func TestFollowSessionEndsItsLeaseWithReconnectRequired(t *testing.T) {
	server := newServer(t, 200*time.Millisecond)
	sessionID, _ := server.record(t)
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Follow: true,
	})
	follow.wantCaughtUp(0)
	follow.wantReconnectAndCleanEnd()
}

type leaseBlockedFollowStream struct {
	grpc.ServerStream
	ctx           context.Context
	initialCaught chan struct{}
	writeStarted  chan struct{}
	writeFinished chan struct{}
	release       chan struct{}
	releaseOnce   sync.Once
	sends         atomic.Int64
}

type admissionContextHealth struct {
	healthpb.UnimplementedHealthServer
	captured chan context.Context
	release  chan struct{}
}

func (s admissionContextHealth) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	s.captured <- ctx
	<-s.release
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

// directAdmissionContext captures a context from an RPC held behind the real shared auth middleware.
func directAdmissionContext(t *testing.T) (context.Context, storage.Identity, storage.Environment) {
	t.Helper()
	policy := newTestPolicy(t)
	workload := workloadauthtesting.NewWorkload(t, kube, policy, testNamespace, "follow-lease-"+uuid.NewString()[:8])
	ca := transporttesting.NewCA(t)
	serverFiles := ca.Issue(t, peertls.HistoryIngressURI)
	serverTLS, err := serverFiles.WorkloadServerTLSConfigWithServices(peertls.HistoryIngressURI, true)
	if err != nil {
		t.Fatal(err)
	}
	listener := listenertest.Loopback(t)
	service := admissionContextHealth{captured: make(chan context.Context, 1), release: make(chan struct{})}
	server := grpc.NewServer(append(auth.Methods{
		healthpb.Health_Check_FullMethodName: auth.AnySubject(newSVIDResolver(t, policy)),
	}.ServerOptions(0), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	healthpb.RegisterHealthServer(server, service)
	go func() { _ = server.Serve(listener) }()
	clientFiles := ca.Issue(t, workload.URI)
	clientTLS, err := clientFiles.ClientTLSConfig(peertls.HistoryIngressURI)
	if err != nil {
		server.Stop()
		t.Fatal(err)
	}
	connection, err := grpc.NewClient(listener.Addr().String(), grpc.WithNoProxy(), grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
	if err != nil {
		server.Stop()
		t.Fatal(err)
	}
	callContext, cancel := context.WithCancel(t.Context())
	go func() { _, _ = healthpb.NewHealthClient(connection).Check(callContext, &healthpb.HealthCheckRequest{}) }()
	var once sync.Once
	cleanup := func() {
		cancel()
		once.Do(func() { close(service.release) })
		server.Stop()
		_ = connection.Close()
	}
	t.Cleanup(cleanup)
	select {
	case admitted := <-service.captured:
		return admitted, storage.Identity{Name: workload.Identity.Name, UID: string(workload.Identity.UID)}, storage.Environment{Name: workload.Environment.Name, UID: string(workload.Environment.UID)}
	case <-time.After(5 * time.Second):
		cleanup()
		t.Fatal("shared auth middleware did not admit the direct fixture call")
		return nil, storage.Identity{}, storage.Environment{}
	}
}

func (s *leaseBlockedFollowStream) Context() context.Context { return s.ctx }

func (s *leaseBlockedFollowStream) Send(response *historypb.FollowSessionResponse) error {
	s.sends.Add(1)
	switch {
	case response.GetCaughtUp() != nil:
		select {
		case <-s.initialCaught:
		default:
			close(s.initialCaught)
		}
	case response.GetEntries() != nil:
		close(s.writeStarted)
		<-s.release
		close(s.writeFinished)
	}
	return nil
}

func (s *leaseBlockedFollowStream) releaseWrite() { s.releaseOnce.Do(func() { close(s.release) }) }

func TestFollowSessionDoesNotReconnectAfterAWriteIsCanceledByItsLease(t *testing.T) {
	server := newServer(t, 2*time.Second)
	ctx, identity, environment := directAdmissionContext(t)
	sessionID := uuid.New()
	if _, err := server.history.BindIdentityWriter(t.Context(), sessionID, storage.IdentityWriter{Identity: identity}, environment, &identity); err != nil {
		t.Fatal(err)
	}
	stream := &leaseBlockedFollowStream{
		ctx: ctx, initialCaught: make(chan struct{}), writeStarted: make(chan struct{}),
		writeFinished: make(chan struct{}), release: make(chan struct{}),
	}
	t.Cleanup(stream.releaseWrite)
	done := make(chan error, 1)
	go func() {
		done <- server.service.FollowSession(&historypb.FollowSessionRequest{
			SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0}, Follow: true,
		}, stream)
	}()
	select {
	case <-stream.initialCaught:
	case err := <-done:
		t.Fatalf("FollowSession ended before its opening caught_up frame: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("FollowSession did not send its opening caught_up frame")
	}
	appendFollowEntries(t, server, sessionID, testEntry(1))
	channeltest.ClosedWithin(t, 5*time.Second, stream.writeStarted, "FollowSession entry frame write start")
	select {
	case err := <-done:
		if got := status.Code(err); got != codes.DeadlineExceeded {
			t.Fatalf("FollowSession error = %v, want DeadlineExceeded after its lease", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the lease did not return FollowSession while its Send was blocked")
	}
	if got := stream.sends.Load(); got != 2 {
		t.Fatalf("Send calls = %d, want only opening caught_up and the blocked entry frame", got)
	}
	stream.releaseWrite()
	channeltest.ClosedWithin(t, 5*time.Second, stream.writeFinished, "blocked Send completion after cleanup release")
}

func TestFollowSessionBoundsEntryFramesAndAllowsOneOversizedEntry(t *testing.T) {
	server := newServer(t, time.Minute)
	countSession, _ := server.record(t)
	many := make([]*eventlogpb.EventEntry, 129)
	for i := range many {
		many[i] = testEntry(uint64(i + 1))
	}
	appendFollowEntries(t, server, countSession, many...)
	counted := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: countSession.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0},
	})
	firstFrame := counted.receive()
	if len(firstFrame.GetEntries().GetEntries()) != 128 {
		t.Fatalf("first count bounded frame had %d entries, want 128", len(firstFrame.GetEntries().GetEntries()))
	}
	counted.wantEntries(129)
	counted.wantCaughtUp(129)
	if _, err := counted.stream.Recv(); err != io.EOF {
		t.Fatalf("count bounded read should end after caught_up, got %v", err)
	}

	bytesSession, _ := server.record(t)
	oversized := testEntry(1)
	oversized.Event.Observation = &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte(strings.Repeat("x", testFollowLimits.MaxBytes+100))}}
	appendFollowEntries(t, server, bytesSession, oversized, testEntry(2))
	byBytes := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: bytesSession.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 0},
	})
	oversizedFrame := byBytes.receive()
	if entries := oversizedFrame.GetEntries().GetEntries(); len(entries) != 1 || entries[0].GetCursor() != 1 {
		t.Fatalf("oversized entry was not sent alone: %v", oversizedFrame)
	}
	if size := proto.Size(oversizedFrame); size <= testFollowLimits.MaxBytes {
		t.Fatalf("oversized frame size %d did not exceed the configured byte bound", size)
	}
	byBytes.wantEntries(2)
	byBytes.wantCaughtUp(2)
	if _, err := byBytes.stream.Recv(); err != io.EOF {
		t.Fatalf("byte bounded read should end after caught_up, got %v", err)
	}
}

func testItemEntry(cursor uint64, observation *eventpb.Event) *eventlogpb.EventEntry {
	entry := testEntry(cursor)
	entry.Event = observation
	return entry
}

func testReasoningDelta(cursor uint64, text string) *eventlogpb.EventEntry {
	return testItemEntry(cursor, &eventpb.Event{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{ItemId: "test-reasoning", Text: text}}})
}

func TestFollowSessionSendsAFollowedItemsHeldBackEntriesFirst(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	appendFollowEntries(t, server, sessionID,
		testItemEntry(1, &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{
			ItemId: "test-reasoning", Kind: eventpb.ItemKind_ITEM_KIND_REASONING,
		}}}),
		testReasoningDelta(2, "abc"), testReasoningDelta(3, "def"), testEntry(4))
	view := &historypb.ViewFilter{
		Bodies:      []*historypb.BodyBudget{{Field: historypb.BodyField_BODY_FIELD_TEXT, MaxBytes: 2, PrefixBytes: 2}},
		FollowItems: []*historypb.FollowedItem{{ItemId: "test-reasoning", HeldThroughCursor: 2}},
	}
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 4}, View: view, Follow: true,
	})
	held := follow.receive()
	if entries := held.GetContext().GetEntries(); len(entries) != 1 || entries[0].GetCursor() != 3 ||
		entries[0].GetEvent().GetTextDelta().GetText() != "def" || held.GetThroughCursor() != 4 {
		t.Fatalf("want the held-back delta whole in a context frame through 4, received %v", held)
	}
	follow.wantCaughtUp(4)
	// The followed item's live deltas come whole too.
	appendFollowEntries(t, server, sessionID, testReasoningDelta(5, "ghi"))
	if live := follow.wantEntries(5); live.GetEntries().GetEntries()[0].GetEvent().GetTextDelta().GetText() != "ghi" || len(live.GetEntries().GetCuts()) != 0 {
		t.Fatalf("followed live delta came cut: %v", live)
	}
	follow.wantCaughtUp(5)
}

func contextCursors(response *historypb.FollowSessionResponse) []uint64 {
	var cursors []uint64
	for _, entry := range response.GetContext().GetEntries() {
		cursors = append(cursors, entry.GetCursor())
	}
	return cursors
}

func TestFollowSessionSendsWindowContextBeforeTheEntriesNeedingIt(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	appendFollowEntries(t, server, sessionID,
		testItemEntry(1, &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "test-old-item"}}}),
		testItemEntry(2, &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "test-turn", Model: "test-model"}}}),
		testItemEntry(3, &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "test-reasoning"}}}),
		testReasoningDelta(4, "abc"), testEntry(5))
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 5}, Follow: true,
		View: &historypb.ViewFilter{WindowContext: true},
	})
	if window := follow.receive(); !slices.Equal(contextCursors(window), []uint64{2, 3, 4}) || window.GetThroughCursor() != 5 {
		t.Fatalf("want the open turn and its running item in a context frame through 5, received %v", window)
	}
	follow.wantCaughtUp(5)
	// A live entry naming an item from before the start comes after that item's ItemStarted.
	appendFollowEntries(t, server, sessionID, testItemEntry(6, &eventpb.Event{Observation: &eventpb.Event_ConversationReconciled{
		ConversationReconciled: &eventpb.ConversationReconciled{Items: []*eventpb.ItemRecovery{{ItemId: "test-old-item"}}},
	}}))
	if dependency := follow.receive(); !slices.Equal(contextCursors(dependency), []uint64{1}) || dependency.GetThroughCursor() != 5 {
		t.Fatalf("want the old item's ItemStarted in a context frame through 5, received %v", dependency)
	}
	follow.wantEntries(6)
	follow.wantCaughtUp(6)
}

func TestFollowSessionLeavesOutTheWindowAReaderHolds(t *testing.T) {
	server := newServer(t, time.Minute)
	sessionID, _ := server.record(t)
	appendFollowEntries(t, server, sessionID,
		testItemEntry(1, &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "test-old-item"}}}),
		testItemEntry(2, &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "test-turn", Model: "test-model"}}}),
		testItemEntry(3, &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: "test-reasoning"}}}),
		testReasoningDelta(4, "abc"), testEntry(5))
	follow := server.follow(t, &historypb.FollowSessionRequest{
		SessionId: sessionID.String(), Start: &historypb.FollowSessionRequest_AfterCursor{AfterCursor: 5}, Follow: true,
		View:       &historypb.ViewFilter{WindowContext: true, FollowItems: []*historypb.FollowedItem{{ItemId: "test-reasoning", HeldThroughCursor: 3}}},
		WindowHeld: true,
	})
	// Without the open turn and its running item: only what the reader asked to follow past its held cursor.
	if followed := follow.receive(); !slices.Equal(contextCursors(followed), []uint64{4}) || followed.GetThroughCursor() != 5 {
		t.Fatalf("want only the followed item's later delta in a context frame through 5, received %v", followed)
	}
	follow.wantCaughtUp(5)
	// The reader may not hold what a live entry depends on, so that still comes first.
	appendFollowEntries(t, server, sessionID, testItemEntry(6, &eventpb.Event{Observation: &eventpb.Event_ConversationReconciled{
		ConversationReconciled: &eventpb.ConversationReconciled{Items: []*eventpb.ItemRecovery{{ItemId: "test-old-item"}}},
	}}))
	if dependency := follow.receive(); !slices.Equal(contextCursors(dependency), []uint64{1}) || dependency.GetThroughCursor() != 5 {
		t.Fatalf("want the old item's ItemStarted in a context frame through 5, received %v", dependency)
	}
	follow.wantEntries(6)
	follow.wantCaughtUp(6)
}
