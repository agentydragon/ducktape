package sessionstore

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

type reclaimHistory struct {
	ingresspb.SamplerJournalRetentionClient
	storeID     uuid.UUID
	protected   uint64
	beforeReply func()
	partial     bool
}

func (h *reclaimHistory) GetProtection(_ context.Context, b *ingresspb.SamplerJournalBinding, _ ...grpc.CallOption) (*ingresspb.SamplerJournalProtection, error) {
	return &ingresspb.SamplerJournalProtection{StoreId: h.storeID.String(), WriterServiceUri: peertls.CentralSamplerURI, Binding: b, LastCursor: 8, ProtectedThrough: h.protected}, nil
}

func (h *reclaimHistory) ProtectPrefix(ctx context.Context, req *ingresspb.ProtectPrefixRequest, _ ...grpc.CallOption) (*ingresspb.ProtectPrefixResponse, error) {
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
