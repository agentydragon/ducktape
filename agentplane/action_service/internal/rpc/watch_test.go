package rpc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
)

type setStream = grpc.ServerStreamingClient[action_servicepb.WatchActionRequestsResponse]

func (s *served) watchSet(t *testing.T, token string, states ...action_servicepb.ActionState) setStream {
	t.Helper()
	stream, err := s.client.WatchActionRequests(as(t, token), &action_servicepb.WatchActionRequestsRequest{State: states})
	if err != nil {
		t.Fatal(err)
	}
	return stream
}

func wantUpsert(t *testing.T, stream setStream, request store.ActionRequest, state action_servicepb.ActionState) {
	t.Helper()
	if got := grpcstream.Upsert(t, stream); got.GetId() != request.ID.String() || got.GetState() != state {
		t.Errorf("upsert of %s in %v, want %s in %v", got.GetId(), got.GetState(), request.ID, state)
	}
}

// claim reserves the allowed request's Execution, which moves it to dispatching.
func (s *served) claim(t *testing.T, request store.ActionRequest) *store.ExecutionClaim {
	t.Helper()
	claim, err := s.store.ClaimExecution(t.Context(), request.ID, "test-executor", time.Minute, func(store.ActionIdentity) bool { return true })
	if err != nil || claim == nil {
		t.Fatalf("claim: %v, %v", claim, err)
	}
	return claim
}

// execute runs the allowed request's Execution to the outcome, as an executor would.
func (s *served) execute(t *testing.T, request store.ActionRequest, outcome store.ExecutionOutcome) {
	t.Helper()
	claim := s.claim(t, request)
	if _, err := s.store.MarkRunning(t.Context(), request.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.store.FinishExecution(t.Context(), request.ID, claim.Lease, outcome); err != nil {
		t.Fatal(err)
	}
}

const pending = action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING

func TestASetWatchSendsTheFilteredSetInBoundedChunksThenEachChange(t *testing.T) {
	s := serve(t)
	want := map[string]bool{}
	for i := range snapshotChunk + 1 {
		want[s.submit(t, s.caller, fmt.Sprintf("test-pending-%d", i)).ID.String()] = true
	}
	s.decide(t, s.submit(t, s.caller, "test-denied"), store.VerdictDeny)
	stream := s.watchSet(t, callerCertificate, pending)
	chunks := grpcstream.Snapshot(t, stream)
	got := map[string]bool{}
	for _, chunk := range chunks {
		if len(chunk.GetActionRequests()) > snapshotChunk {
			t.Errorf("a chunk of %d requests", len(chunk.GetActionRequests()))
		}
		for _, request := range chunk.GetActionRequests() {
			got[request.GetId()] = true
		}
	}
	if len(chunks) != 2 || !maps.Equal(got, want) {
		t.Errorf("%d chunks of %d requests, want 2 of the %d pending", len(chunks), len(got), len(want))
	}

	entered := s.submit(t, s.caller, "test-entered")
	wantUpsert(t, stream, entered, pending)
	left := s.decide(t, entered, store.VerdictAllow)
	// A request that leaves the set arrives in its new state, and no more of its changes follow.
	wantUpsert(t, stream, left, action_servicepb.ActionState_ACTION_STATE_ALLOWED)
	s.claim(t, left)
	sentinel := s.submit(t, s.caller, "test-sentinel")
	wantUpsert(t, stream, sentinel, pending)
}

func TestAnEmptySetCompletesItsSnapshotAlone(t *testing.T) {
	s := serve(t)
	s.submit(t, s.caller, "test-pending")
	stream := s.watchSet(t, s.operatorToken, action_servicepb.ActionState_ACTION_STATE_CANCELLED)
	if frame := grpcstream.Recv(t, stream); frame.GetSnapshotComplete() == nil {
		t.Errorf("first frame %v, want snapshot_complete", frame)
	}
}

func TestASetWatchShowsOnlyWhatItsPrincipalMayRead(t *testing.T) {
	s := serve(t)
	own := s.submit(t, s.caller, "test-own")
	foreign := s.submit(t, s.otherCaller, "test-foreign")
	callers := s.watchSet(t, callerCertificate)
	readers := s.watchSet(t, readerCertificate)
	if chunks := grpcstream.Snapshot(t, callers); len(chunks) != 1 || !slices.Equal(orderedIDs(chunks[0].GetActionRequests()), []string{own.ID.String()}) {
		t.Errorf("the caller's snapshot: %v", chunks)
	}
	if chunks := grpcstream.Snapshot(t, readers); len(chunks) != 1 || !slices.Equal(requestIDs(chunks[0].GetActionRequests()), idsOf(own, foreign)) {
		t.Errorf("the reader's snapshot: %v", chunks)
	}
	foreignChange := s.decide(t, foreign, store.VerdictDeny)
	wantUpsert(t, readers, foreignChange, action_servicepb.ActionState_ACTION_STATE_DENIED)
	sentinel := s.submit(t, s.caller, "test-sentinel")
	wantUpsert(t, callers, sentinel, pending)
}

func TestAWatchEndsWhenItsCredentialOrIdentityBindingIsRevoked(t *testing.T) {
	s := serve(t)
	unboundWatch := s.watchSet(t, callerCertificate)
	revokedWatch := s.watchSet(t, otherCertificate)
	grpcstream.Snapshot(t, unboundWatch)
	grpcstream.Snapshot(t, revokedWatch)
	s.removeCallerBinding(t)
	s.submit(t, s.caller, "test-after-binding-removal")
	grpcstream.WantEnd(t, "an unbound Identity's watch", unboundWatch, codes.Unauthenticated)
	s.revokeCertificate(t, otherCertificate)
	grpcstream.WantEnd(t, "a revoked credential's idle watch", revokedWatch, codes.Unauthenticated)

	// An operator token past its expiry, but within the clock skew for a few seconds more.
	lapsing := s.issuer.Token(t, map[string]any{"exp": time.Now().Add(-operatorClockSkew + 5*time.Second).Unix()})
	request := s.submit(t, s.caller, "test-watched")
	receipt, err := s.client.WatchActionRequest(as(t, lapsing), &action_servicepb.WatchActionRequestRequest{RequestId: request.ID.String()})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Recv(t, receipt)
	grpcstream.WantEnd(t, "a lapsed operator token's watch", receipt, codes.Unauthenticated)
}

func TestDrainingRenewsASetWatchAndEndsAReceiptWatch(t *testing.T) {
	s := serve(t)
	request := s.submit(t, s.caller, "test-watched")
	set := s.watchSet(t, s.operatorToken)
	grpcstream.Snapshot(t, set)
	receipt, err := s.client.WatchActionRequest(as(t, callerCertificate), &action_servicepb.WatchActionRequestRequest{RequestId: request.ID.String()})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Recv(t, receipt)
	s.gate.Drain()
	if frame := grpcstream.Recv(t, set); frame.GetReconnectRequired() == nil {
		t.Errorf("frame %v, want reconnect_required", frame)
	}
	grpcstream.WantEnd(t, "the set watch after reconnect_required", set, codes.OK)
	grpcstream.WantEnd(t, "the receipt watch", receipt, codes.Unavailable)
}

func TestAWatchOutlivesTheNotificationConnectionAndReadsWhatChangedUnannounced(t *testing.T) {
	s := serve(t)
	request := s.submit(t, s.caller, "test-watched")
	set := s.watchSet(t, s.operatorToken, pending)
	grpcstream.Snapshot(t, set)
	receipt, err := s.client.WatchActionRequest(as(t, callerCertificate), &action_servicepb.WatchActionRequestRequest{RequestId: request.ID.String()})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Recv(t, receipt)
	// A change no notification announces, then a dropped LISTEN connection: only the wakeup after it reconnects
	// can show the change.
	if _, err := s.db.ExecContext(t.Context(), `UPDATE action_request SET version = version + 1 WHERE id = $1`, request.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE application_name = $1 AND datname = current_database()`, updatesConnection); err != nil {
		t.Fatal(err)
	}
	if got := grpcstream.Upsert(t, set); got.GetId() != request.ID.String() || got.GetVersion() != request.Version+1 {
		t.Errorf("upsert %v, want version %d of %s", got, request.Version+1, request.ID)
	}
	if got, err := receipt.Recv(); err != nil || got.GetActionRequest().GetVersion() != request.Version+1 {
		t.Errorf("receipt %v, %v; want version %d", got, err, request.Version+1)
	}
}

func TestAReceiptWatchSendsEachChangeUntilItsConditionHolds(t *testing.T) {
	s := serve(t)
	watch := func(request store.ActionRequest, until action_servicepb.WatchUntil) grpc.ServerStreamingClient[action_servicepb.WatchActionRequestResponse] {
		t.Helper()
		stream, err := s.client.WatchActionRequest(as(t, callerCertificate), &action_servicepb.WatchActionRequestRequest{RequestId: request.ID.String(), Until: until})
		if err != nil {
			t.Fatal(err)
		}
		return stream
	}
	decided := s.submit(t, s.caller, "test-decision")
	decision := watch(decided, action_servicepb.WatchUntil_WATCH_UNTIL_DECISION)
	if got := grpcstream.Recv(t, decision).GetActionRequest(); got.GetState() != pending {
		t.Errorf("first frame in %v", got.GetState())
	}
	s.decide(t, decided, store.VerdictAllow)
	if got := grpcstream.Recv(t, decision).GetActionRequest(); got.GetState() != action_servicepb.ActionState_ACTION_STATE_ALLOWED {
		t.Errorf("decided frame in %v", got.GetState())
	}
	grpcstream.WantEnd(t, "a watch until the decision", decision, codes.OK)

	executed := s.submit(t, s.caller, "test-terminal")
	terminal := watch(executed, action_servicepb.WatchUntil_WATCH_UNTIL_UNSPECIFIED)
	last := grpcstream.Recv(t, terminal).GetActionRequest()
	s.execute(t, s.decide(t, executed, store.VerdictAllow), store.ExecutionOutcome{State: store.ExecutionSucceeded})
	// Changes in quick succession may arrive as one frame; each frame is newer than the last.
	for last.GetState() != action_servicepb.ActionState_ACTION_STATE_SUCCEEDED {
		next := grpcstream.Recv(t, terminal).GetActionRequest()
		if next.GetVersion() <= last.GetVersion() {
			t.Fatalf("version %d after %d", next.GetVersion(), last.GetVersion())
		}
		last = next
	}
	grpcstream.WantEnd(t, "a watch until a terminal state", terminal, codes.OK)

	// A receipt that already holds the condition is the only frame.
	denied := s.decide(t, s.submit(t, s.caller, "test-denied"), store.VerdictDeny)
	done := watch(denied, action_servicepb.WatchUntil_WATCH_UNTIL_TERMINAL)
	if got := grpcstream.Recv(t, done).GetActionRequest(); got.GetState() != action_servicepb.ActionState_ACTION_STATE_DENIED {
		t.Errorf("frame in %v", got.GetState())
	}
	grpcstream.WantEnd(t, "a watch of a finished request", done, codes.OK)
}

func TestAWatchOfWhatTheCallerMayNotReadOrCannotNameFails(t *testing.T) {
	s := serve(t)
	foreign := s.submit(t, s.otherCaller, "test-foreign")
	for name, tc := range map[string]struct {
		request *action_servicepb.WatchActionRequestRequest
		code    codes.Code
	}{
		"another caller's request":        {&action_servicepb.WatchActionRequestRequest{RequestId: foreign.ID.String()}, codes.NotFound},
		"a request ID that is not a UUID": {&action_servicepb.WatchActionRequestRequest{RequestId: "test-not-a-uuid"}, codes.InvalidArgument},
		"an undefined condition":          {&action_servicepb.WatchActionRequestRequest{RequestId: foreign.ID.String(), Until: 99}, codes.InvalidArgument},
	} {
		stream, err := s.client.WatchActionRequest(as(t, callerCertificate), tc.request)
		if err != nil {
			t.Fatal(err)
		}
		grpcstream.WantEnd(t, name, stream, tc.code)
	}
	set := s.watchSet(t, callerCertificate, action_servicepb.ActionState_ACTION_STATE_UNSPECIFIED)
	grpcstream.WantEnd(t, "a set watch of an unspecified state", set, codes.InvalidArgument)
}

func TestTheHTTPFacadeStreamsAWatchAsLinesOfJSON(t *testing.T) {
	s := serve(t)
	denied := s.decide(t, s.submit(t, s.caller, "test-denied"), store.VerdictDeny)
	call, err := http.NewRequestWithContext(as(t, callerCertificate), http.MethodGet,
		s.facadeURL(callerCertificate)+"/v1/action-requests/"+denied.ID.String()+":watch?until=WATCH_UNTIL_DECISION", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(call)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	lines := bufio.NewScanner(response.Body)
	var got []*action_servicepb.WatchActionRequestResponse
	for lines.Scan() {
		var line struct {
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			t.Fatalf("line %s: %v", lines.Bytes(), err)
		}
		frame := &action_servicepb.WatchActionRequestResponse{}
		if err := protojson.Unmarshal(line.Result, frame); err != nil {
			t.Fatal(err)
		}
		got = append(got, frame)
	}
	if response.StatusCode != http.StatusOK || len(got) != 1 || got[0].GetActionRequest().GetId() != denied.ID.String() {
		t.Errorf("%d %v", response.StatusCode, got)
	}
}
