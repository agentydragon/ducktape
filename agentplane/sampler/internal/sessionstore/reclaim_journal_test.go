package sessionstore

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type reclaimHistory struct {
	ingresspb.SamplerJournalRetentionClient
	storeID     uuid.UUID
	lastCursor  uint64
	protected   uint64
	beforeReply func()
	partial     bool
	offline     bool
}

func (h *reclaimHistory) GetProtection(_ context.Context, b *ingresspb.SamplerJournalBinding, _ ...grpc.CallOption) (*ingresspb.SamplerJournalProtection, error) {
	if h.offline {
		return nil, status.Error(codes.Unavailable, "History offline")
	}
	lastCursor := h.lastCursor
	if lastCursor == 0 {
		lastCursor = 8
	}
	return &ingresspb.SamplerJournalProtection{StoreId: h.storeID.String(), WriterServiceUri: peertls.CentralSamplerURI, Binding: b, LastCursor: lastCursor, ProtectedThrough: h.protected}, nil
}

func (h *reclaimHistory) ProtectPrefix(ctx context.Context, req *ingresspb.ProtectPrefixRequest, _ ...grpc.CallOption) (*ingresspb.ProtectPrefixResponse, error) {
	if h.offline {
		return nil, status.Error(codes.Unavailable, "History offline")
	}
	if h.beforeReply != nil {
		h.beforeReply()
	}
	verified := req.GetAfter() + uint64(len(req.GetEntrySha256V1()))
	if h.partial {
		verified--
	}
	h.protected = max(h.protected, verified)
	p, _ := h.GetProtection(ctx, req.GetBinding())
	return &ingresspb.ProtectPrefixResponse{After: req.GetAfter(), VerifiedThrough: verified, Protection: p}, nil
}

func TestReclaimWholeProtectedRecords(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	id := exportFixtureSession(t, store).ID
	appendAPBTestJournalThrough(t, store, id, 8)
	replaceRowsWithBlock(t, store, id, 2, 5)
	original := eventFrames(t, store, id, 1, 8)
	if err := store.CommitCheckpoint(ctx, id, "history", 8); err != nil {
		t.Fatal(err)
	}
	history := &reclaimHistory{storeID: uuid.New()}
	opts := JournalReclaimOptions{JournalProtectionOptions: protectionOptions, RecentTail: 2}
	reclaim := func() JournalReclaimResult {
		t.Helper()
		r, err := store.ReclaimJournalPrefix(ctx, history, id, "history", opts)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := reclaim(); r.Through != 0 || r.Stopped == "" {
		t.Fatalf("checkpoint alone: %+v", r)
	}
	protect := func() {
		t.Helper()
		if _, err := store.ProtectJournalPrefix(ctx, history, id, "history", opts.JournalProtectionOptions); err != nil {
			t.Fatal(err)
		}
	}
	protect() // Verified through 3, in the middle of the block.
	opts.MaxEntries = 8
	if r := reclaim(); r.Through != 1 || r.Rows != 1 || r.Blocks != 0 || r.EncodedBytes == 0 {
		t.Fatalf("partial block: %+v", r)
	}
	protect()
	if _, err := store.ReclaimJournalPrefix(ctx, history, id, "history", opts); !errors.Is(err, ErrJournalBatchChanged) {
		t.Fatalf("retry with stale floor: %v", err)
	}
	opts.ExpectedFloor = 1
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_http_body(session_id,sequence,destination,payload) VALUES($1,4,'old-target','body')`, id)
	if r := reclaim(); r.Through != 1 {
		t.Fatalf("pending body: %+v", r)
	}
	postgres.Exec(t, store.DB(), `DELETE FROM sampler_http_body WHERE session_id=$1`, id)
	if r := reclaim(); r.Through != 6 || r.Blocks != 1 || r.Rows != 1 {
		t.Fatalf("mixed page: %+v", r)
	}
	if _, err := store.Events(ctx, id, 5, 8); !errors.Is(err, historyexport.ErrJournalReclaimed) {
		t.Fatalf("below floor: %v", err)
	}
	if err := admitExportEvent(ctx, store, id, 1); err != nil {
		t.Fatal(err)
	}
	if got := eventFrames(t, store, id, 7, 9); len(got) != 3 || !slices.EqualFunc(original[6:], got[:2], bytes.Equal) {
		t.Fatal("tail or absolute append changed")
	}
}

func TestReclaimJournalRejectsRacesAndRollsBackDeletes(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	id := exportFixtureSession(t, store).ID
	appendAPBTestJournalThrough(t, store, id, 8)
	if err := store.CommitCheckpoint(ctx, id, "history", 8); err != nil {
		t.Fatal(err)
	}
	history := &reclaimHistory{storeID: uuid.New()}
	opts := JournalReclaimOptions{JournalProtectionOptions: protectionOptions, RecentTail: 2}
	if _, err := store.ProtectJournalPrefix(ctx, history, id, "history", protectionOptions); err != nil {
		t.Fatal(err)
	}
	original := eventFrames(t, store, id, 1, 8)
	reject := func() {
		t.Helper()
		if _, err := store.ReclaimJournalPrefix(ctx, history, id, "history", opts); err == nil {
			t.Fatal("unexpected reclamation")
		}
		if !slices.EqualFunc(original, eventFrames(t, store, id, 1, 8), bytes.Equal) {
			t.Fatal("journal changed")
		}
		if postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_journal_protection WHERE session_id=$1 AND reclaimed_through=0`, id) != 1 {
			t.Fatal("floor changed")
		}
	}
	history.protected = 2
	reject()
	history.protected = 8
	history.partial = true
	reject()
	history.partial = false
	history.beforeReply = func() { postgres.Exec(t, store.DB(), `UPDATE sampler_session SET blocked=true WHERE id=$1`, id) }
	reject()
	postgres.Exec(t, store.DB(), `UPDATE sampler_session SET blocked=false WHERE id=$1`, id)
	history.beforeReply = func() { replaceRowsWithBlock(t, store, id, 2, 3) }
	reject()
	history.beforeReply = nil
	// Force the last write to fail after both physical DELETEs.
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_journal_protection ADD CONSTRAINT test_floor CHECK (reclaimed_through=0)`)
	reject()
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_journal_protection DROP CONSTRAINT test_floor`)
	if r, err := store.ReclaimJournalPrefix(ctx, history, id, "history", opts); err != nil || r.Through != 3 {
		t.Fatalf("retry: %+v, %v", r, err)
	}
}

func TestReclaimedSessionContinuesWithHistoryOffline(t *testing.T) {
	ctx := t.Context()
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	const originalInput = "remember this input after reclamation"
	command := &commandpb.Command{
		CommandId: "previous-turn",
		Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: originalInput}},
	}
	admission, err := store.Admit(ctx, session.ID, command, session.OwnerKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.NextCommand(ctx, owner, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareSamplingContext(ctx, owner); err != nil {
		t.Fatal(err)
	}
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	policy := providerAttemptTestPolicy()
	previousID, previousWire, err := store.Begin(ctx, owner, request, prepare, &policy)
	if err != nil || !bytes.Contains(previousWire, []byte(originalInput)) {
		t.Fatalf("previous provider attempt omitted the original input: %v", err)
	}
	if err := store.Finish(ctx, owner, previousID, map[string]any{"status": "complete"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishCommand(ctx, owner, session.ID, command.GetCommandId(), TurnDone); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(ctx, owner); err != nil {
		t.Fatal(err)
	}
	tail, err := store.CurrentCursor(ctx, session.ID)
	if err != nil || tail <= admission.GetCursor()+1 {
		t.Fatalf("tail=%d admission=%d: %v", tail, admission.GetCursor(), err)
	}
	const destination = "history"
	if err := store.CommitCheckpoint(ctx, session.ID, destination, tail); err != nil {
		t.Fatal(err)
	}
	history := &reclaimHistory{storeID: uuid.New(), lastCursor: tail}
	protection := protectionOptions
	protection.MaxEntries = MaxJournalProtectionEntries
	if result, err := store.ProtectJournalPrefix(ctx, history, session.ID, destination, protection); err != nil || result.VerifiedThrough != tail {
		t.Fatalf("protect: %+v %v", result, err)
	}
	options := JournalReclaimOptions{JournalProtectionOptions: protection, RecentTail: 1}
	result, err := store.ReclaimJournalPrefix(ctx, history, session.ID, destination, options)
	if err != nil || result.Through != tail-1 || result.Rows == 0 {
		t.Fatalf("reclaim: %+v %v", result, err)
	}
	floor := result.Through
	if n := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event WHERE session_id=$1 AND sequence <= $2`, session.ID, floor); n != 0 {
		t.Fatalf("reclaimed prefix still has %d local rows", n)
	}

	// A new store opens on the shortened journal while History is unavailable.
	history.offline = true
	store = reopenProviderAttemptStore(t, store, dsn)
	if _, err := store.ProtectJournalPrefix(ctx, history, session.ID, destination, protection); status.Code(err) != codes.Unavailable {
		t.Fatalf("History outage: %v", err)
	}
	if got, err := store.Admit(ctx, session.ID, command, session.OwnerKey, nil); err != nil || !proto.Equal(got, admission) {
		t.Fatalf("duplicate admission=%v err=%v, want %v", got, err, admission)
	}
	changed := proto.CloneOf(command)
	changed.GetSubmitInput().Text = "different payload"
	if _, err := store.Admit(ctx, session.ID, changed, session.OwnerKey, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting duplicate after reclamation: %v", err)
	}
	if got, err := store.GetCommand(ctx, session.ID, command.GetCommandId()); err != nil || got.Outcome != TurnDone.Outcome() {
		t.Fatalf("previous command outcome=%+v err=%v", got, err)
	}
	if got, err := store.CurrentCursor(ctx, session.ID); err != nil || got != tail {
		t.Fatalf("replay changed cursor from %d to %d: %v", tail, got, err)
	}
	if got, err := store.LoadProviderRequest(ctx, session.ID, session.OwnerKey, previousID); err != nil || !bytes.Equal(got.Body, previousWire) {
		t.Fatalf("reconstruct request prepared in reclaimed prefix: %v", err)
	}

	owner = claim(t, store, session)
	const nextID = "next-turn"
	admitProviderCommand(t, store, owner, session.ID, nextID, false)
	firstAttempt, wire, err := store.Begin(ctx, owner, request, prepare, &policy)
	if err != nil || !bytes.Contains(wire, []byte(originalInput)) {
		t.Fatalf("provider request after reclamation omitted prior conversation: %v", err)
	}
	if err := store.AbandonProviderAttempt(ctx, owner, firstAttempt, ProviderAttemptFailure{
		Class: ProviderAttemptTransient, Reason: "provider offline", RetryAfter: time.Second, RetryWindow: time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	setProviderRetryDueNow(t, store, firstAttempt)
	expireLease(t, store, session)
	owner = claim(t, store, session)
	retry, retryWire, err := store.BeginSamplingRetry(ctx, owner, firstAttempt, policy)
	if err != nil || retry == firstAttempt || !bytes.Equal(retryWire, wire) {
		t.Fatalf("retry=%s predecessor=%s, same request=%t, err=%v", retry, firstAttempt, bytes.Equal(retryWire, wire), err)
	}

	const partialID = "unfinished-item"
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: retry}).Record(ctx,
		protocol.WireBytes{Bytes: []byte("partial provider output")}, false,
		&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: partialID}}}); err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, session)
	recoveringOwner := claim(t, store, session)
	if err := store.AbandonProviderAttempt(ctx, recoveringOwner, retry, ProviderAttemptFailure{
		Class: ProviderAttemptPermanent, Reason: "owner lost after partial provider output",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(ctx, owner, retry, map[string]any{"status": "complete"}, nil, nil); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("lost owner completed settled attempt: %v", err)
	}
	entries, err := store.Events(ctx, session.ID, tail, 256)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		report := entry.GetEvent().GetConversationReconciled()
		if report.GetTurnId() == nextID && len(report.GetItems()) == 1 && report.GetItems()[0].GetItemId() == partialID &&
			report.GetItems()[0].GetDisposition() == eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_ABSENT {
			return
		}
	}
	t.Fatal("owner handoff omitted the unfinished item from reconciliation")
}
