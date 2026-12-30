package rpc

import (
	"database/sql"
	"io"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/projection"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

type watching struct {
	t      *testing.T
	stream grpc.ServerStreamingClient[historypb.WatchSessionSummariesResponse]
}

func (s testServer) watch(t *testing.T, request *historypb.WatchSessionSummariesRequest) watching {
	t.Helper()
	stream, err := s.client.WatchSessionSummaries(callContext(t), request)
	if err != nil {
		t.Fatal(err)
	}
	return watching{t: t, stream: stream}
}

func (w watching) receive() *historypb.WatchSessionSummariesResponse {
	w.t.Helper()
	response, err := w.stream.Recv()
	if err != nil {
		w.t.Fatalf("the watch ended: %v", err)
	}
	return response
}

// opening returns the summaries the watch opens with, up to its caught_up.
func (w watching) opening() []*historypb.SessionSummary {
	w.t.Helper()
	var summaries []*historypb.SessionSummary
	for {
		response := w.receive()
		if response.GetCaughtUp() != nil {
			return summaries
		}
		if response.GetUpsert() == nil {
			w.t.Fatalf("want an upsert or caught_up while opening, received %v", response)
		}
		summaries = append(summaries, response.GetUpsert())
	}
}

func (w watching) wantReconnectAndCleanEnd() {
	w.t.Helper()
	if response := w.receive(); response.GetReconnectRequired() == nil {
		w.t.Fatalf("want reconnect_required, received %v", response)
	}
	if _, err := w.stream.Recv(); err != io.EOF {
		w.t.Fatalf("want the watch to end cleanly, received %v", err)
	}
}

func (s testServer) notifySummaries(t *testing.T) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), "SELECT pg_notify($1, '')", projection.ChannelSummaries); err != nil {
		t.Fatal(err)
	}
}

// blockSummaryReads holds the table until the test ends and returns the blocking backend's PID.
func blockSummaryReads(t *testing.T) (*sql.DB, int) {
	t.Helper()
	ctx := callContext(t)
	admin := postgres.Open(t, integrationDatabase.URL)
	tx, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	if _, err := tx.ExecContext(ctx, "LOCK TABLE session_history IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	return admin, postgres.BackendPID(t, ctx, tx)
}

func TestSummaryWatchRenewsDuringTheOpeningRead(t *testing.T) {
	server := newServer(t, 200*time.Millisecond)
	sessionID, _ := server.record(t)
	blockSummaryReads(t)
	// Sending caught_up would incorrectly report that the selected Session has no history.
	watch := server.watch(t, selectedWatch(everySummaryField(), sessionID.String()))
	watch.wantReconnectAndCleanEnd()
}

func TestSummaryWatchInterruptedDuringReread(t *testing.T) {
	for _, end := range []string{"drain", "database cancellation"} {
		t.Run(end, func(t *testing.T) {
			server := newServer(t, time.Hour)
			watch := server.watch(t, selectedWatch(everySummaryField(), uuid.NewString()))
			watch.opening()
			ctx := callContext(t)
			server.db.SetMaxOpenConns(1)
			reader := postgres.BackendPID(t, ctx, server.db)
			admin, blocker := blockSummaryReads(t)
			server.notifySummaries(t)
			postgres.WaitForBlocker(t, ctx, admin, reader, blocker)
			if end == "drain" {
				server.service.Drain()
				watch.wantReconnectAndCleanEnd()
				return
			}
			// PostgreSQL reports the same cancellation code for a statement stopped
			// independently of the lease. The watch must surface the failure.
			if _, err := admin.ExecContext(ctx, "SELECT pg_cancel_backend($1)", reader); err != nil {
				t.Fatal(err)
			}
			if _, err := watch.stream.Recv(); status.Code(err) != codes.Unavailable {
				t.Fatalf("watch ended with %v, want Unavailable", err)
			}
		})
	}
}

func TestIdleSummaryWatchRenewsOnDrain(t *testing.T) {
	server := newServer(t, time.Hour)
	watch := server.watch(t, selectedWatch(everySummaryField()))
	watch.opening()
	server.service.Drain()
	watch.wantReconnectAndCleanEnd()
}

func TestSelectedSummariesOpenWithUpsertsThenFollowChanges(t *testing.T) {
	server := newServer(t, time.Hour)
	sessionID, _ := server.record(t)
	missing := uuid.New()
	watch := server.watch(t, selectedWatch(everySummaryField(), sessionID.String(), missing.String()))
	if opening := watch.opening(); len(opening) != 1 || opening[0].GetSessionId() != sessionID.String() {
		t.Fatalf("opening: %v", opening)
	}
	if _, err := server.history.BindServiceWriter(t.Context(), missing, testWriter, testEnvironment, nil); err != nil {
		t.Fatal(err)
	}
	if next := watch.receive(); next.GetUpsert().GetSessionId() != missing.String() {
		t.Fatalf("update: %v", next)
	}
}

func TestSelectedSummariesRespectDelegatedReadScope(t *testing.T) {
	owner := &identitypb.Identity{Name: "watch-owner-" + uuid.NewString(), Uid: uuid.NewString()}
	other := &identitypb.Identity{Name: "watch-other-" + uuid.NewString(), Uid: uuid.NewString()}
	server, connect := newServiceAccessServer(t, time.Minute, callDeadline, nil, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, newLiveIdentities(owner, other))
	ownID := server.recordAs(t, owner)
	otherID := server.recordAs(t, other)
	stream, err := connect(t, peertls.ActionsURI).WatchSessionSummaries(serviceDelegatedIdentity(t, owner), selectedWatch(everySummaryField(), ownID.String(), otherID.String()))
	if err != nil {
		t.Fatal(err)
	}
	if got := (watching{t: t, stream: stream}).opening(); len(got) != 1 || got[0].GetSessionId() != ownID.String() {
		t.Fatalf("opening exposes wrong scope: %v", got)
	}
}

func TestSummaryWatchesRequireASelection(t *testing.T) {
	server := newServer(t, time.Hour)
	stream := server.watch(t, &historypb.WatchSessionSummariesRequest{})
	if _, err := stream.stream.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("got %v, want InvalidArgument", err)
	}
}

func selectedWatch(fields *fieldmaskpb.FieldMask, sessionIDs ...string) *historypb.WatchSessionSummariesRequest {
	return &historypb.WatchSessionSummariesRequest{Selected: &historypb.SelectedSessionSummaries{SessionIds: sessionIDs, FieldMask: fields}}
}

// everySummaryField is a field set naming every SessionSummary field, for a watch that wants whole summaries.
func everySummaryField() *fieldmaskpb.FieldMask {
	fields := (&historypb.SessionSummary{}).ProtoReflect().Descriptor().Fields()
	paths := make([]string, 0, fields.Len())
	for i := range fields.Len() {
		paths = append(paths, string(fields.Get(i).Name()))
	}
	return &fieldmaskpb.FieldMask{Paths: paths}
}

func TestSelectedSummariesWithAFieldSetCarryOnlyThoseFields(t *testing.T) {
	server := newServer(t, time.Hour)
	sessionID, _ := server.record(t)
	appendFollowEntries(t, server, sessionID, testEntry(1))
	full := server.watch(t, selectedWatch(everySummaryField(), sessionID.String())).opening()
	narrow := server.watch(t, selectedWatch(&fieldmaskpb.FieldMask{Paths: []string{"committed_cursor"}}, sessionID.String())).opening()
	if len(full) != 1 || full[0].GetCommittedCursor() == 0 {
		t.Fatalf("the whole summary must have a cursor to reduce to: %v", full)
	}
	want := &historypb.SessionSummary{SessionId: sessionID.String(), CommittedCursor: full[0].GetCommittedCursor()}
	if len(narrow) != 1 || !proto.Equal(narrow[0], want) {
		t.Fatalf("got %v, want %v", narrow, want)
	}
}

func TestSelectedSummariesWithAFieldSetSendNothingForChangesOutsideIt(t *testing.T) {
	server := newServer(t, time.Hour)
	changing, _ := server.record(t)
	later := uuid.New()
	ids := []string{changing.String(), later.String()}
	everything := server.watch(t, selectedWatch(everySummaryField(), ids...))
	// No fold runs in this server, so appending moves the committed cursor but never the folded one.
	foldOnly := server.watch(t, selectedWatch(&fieldmaskpb.FieldMask{Paths: []string{"folded_through"}}, ids...))
	everything.opening()
	foldOnly.opening()

	appendFollowEntries(t, server, changing, testEntry(1))
	server.notifySummaries(t)
	if got := everything.receive().GetUpsert(); got.GetSessionId() != changing.String() || got.GetCommittedCursor() == 0 {
		t.Fatalf("the unreduced watch must see the append: %v", got)
	}
	// The next frame the reduced watch sends is for a Session that appears, not for the append before it.
	if _, err := server.history.BindServiceWriter(t.Context(), later, testWriter, testEnvironment, nil); err != nil {
		t.Fatal(err)
	}
	if got := foldOnly.receive().GetUpsert(); got.GetSessionId() != later.String() {
		t.Fatalf("a change outside the field set sent %v", got)
	}
}

func TestSelectedSummariesRefuseAFieldSetOfUnknownPaths(t *testing.T) {
	server := newServer(t, time.Hour)
	stream := server.watch(t, selectedWatch(&fieldmaskpb.FieldMask{Paths: []string{"no_such_field"}}, uuid.NewString()))
	if _, err := stream.stream.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("got %v, want InvalidArgument", err)
	}
}

func TestSelectedSummariesRefuseAnEmptyFieldSet(t *testing.T) {
	server := newServer(t, time.Hour)
	stream := server.watch(t, selectedWatch(nil, uuid.NewString()))
	if _, err := stream.stream.Recv(); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("got %v, want InvalidArgument", err)
	}
}
