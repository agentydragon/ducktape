package sessionstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/httpbody"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	workloadauth "github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

var fixturePaging = historyexport.Paging{PageEntries: 16, PagesPerTurn: 16}

type fixtureHistory struct {
	serviceSVID bool
	ingresspb.UnimplementedSessionJournalIngressServer
	mu                  sync.Mutex
	entries             map[uint64]*eventlogpb.EventEntry
	cursor              uint64
	initialACK          *uint64
	loseAcknowledgement bool
	httpBodyHandoff     bool
	onEntry             func() error
	snapshots           []*sessionpb.Attached
	received            chan uint64
}

func (h *fixtureHistory) Push(stream grpc.BidiStreamingServer[ingresspb.PushFrame, ingresspb.Acknowledgement]) error {
	md, _ := metadata.FromIncomingContext(stream.Context())
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	announcement := first.GetSamplerAnnounce()
	if announcement == nil {
		return status.Error(codes.InvalidArgument, "missing announcement")
	}
	identity := announcement.GetSession().GetExecutionIdentity()
	authorization := md.Get("authorization")
	delegations := md.Get(workloadauth.DelegationMetadataKey)
	if identity == nil || identity.GetName() == "" || identity.GetUid() == "" {
		return status.Error(codes.Unauthenticated, "fixture announcement has no execution Identity")
	}
	authenticated := len(authorization) == 1 && authorization[0] == workloadauth.DelegatedScheme+" test-history-token"
	if h.serviceSVID {
		authenticated = len(authorization) == 0
	}
	if !authenticated || len(delegations) != 1 {
		return status.Error(codes.Unauthenticated, "fixture delegated service bearer refused")
	}
	envelope := new(delegationpb.Delegation)
	if err := proto.Unmarshal([]byte(delegations[0]), envelope); err != nil || !proto.Equal(envelope.GetIdentity(), identity) {
		return status.Error(codes.Unauthenticated, "fixture delegated Identity mismatch")
	}
	if _, err := workloadauth.MarshalDelegation(envelope); err != nil {
		return status.Error(codes.Unauthenticated, "fixture invalid delegation envelope")
	}
	provenance, ok := envelope.GetProvenance().(*delegationpb.Delegation_Session)
	if !ok || provenance.Session.GetSessionId() != announcement.GetSession().GetSessionId() {
		return status.Error(codes.Unauthenticated, "fixture delegated Session provenance mismatch")
	}
	h.mu.Lock()
	cursor, handoff := h.cursor, h.httpBodyHandoff
	if h.initialACK != nil {
		cursor = *h.initialACK
	}
	h.mu.Unlock()
	if err := stream.Send(&ingresspb.Acknowledgement{Cursor: cursor, HttpBodyHandoff: handoff}); err != nil {
		return err
	}
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			h.mu.Lock()
			h.snapshots = append(h.snapshots, proto.CloneOf(announcement.Session))
			h.mu.Unlock()
			return nil
		}
		if err != nil {
			return err
		}
		if entry := frame.GetEntry(); entry != nil {
			h.mu.Lock()
			if entry.GetCursor() <= h.cursor {
				previous := h.entries[entry.GetCursor()]
				h.mu.Unlock()
				if !proto.Equal(previous, entry) {
					return status.Error(codes.DataLoss, "replay changed")
				}
				continue
			}
			if entry.GetCursor() != h.cursor+1 {
				h.mu.Unlock()
				return status.Error(codes.DataLoss, "cursor gap")
			}
			h.entries[entry.GetCursor()] = proto.CloneOf(entry)
			h.cursor = entry.GetCursor()
			hook := h.onEntry
			h.onEntry = nil
			h.mu.Unlock()
			if hook != nil {
				if err := hook(); err != nil {
					return err
				}
			}
			select {
			case h.received <- entry.GetCursor():
			case <-stream.Context().Done():
				return stream.Context().Err()
			}
		}
		if frame.GetHeartbeat() != nil {
			h.mu.Lock()
			cursor := h.cursor
			lose := h.loseAcknowledgement
			h.loseAcknowledgement = false
			h.mu.Unlock()
			if lose {
				return status.Error(codes.Unavailable, "fixture lost acknowledgement")
			}
			if err := stream.Send(&ingresspb.Acknowledgement{Cursor: cursor, HttpBodyHandoff: handoff}); err != nil {
				return err
			}
		}
	}
}

func startFixtureHistory(t *testing.T, h *fixtureHistory) (string, string) {
	t.Helper()
	server := grpc.NewServer()
	ingresspb.RegisterSessionJournalIngressServer(server, h)
	target := grpcserver.Serve(t, server)
	tokenFile := filepath.Join(t.TempDir(), "history-token")
	if err := os.WriteFile(tokenFile, []byte("test-history-token"), 0600); err != nil {
		t.Fatal(err)
	}
	return target, tokenFile
}

func exportFixtureSession(t *testing.T, store *Store) *Session {
	t.Helper()
	session, err := openStoreSession(t, store, &sessionconfig.Configuration{
		SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "test-model"},
		Executor: &identitypb.SandboxDestination{Owner: &identitypb.ServiceAccount{Namespace: "test", Name: "executor"}, Target: &identitypb.EnvironmentTarget{Namespace: "test", Name: "test-executor", Uid: uuid.NewString()}}, ExpectedIncarnationUid: uuid.NewString(),
	}, "test-account-uid", protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

func admitExportEvent(ctx context.Context, store *Store, id string, index int) error {
	_, err := store.Admit(ctx, id, &commandpb.Command{CommandId: fmt.Sprintf("command-%d", index), Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "test input"}}}, "test-account-uid", nil)
	return err
}

func TestExportSnapshotDescribesTheSameCursorItReturns(t *testing.T) {
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	if err := admitExportEvent(t.Context(), store, session.ID, 0); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.ExportSnapshot(t.Context(), session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Cursor != snapshot.Description.GetAttached().GetLastCursor() {
		t.Fatalf("snapshot cursor=%d but described cursor=%d", snapshot.Cursor, snapshot.Description.GetAttached().GetLastCursor())
	}
}

func TestPendingExportPageDistinguishesFreshActiveTurnAndTerminalWork(t *testing.T) {
	ctx := t.Context()
	const target = "test-history"
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	owner, err := store.Claim(ctx, session.ConversationID, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := admitExportEvent(ctx, store, session.ID, 0); err != nil {
		t.Fatal(err)
	}
	turn, err := store.NextCommand(ctx, owner, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	expectPending := func(checkpoint uint64, turnID string) {
		t.Helper()
		cursor, err := store.CurrentCursor(ctx, session.ID)
		if err != nil {
			t.Fatal(err)
		}
		pending, err := store.PendingSessions(ctx, target, "", 1, false)
		if err != nil {
			t.Fatal(err)
		}
		want := historyexport.PendingSession{ID: session.ID, Entries: int(cursor - checkpoint), CoalesceTurn: turnID}
		if len(pending) != 1 || pending[0] != want {
			t.Fatalf("pending=%v, want [%v]", pending, want)
		}
	}
	expectPending(0, "")
	if err := store.CommitCheckpoint(ctx, session.ID, target, session.Cursor); err != nil {
		t.Fatal(err)
	}
	expectPending(session.Cursor, turn.ID)
	if err := store.FinishCommand(ctx, owner, session.ID, turn.ID, TurnDone); err != nil {
		t.Fatal(err)
	}
	expectPending(session.Cursor, "")
}

func TestHistoryExportBacklogCountsEntriesAfterDestinationCheckpoint(t *testing.T) {
	store := newTestStore(t)
	first := exportFixtureSession(t, store)
	second := exportFixtureSession(t, store)
	for _, id := range []string{first.ID, first.ID, second.ID} {
		if err := admitExportEvent(t.Context(), store, id, 0); err != nil {
			t.Fatal(err)
		}
	}
	firstCursor, err := store.CurrentCursor(t.Context(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	secondCursor, err := store.CurrentCursor(t.Context(), second.ID)
	if err != nil {
		t.Fatal(err)
	}
	allEntries := int64(firstCursor + secondCursor)
	backlog, err := store.HistoryExportBacklog(t.Context(), "history")
	if err != nil {
		t.Fatal(err)
	}
	if backlog != (ExportBacklog{PendingSessions: 2, PendingEntries: allEntries}) {
		t.Fatalf("initial backlog = %+v, want two Sessions and %d entries", backlog, allEntries)
	}
	if err := store.CommitCheckpoint(t.Context(), first.ID, "history", 1); err != nil {
		t.Fatal(err)
	}
	backlog, err = store.HistoryExportBacklog(t.Context(), "history")
	if err != nil {
		t.Fatal(err)
	}
	if backlog != (ExportBacklog{PendingSessions: 2, PendingEntries: allEntries - 1}) {
		t.Fatalf("partial backlog = %+v, want two Sessions and %d entries", backlog, allEntries-1)
	}
	if err := store.CommitCheckpoint(t.Context(), first.ID, "history", firstCursor); err != nil {
		t.Fatal(err)
	}
	backlog, err = store.HistoryExportBacklog(t.Context(), "history")
	if err != nil {
		t.Fatal(err)
	}
	if backlog != (ExportBacklog{PendingSessions: 1, PendingEntries: int64(secondCursor)}) {
		t.Fatalf("completed backlog = %+v, want one Session and %d entries", backlog, secondCursor)
	}
	empty, err := store.HistoryExportBacklog(t.Context(), "")
	if err != nil || empty != (ExportBacklog{}) {
		t.Fatalf("unconfigured History target backlog = %+v, err = %v", empty, err)
	}
}

func TestCommitCheckpointWhileConversationLocked(t *testing.T) {
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	ownerTx, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ownerTx.Rollback()
	var lockedID string
	if err := ownerTx.QueryRowContext(t.Context(), `SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE`,
		session.ConversationID).Scan(&lockedID); err != nil {
		t.Fatal(err)
	}

	// Hold the row through the first insert, an advance and a late acknowledgement.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const target = "history"
	for _, cursor := range []uint64{1, 3, 2} {
		if err := store.CommitCheckpoint(ctx, session.ID, target, cursor); err != nil {
			t.Fatalf("commit checkpoint %d with conversation locked: %v", cursor, err)
		}
	}
	checkpoint, err := store.Checkpoint(ctx, session.ID, target)
	if err != nil || checkpoint == nil {
		t.Fatalf("read checkpoint: cursor=%v err=%v", checkpoint, err)
	}
	if *checkpoint != 3 {
		t.Fatalf("checkpoint after late acknowledgement=%d, want 3", *checkpoint)
	}
}

func TestCommitCheckpointMissingSession(t *testing.T) {
	store := newTestStore(t)
	if err := store.CommitCheckpoint(t.Context(), uuid.NewString(), "history", 1); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("commit checkpoint for missing session: got %v, want ErrMissing", err)
	}
}

func TestHistoryExportReconcilesLostAcknowledgementAndConcurrentCommits(t *testing.T) {
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	const sealAt = 64
	for cursor := session.Cursor; cursor < sealAt-1; cursor++ {
		if err := admitExportEvent(t.Context(), store, session.ID, int(cursor)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CompactJournal(t.Context(), session.ID, true); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1`, session.ID); count == 0 {
		t.Fatal("export fixture produced no event blocks")
	}
	history := &fixtureHistory{entries: map[uint64]*eventlogpb.EventEntry{}, loseAcknowledgement: true, received: make(chan uint64, 1024)}
	history.onEntry = func() error {
		if err := admitExportEvent(t.Context(), store, session.ID, sealAt); err != nil {
			return err
		}
		_, err := store.CompactJournal(t.Context(), session.ID, true)
		return err
	}
	target, token := startFixtureHistory(t, history)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := historyexport.ExportSession(ctx, store, session.ID, target, token, nil, fixturePaging); err == nil {
		t.Fatal("first export did not observe the lost acknowledgement")
	}
	if err := historyexport.ExportSession(ctx, store, session.ID, target, token, nil, fixturePaging); err != nil {
		t.Fatal(err)
	}
	current, err := store.GetSession(ctx, session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := store.Checkpoint(ctx, session.ID, target)
	if err != nil || checkpoint == nil || *checkpoint != current.Cursor {
		t.Fatalf("checkpoint=%v cursor=%v err=%v", checkpoint, current.Cursor, err)
	}
	expected, err := store.Events(ctx, session.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	history.mu.Lock()
	for _, entry := range expected {
		if !proto.Equal(history.entries[entry.GetCursor()], entry) {
			t.Errorf("event %d changed", entry.GetCursor())
		}
	}
	if len(history.entries) != len(expected) {
		t.Errorf("entries=%d expected=%d", len(history.entries), len(expected))
	}
	if len(history.snapshots) == 0 || history.snapshots[len(history.snapshots)-1].GetLastCursor() != current.Cursor {
		t.Error("final announcement snapshot missing")
	}
	history.mu.Unlock()
	if _, err := store.DB().ExecContext(ctx, "DELETE FROM sampler_export_checkpoint"); err != nil {
		t.Fatal(err)
	}
	if err := historyexport.ExportSession(ctx, store, session.ID, target, token, nil, fixturePaging); err != nil {
		t.Fatal(err)
	}
	checkpoint, err = store.Checkpoint(ctx, session.ID, target)
	if err != nil || checkpoint == nil || *checkpoint != current.Cursor {
		t.Fatalf("reconciled checkpoint=%v err=%v", checkpoint, err)
	}
}

func TestHistoryExporterWakesForAnotherWriterAndListenerReconnect(t *testing.T) {
	store, databaseURL := newTestStoreWithDSN(t)
	session := exportFixtureSession(t, store)
	history := &fixtureHistory{entries: map[uint64]*eventlogpb.EventEntry{}, received: make(chan uint64, 1024)}
	target, token := startFixtureHistory(t, history)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	dsn := postgres.URLWithApplicationName(t, databaseURL, "central-sampler-export-fixture")
	hub, err := wakeups.Listen(ctx, dsn.String(), OutboxChannel)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	stopped := make(chan error, 1)
	go func() {
		stopped <- historyexport.Run(ctx, store, target, token, OutboxChannel, hub, nil, fixturePaging)
	}()
	defer func() {
		cancel()
		if err := <-stopped; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("exporter stopped: %v", err)
		}
	}()
	await := func(expected uint64) {
		t.Helper()
		for {
			select {
			case cursor := <-history.received:
				if cursor >= expected {
					return
				}
			case <-ctx.Done():
				t.Fatal("History did not receive committed event")
			}
		}
	}
	await(session.Cursor)
	for i := 0; i < 2; i++ {
		if i == 1 {
			if _, err := store.DB().ExecContext(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name='central-sampler-export-fixture'"); err != nil {
				t.Fatal(err)
			}
		}
		// A separate Store represents another replica committing during an idle or disconnected LISTEN.
		writer := New(store.DB(), 30*time.Second, nil)
		if err := admitExportEvent(ctx, writer, session.ID, i); err != nil {
			t.Fatal(err)
		}
		current, err := store.GetSession(ctx, session.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		await(current.Cursor)
	}
}

func TestHistoryExporterRotatesOneSessionAcrossFiniteQuanta(t *testing.T) {
	store, databaseURL := newTestStoreWithDSN(t)
	session := exportFixtureSession(t, store)
	// Leave a full quantum for the replacement exporter to drain after the direct first turn.
	paging := historyexport.Paging{PageEntries: 7, PagesPerTurn: 3}
	eventsBeyondTwoQuanta := 2*paging.PageEntries*paging.PagesPerTurn + 1
	for i := 0; i < eventsBeyondTwoQuanta; i++ {
		if err := admitExportEvent(t.Context(), store, session.ID, i); err != nil {
			t.Fatal(err)
		}
	}
	current, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	history := &fixtureHistory{entries: map[uint64]*eventlogpb.EventEntry{}, received: make(chan uint64, 1024)}
	target, token := startFixtureHistory(t, history)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := historyexport.ExportSession(ctx, store, session.ID, target, token, nil, paging); err != nil {
		t.Fatal(err)
	}
	history.mu.Lock()
	if got, want := history.cursor, uint64(paging.PageEntries*paging.PagesPerTurn); got != want {
		t.Errorf("first quantum cursor=%d, want %d", got, want)
	}
	if len(history.snapshots) == 0 || !proto.Equal(history.snapshots[0].GetExecutionIdentity(), fixtureExecutionIdentity()) {
		t.Errorf("export announcement identity=%v, want %v", history.snapshots, fixtureExecutionIdentity())
	}
	history.mu.Unlock()
	// The first quantum makes durable remote progress without finishing the
	// announced snapshot. A replacement process must still find this Session.
	checkpoint, err := store.Checkpoint(ctx, session.ID, target)
	if err != nil || checkpoint != nil {
		t.Fatalf("partial quantum checkpoint=%v err=%v", checkpoint, err)
	}
	pending, err := store.PendingSessions(ctx, target, "", 16, false)
	if err != nil || len(pending) != 1 || pending[0].ID != session.ID {
		t.Fatalf("partial quantum pending=%v err=%v", pending, err)
	}
	hub, err := wakeups.Listen(ctx, databaseURL, OutboxChannel)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- historyexport.Run(ctx, store, target, token, OutboxChannel, hub, nil, paging) }()
	defer func() {
		cancel()
		if err := <-stopped; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("exporter stopped: %v", err)
		}
	}()
	for {
		select {
		case cursor := <-history.received:
			if cursor == current.Cursor {
				return
			}
		case <-ctx.Done():
			t.Fatal("finite quantum prevented later evidence from draining")
		}
	}
}

func TestHTTPBodiesWaitForDurableHandoff(t *testing.T) {
	history := &fixtureHistory{entries: map[uint64]*eventlogpb.EventEntry{}, received: make(chan uint64, 1024)}
	target, token := startFixtureHistory(t, history)
	store := newTestStore(t)
	store.httpBodyReleaseTarget = target
	store.httpBodyDeleteBatch = 1
	session := exportFixtureSession(t, store)
	ctx := t.Context()
	owner := claim(t, store, session)
	intent, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.CurrentCursor(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	store.eventBlockV2Writes = true
	// The provider read appends two references and a progress event.
	store.eventBlockProfile = eventblock.DefaultProfile(int(before) + 3)
	traceLiveJournalInserts(t, store)
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intent}
	frame := protocol.WireBytes{Bytes: bytes.Repeat([]byte{0, 0xff, 'x'}, BoundaryBytes/2)}
	if err := evidence.Record(ctx, frame, false); err != nil {
		t.Fatal(err)
	}
	assertLiveJournalInserts(t, store)
	read := func() []*eventlogpb.EventEntry {
		t.Helper()
		entries, err := store.Events(ctx, session.ID, 0, 64)
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	checkPending := func(want int) {
		t.Helper()
		if n := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_http_body WHERE session_id=$1`, session.ID); n != want {
			t.Fatalf("pending bodies=%d, want %d", n, want)
		}
	}
	checkPending(2)
	rows, err := store.DB().QueryContext(ctx, `SELECT payload,payload_format,original_bytes FROM sampler_http_body
		WHERE session_id=$1 ORDER BY sequence`, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	fragmentIndex := 0
	for rows.Next() {
		var stored []byte
		var format httpbody.Format
		var originalBytes int
		if err := rows.Scan(&stored, &format, &originalBytes); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		start := fragmentIndex * BoundaryBytes
		end := min(start+BoundaryBytes, len(frame.Bytes))
		if start >= len(frame.Bytes) || originalBytes != end-start {
			rows.Close()
			t.Fatalf("stored fragment %d declares %d bytes, want %d", fragmentIndex, originalBytes, end-start)
		}
		if format != httpbody.Zstd {
			rows.Close()
			t.Fatalf("fragment %d stored as %q", fragmentIndex, format)
		}
		decoded, err := httpbody.Decode(stored, format, originalBytes)
		if err != nil || !bytes.Equal(decoded, frame.Bytes[start:end]) {
			rows.Close()
			t.Fatalf("stored fragment %d did not decode to the HTTP response bytes: %v", fragmentIndex, err)
		}
		if bytes.Equal(stored, frame.Bytes[start:end]) || len(stored) >= originalBytes {
			rows.Close()
			t.Fatalf("stored fragment %d is not compressed: stored=%d original=%d", fragmentIndex, len(stored), originalBytes)
		}
		fragmentIndex++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if fragmentIndex != 2 {
		t.Fatalf("stored %d compressed fragments, want 2", fragmentIndex)
	}
	original := read()
	var payload []byte
	var first uint64
	for _, entry := range original {
		b := entry.GetEvent().GetBoundaryRecord()
		if len(b.GetHttpBodySha256()) > 0 {
			if b.GetMediaType() != "application/octet-stream" || b.GetFragmentCount() != 2 {
				t.Fatalf("unexpected HTTP media type %q or fragment count %d", b.GetMediaType(), b.GetFragmentCount())
			}
			if first == 0 {
				first = entry.GetCursor()
			}
			payload = append(payload, b.Payload...)
		}
	}
	if !bytes.Equal(payload, frame.Bytes) {
		t.Fatalf("read %d body bytes, want %d", len(payload), len(frame.Bytes))
	}
	stored, err := readJournalRange(ctx, store.DB(), session.ID, first, first)
	if err != nil || len(stored) != 1 || len(stored[0].GetEvent().GetBoundaryRecord().GetPayload()) != 0 {
		t.Fatalf("journal duplicated pending bytes at %d, err=%v", first, err)
	}
	if err := store.AcknowledgeHTTPBodies(ctx, session.ID, "other-history", first); err != nil {
		t.Fatal(err)
	}
	// A pre-handoff receiver cannot safely accept the new representation.
	if err := historyexport.ExportSession(ctx, store, session.ID, target, token, nil, fixturePaging); err == nil {
		t.Fatal("sent a detached body to a legacy receiver")
	}
	checkPending(2)
	history.mu.Lock()
	history.httpBodyHandoff, history.loseAcknowledgement = true, true
	history.mu.Unlock()
	if err := historyexport.ExportSession(ctx, store, session.ID, target, token, nil, fixturePaging); err == nil {
		t.Fatal("expected a lost acknowledgement")
	}
	checkPending(2)
	history.mu.Lock()
	received := proto.Equal(history.entries[first], original[first-1])
	history.mu.Unlock()
	if !received {
		t.Fatal("History did not receive the pending payload with its reference")
	}
	// A peer with release disabled can finish the snapshot before this process
	// restarts. Pending bodies must still trigger a push without another turn.
	if err := store.CommitCheckpoint(ctx, session.ID, target, original[len(original)-1].GetCursor()); err != nil {
		t.Fatal(err)
	}
	// A fresh exporter gets the committed cursor in its initial ACK.
	restarted := New(store.DB(), store.operationTimeout, nil)
	restarted.httpBodyReleaseTarget, restarted.httpBodyDeleteBatch = target, 1
	if pending, err := restarted.PendingSessions(ctx, target, "", 10, false); err != nil || len(pending) != 1 || pending[0].ID != session.ID {
		t.Fatalf("missing pending cleanup after restart: sessions=%v err=%v", pending, err)
	}
	if err := historyexport.ExportSession(ctx, restarted, session.ID, target, token, nil, fixturePaging); err != nil {
		t.Fatal(err)
	}
	checkPending(0)
	if pending, err := restarted.PendingSessions(ctx, target, "", 10, false); err != nil || len(pending) != 0 {
		t.Fatalf("completed cleanup still pending: sessions=%v err=%v", pending, err)
	}
	after := read()
	if len(after) != len(original) {
		t.Fatalf("journal length changed from %d to %d", len(original), len(after))
	}
	for i, entry := range after {
		expected := original[i]
		if b := expected.GetEvent().GetBoundaryRecord(); len(b.GetHttpBodySha256()) > 0 {
			b.Payload = nil
		}
		if !proto.Equal(entry, expected) {
			t.Fatalf("journal changed at cursor %d beyond releasing its body", entry.GetCursor())
		}
	}
}

func TestLegacyHTTPBodyRowsRemainReadable(t *testing.T) {
	store := newTestStore(t)
	store.httpBodyReleaseTarget = "history"
	session := exportFixtureSession(t, store)
	ctx := t.Context()
	owner := claim(t, store, session)
	intent, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	frame := protocol.WireBytes{Bytes: []byte("legacy uncompressed marker")}
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intent}
	if err := evidence.Record(ctx, frame, false); err != nil {
		t.Fatal(err)
	}
	var sequence uint64
	if err := store.DB().QueryRowContext(ctx, `SELECT sequence FROM sampler_http_body WHERE session_id=$1`, session.ID).Scan(&sequence); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_http_body SET payload=$1,payload_format='identity',original_bytes=NULL WHERE session_id=$2`, frame.Bytes, session.ID)
	entries, err := store.Events(ctx, session.ID, sequence-1, 1)
	if err != nil || len(entries) != 1 {
		t.Fatalf("read legacy body fragment: entries=%d err=%v", len(entries), err)
	}
	boundary := entries[0].GetEvent().GetBoundaryRecord()
	if !bytes.Equal(boundary.GetPayload(), frame.Bytes) {
		t.Fatalf("legacy body changed: got %q, want %q", boundary.GetPayload(), frame.Bytes)
	}
}

func TestHTTPBodyHandoffDuringPartialExport(t *testing.T) {
	history := &fixtureHistory{entries: map[uint64]*eventlogpb.EventEntry{}, received: make(chan uint64, 1024), httpBodyHandoff: true}
	target, token := startFixtureHistory(t, history)
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	ctx := t.Context()
	owner := claim(t, store, session)
	intent, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intent}
	frame := protocol.WireBytes{Bytes: []byte("raw-only marker")}
	// The first read uses the default keep policy and must survive a later switch.
	if err := evidence.Record(ctx, frame, false); err != nil {
		t.Fatal(err)
	}
	store.httpBodyReleaseTarget = target
	for range 2 {
		if err := evidence.Record(ctx, frame, false); err != nil {
			t.Fatal(err)
		}
	}
	var first int
	if err := store.DB().QueryRowContext(ctx, `SELECT min(sequence) FROM sampler_http_body WHERE session_id=$1`, session.ID).Scan(&first); err != nil {
		t.Fatal(err)
	}
	paging := historyexport.Paging{PageEntries: first, PagesPerTurn: 1}
	if err := historyexport.ExportSession(ctx, store, session.ID, target, token, nil, paging); err != nil {
		t.Fatal(err)
	}
	if cp, err := store.Checkpoint(ctx, session.ID, target); err != nil || cp != nil {
		t.Fatalf("partial export checkpoint %v, err=%v", cp, err)
	}
	entries, err := store.Events(ctx, session.ID, uint64(first-3), 5)
	if err != nil || len(entries) != 5 {
		t.Fatalf("read %d entries, err=%v", len(entries), err)
	}
	for i, want := range []bool{true, false, true} {
		b := entries[2*i].GetEvent().GetBoundaryRecord()
		if b.GetBoundary() != "provider_wire" || (len(b.GetPayload()) > 0) != want {
			t.Fatalf("wire record %d: %v, want payload=%t", i, b, want)
		}
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_http_body SET payload='corrupt' WHERE session_id=$1`, session.ID)
	if _, err := store.Events(ctx, session.ID, 0, 64); err == nil {
		t.Fatal("corrupt HTTP fragment was served")
	}
}

// Simulate a future GC transaction at a standalone-row boundary.
func simulateReclaimedRows(t *testing.T, store *Store, id string, floor int) {
	t.Helper()
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_journal_protection
 (session_id,destination,store_id,writer_service_uri,binding,verified_through,reclaimed_through)
 VALUES($1,'history',gen_random_uuid(),'fixture','fixture',$2,$2)`, id, floor)
	postgres.Exec(t, store.DB(), `DELETE FROM sampler_event WHERE session_id=$1 AND sequence<=$2`, id, floor)
}

func TestJournalReclaimedPrefixAndCorruptSuffix(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	id := session.ID
	appendAPBTestJournalThrough(t, store, id, 8)
	simulateReclaimedRows(t, store, id, 2)
	replaceRowsWithBlock(t, store, id, 3, 6)
	if _, err := store.Events(ctx, id, 1, 8); !errors.Is(err, historyexport.ErrJournalReclaimed) {
		t.Fatalf("below floor: %v", err)
	}
	page, err := store.Events(ctx, id, 2, 10)
	if err != nil || len(page) != 6 || page[0].GetCursor() != 3 || page[5].GetCursor() != 8 {
		t.Fatalf("suffix: %v %v", page, err)
	}
	inv, err := store.VerifyJournalInventory(ctx)
	if err != nil || inv.Totals().ReclaimedEntries != 2 || inv.Totals().VerificationError() != nil {
		t.Fatalf("inventory: %+v %v", inv, err)
	}
	work, err := store.HTTPBodyPruneWorkEstimate(ctx)
	if err != nil || work != 7 {
		t.Fatalf("estimated work: %d %v", work, err)
	}
	prune, err := store.PruneLegacyHTTPBodies(ctx, id, HTTPBodyPruneOptions{})
	if err != nil || prune.ScannedEvents != 6 {
		t.Fatalf("prune: %+v %v", prune, err)
	}
	result, err := store.CompactJournal(ctx, id, false)
	if err != nil || result.Events != 6 {
		t.Fatalf("repack: %+v %v", result, err)
	}
	postgres.Exec(t, store.DB(), `DELETE FROM sampler_event WHERE session_id=$1 AND sequence=7`, id)
	if _, err := store.Events(ctx, id, 2, 10); err == nil {
		t.Fatal("read crossed gap")
	}
	inv, err = store.VerifyJournalInventory(ctx)
	if err != nil || inv.Totals().MissingSequences != 1 || inv.Totals().VerificationError() == nil {
		t.Fatalf("gap: %+v %v", inv, err)
	}
	if _, err := store.CompactJournal(ctx, id, true); err == nil {
		t.Fatal("repacked across gap")
	}
}

type advancingJournal struct {
	*Store
	advance func()
}

func (j *advancingJournal) Events(ctx context.Context, id string, after uint64, limit int) ([]*eventlogpb.EventEntry, error) {
	if j.advance != nil {
		j.advance()
		j.advance = nil
	}
	return j.Store.Events(ctx, id, after, limit)
}

func TestExportReannouncesAfterConcurrentReclamation(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	session := exportFixtureSession(t, store)
	appendAPBTestJournalThrough(t, store, session.ID, 6)
	history := &fixtureHistory{entries: map[uint64]*eventlogpb.EventEntry{}, received: make(chan uint64, 8)}
	history.serviceSVID = true
	ca := peertlstesting.NewCA(t)
	creds, err := ca.Issue(t, peertls.HistoryIngressURI).ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(creds))
	ingresspb.RegisterSessionJournalIngressServer(server, history)
	storeID := uuid.New()
	var protected atomic.Uint64
	protected.Store(2)
	ingresspb.RegisterSamplerJournalRetentionServer(server, protectionServer{get: func(b *ingresspb.SamplerJournalBinding) (*ingresspb.SamplerJournalProtection, error) {
		history.mu.Lock()
		defer history.mu.Unlock()
		var snapshotCursor uint64
		if n := len(history.snapshots); n > 0 {
			snapshotCursor = history.snapshots[n-1].GetLastCursor()
		}
		return &ingresspb.SamplerJournalProtection{
			StoreId: storeID.String(), WriterServiceUri: peertls.CentralSamplerURI, Binding: b,
			LastCursor: history.cursor, ProtectedThrough: protected.Load(), SnapshotCursor: snapshotCursor,
		}, nil
	}})
	target := grpcserver.Serve(t, server)
	tls := ca.IssueClientTLS(t, peertls.CentralSamplerURI, peertls.HistoryIngressURI)
	outbox := &advancingJournal{Store: store, advance: func() {
		// A peer completes the first two entries after this stream receives ACK 0.
		history.mu.Lock()
		history.cursor = 2
		history.mu.Unlock()
		if err := store.CommitCheckpoint(ctx, session.ID, target, 2); err != nil {
			t.Fatal(err)
		}
		h := &reclaimHistory{storeID: storeID}
		if _, err := store.ProtectJournalPrefix(ctx, h, session.ID, target, protectionOptions); err != nil {
			t.Fatal(err)
		}
		if r, err := store.ReclaimJournalPrefix(ctx, h, session.ID, target, JournalReclaimOptions{JournalProtectionOptions: protectionOptions, RecentTail: 4}); err != nil || r.Through != 2 {
			t.Fatalf("reclaim: %+v %v", r, err)
		}
	}}
	if err := historyexport.ExportSession(ctx, outbox, session.ID, target, "", tls, fixturePaging); err != nil {
		t.Fatal(err)
	}
	history.mu.Lock()
	if history.cursor != 6 || len(history.entries) != 4 || len(history.snapshots) != 1 {
		t.Errorf("cursor=%d entries=%d completed=%d", history.cursor, len(history.entries), len(history.snapshots))
	}
	history.mu.Unlock()
	pending, err := store.PendingSessions(ctx, target, "", 10, true)
	if err != nil || len(pending) != 1 || pending[0].Entries != 0 {
		t.Fatalf("idle protection reconciliation: %+v %v", pending, err)
	}
	protected.Store(1)
	if err := historyexport.ExportSession(ctx, store, session.ID, target, "", tls, fixturePaging); err == nil {
		t.Fatal("accepted restored History with ACK but insufficient protection")
	}
	protected.Store(2)
	if err := historyexport.ExportSession(ctx, store, session.ID, target, "", tls, fixturePaging); err != nil {
		t.Fatal(err)
	}
	history.mu.Lock()
	if len(history.snapshots) != 1 {
		t.Error("idle reconciliation pushed a new snapshot")
	}
	history.mu.Unlock()
	for _, snapshotCursor := range []uint64{0, 2} {
		// A reply from an older History omits the snapshot cursor. A restore
		// can also leave it stale while keeping the entire data tail.
		history.mu.Lock()
		history.snapshots = []*sessionpb.Attached{{LastCursor: snapshotCursor}}
		history.mu.Unlock()
		if err := historyexport.ExportSession(ctx, store, session.ID, target, "", tls, fixturePaging); err != nil {
			t.Fatal(err)
		}
		history.mu.Lock()
		if len(history.snapshots) != 2 || history.snapshots[1].GetLastCursor() != 6 || len(history.entries) != 4 {
			t.Errorf("snapshot cursor %d did not trigger metadata-only catch-up", snapshotCursor)
		}
		history.mu.Unlock()
	}
	history.mu.Lock()
	// A receiver restored to the protected floor needs the local suffix
	// even when the completed checkpoint still covers the entire Session.
	history.cursor = 2
	history.snapshots = []*sessionpb.Attached{{LastCursor: 2}}
	clear(history.entries)
	history.mu.Unlock()
	if err := historyexport.ExportSession(ctx, store, session.ID, target, "", tls, fixturePaging); err != nil {
		t.Fatal(err)
	}
	history.mu.Lock()
	if history.cursor != 6 || len(history.entries) != 4 {
		t.Error("did not replay retained suffix after restore")
	}
	// The status RPC can succeed against one receiver while Push reaches a
	// receiver restored to an earlier cursor behind the same endpoint.
	history.cursor = 5
	staleACK := uint64(1)
	history.initialACK = &staleACK
	history.mu.Unlock()
	mustNotRead := &advancingJournal{Store: store, advance: func() { t.Fatal("stale receiver triggered a journal read") }}
	if err := historyexport.ExportSession(ctx, mustNotRead, session.ID, target, "", tls, fixturePaging); err == nil || !strings.Contains(err.Error(), "History cursor 1 below reclaimed journal floor 2") {
		t.Fatalf("receiver ACK below reclaimed floor: %v", err)
	}
	stale := &fixtureHistory{entries: map[uint64]*eventlogpb.EventEntry{}, received: make(chan uint64, 8)}
	staleTarget, staleToken := startFixtureHistory(t, stale)
	if err := historyexport.ExportSession(ctx, store, session.ID, staleTarget, staleToken, nil, fixturePaging); err == nil || !strings.Contains(err.Error(), "requires its original History destination") {
		t.Fatalf("changed History destination: %v", err)
	}
}
