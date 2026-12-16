package sessionstore

import (
	"context"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func bulkTestOptions() JournalBulkOptions {
	return JournalBulkOptions{
		JournalProtectionOptions: protectionOptions, Destination: "history", RecentTail: 1,
		BeforeBatch: func(ctx context.Context, _ int64) error { return ctx.Err() },
	}
}

func TestBulkJournalPreviewResumesWholeRecordsReadOnly(t *testing.T) {
	f := newJournalAuditFixture(t)
	splitAuditLocalBlock(t, f)
	installJournalAuditWriteGuards(t, f.store.DB(), "sampler_event", "sampler_event_block", "sampler_journal_protection", "sampler_export_checkpoint", "sampler_session")
	installJournalAuditWriteGuards(t, f.historyDB, "session_history", "session_event", "session_event_block")
	o := bulkTestOptions()
	var pages, charged int64
	o.BeforeBatch = func(_ context.Context, n int64) error {
		if n > 0 {
			pages++
			charged += n
		}
		return nil
	}
	got, err := f.store.PreviewJournalPrefix(t.Context(), f.historyDB, f.session.ID, o)
	if err != nil || got.ExactMatchedThrough != 4 || got.ExactMatchedEntries != 4 || got.ExactMatchedRows != 2 ||
		got.ExactMatchedBlocks != 1 || got.ReclaimableEntries != 0 || got.InspectionTruncated || pages != 2 ||
		charged != got.ExactMatchedEncodedBytes+got.HistoryEncodedBytesRead {
		t.Fatalf("preview %+v, pages=%d charged=%d: %v", got, pages, charged, err)
	}
	// A block that can never fit must end the scan, without spinning.
	o.MaxEntries = 2
	got, err = f.store.PreviewJournalPrefix(t.Context(), f.historyDB, f.session.ID, o)
	if err != nil || got.ExactMatchedThrough != 1 || got.ExactMatchedEntries != 1 || !got.InspectionTruncated || got.BlockedAt != 2 {
		t.Fatalf("oversized block: %+v, %v", got, err)
	}
}

func TestBulkJournalPreviewStopsAtGapOrActivity(t *testing.T) {
	f := newJournalAuditFixture(t)
	splitAuditLocalBlock(t, f)
	id := f.session.ID
	postgres.Exec(t, f.historyDB, "DELETE FROM session_event_block WHERE first_cursor=2")
	o := bulkTestOptions()
	got, err := f.store.PreviewJournalPrefix(t.Context(), f.historyDB, id, o)
	if err != nil || got.ExactMatchedThrough != 1 || got.Blocker != "history_missing" || got.BlockedAt != 2 {
		t.Fatalf("gap on second page: %+v, %v", got, err)
	}
	o.BeforeBatch = func(_ context.Context, n int64) error {
		if n > 0 {
			postgres.Exec(t, f.store.DB(), "UPDATE sampler_session SET blocked=true WHERE id=$1", id)
		}
		return nil
	}
	got, err = f.store.PreviewJournalPrefix(t.Context(), f.historyDB, id, o)
	if err != nil || got.ExactMatchedEntries != 0 || got.Blocker != "session_changed" {
		t.Fatalf("Session became busy between snapshots: %+v, %v", got, err)
	}
	got, err = f.store.PreviewJournalPrefix(t.Context(), f.historyDB, id, o)
	if err != nil || got.ExactMatchedEntries != 0 || got.Blocker != "session_busy" || got.HistoryRowsRead != 0 {
		t.Fatalf("busy Session: %+v, %v", got, err)
	}
}

func TestBulkJournalPreviewDropsEarlierCandidateOnBindingChange(t *testing.T) {
	f := newJournalAuditFixture(t)
	splitAuditLocalBlock(t, f)
	o := bulkTestOptions()
	o.BeforeBatch = func(_ context.Context, n int64) error {
		if n > 0 {
			postgres.Exec(t, f.historyDB, "UPDATE session_history SET source_id='changed'")
		}
		return nil
	}
	got, err := f.store.PreviewJournalPrefix(t.Context(), f.historyDB, f.session.ID, o)
	if err != nil || got.ExactMatchedEntries != 0 || got.Blocker != "history_binding_mismatch" {
		t.Fatalf("stale preview: %+v, %v", got, err)
	}
}

func TestBulkJournalRangeRespectsReviewedBoundsAndRetries(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	id := exportFixtureSession(t, store).ID
	appendAPBTestJournalThrough(t, store, id, 8)
	replaceRowsWithBlock(t, store, id, 2, 4)
	if err := store.CommitCheckpoint(ctx, id, "history", 8); err != nil {
		t.Fatal(err)
	}
	history := &reclaimHistory{storeID: uuid.New()}
	o := bulkTestOptions()
	for _, end := range []uint64{0, 2, 8, 9} {
		if _, err := store.ReclaimJournalRange(ctx, history, id, 0, end, o); err == nil || history.protected != 0 {
			t.Fatalf("accepted invalid end %d: %v", end, err)
		}
	}
	postgres.Exec(t, store.DB(), "UPDATE sampler_session SET blocked=true WHERE id=$1", id)
	if _, err := store.ReclaimJournalRange(ctx, history, id, 0, 6, o); err == nil || history.protected != 0 {
		t.Fatalf("protected busy Session: %v", err)
	}
	postgres.Exec(t, store.DB(), "UPDATE sampler_session SET blocked=false WHERE id=$1", id)
	postgres.Exec(t, store.DB(), "INSERT INTO sampler_http_body(session_id,sequence,destination,payload) VALUES($1,5,'old-target','body')", id)
	if _, err := store.ReclaimJournalRange(ctx, history, id, 0, 6, o); err == nil || history.protected != 0 {
		t.Fatalf("protected beyond pending body: %v", err)
	}
	postgres.Exec(t, store.DB(), "DELETE FROM sampler_http_body WHERE session_id=$1", id)

	// Pause after proof of the second page, before its local transaction.
	var charged int64
	o.BeforeBatch = func(_ context.Context, n int64) error {
		if n > 0 && history.protected > 1 {
			return context.Canceled
		}
		charged += n
		return nil
	}
	got, err := store.ReclaimJournalRange(ctx, history, id, 0, 6, o)
	if !errors.Is(err, context.Canceled) || history.protected != 4 || got.Through != 1 ||
		got.Rows != 1 || got.EncodedBytes <= 0 || got.EncodedBytes != charged {
		t.Fatalf("interrupted: %+v protected=%d charged=%d, %v", got, history.protected, charged, err)
	}
	o = bulkTestOptions()
	if _, err := store.ReclaimJournalRange(ctx, history, id, 0, 6, o); !errors.Is(err, ErrJournalBatchChanged) {
		t.Fatalf("stale retry: %v", err)
	}
	var entries uint64
	var removed int64
	o.OnProgress = func(n uint64, _, saved int64) { entries += n; removed += saved }
	got, err = store.ReclaimJournalRange(ctx, history, id, 1, 6, o)
	if err != nil || history.protected != 6 || got.Through != 6 || got.Rows != 2 || got.Blocks != 1 ||
		entries != 5 || removed != got.EncodedBytes || removed <= 0 {
		t.Fatalf("resumed: %+v protected=%d entries=%d removed=%d, %v", got, history.protected, entries, removed, err)
	}
	if bounds, err := store.journalBounds(ctx, id); err != nil || bounds != (journalBounds{floor: 6, tail: 8}) {
		t.Fatalf("bounds %+v: %v", bounds, err)
	}
}

func TestBulkJournalRejectsSplitFinalBlockBeforeFirstProof(t *testing.T) {
	store := newTestStore(t)
	id := exportFixtureSession(t, store).ID
	appendAPBTestJournalThrough(t, store, id, 8)
	replaceRowsWithBlock(t, store, id, 5, 7)
	if err := store.CommitCheckpoint(t.Context(), id, "history", 8); err != nil {
		t.Fatal(err)
	}
	history := &reclaimHistory{storeID: uuid.New()}
	got, err := store.ReclaimJournalRange(t.Context(), history, id, 0, 6, bulkTestOptions())
	if err == nil || got.Through != 0 || history.protected != 0 {
		t.Fatalf("partial final block: %+v, %v", got, err)
	}
}

func TestBulkJournalRangeRejectsIncompleteProof(t *testing.T) {
	store := newTestStore(t)
	id := exportFixtureSession(t, store).ID
	appendAPBTestJournalThrough(t, store, id, 8)
	if err := store.CommitCheckpoint(t.Context(), id, "history", 8); err != nil {
		t.Fatal(err)
	}
	history := &reclaimHistory{storeID: uuid.New(), partial: true}
	got, err := store.ReclaimJournalRange(t.Context(), history, id, 0, 6, bulkTestOptions())
	if err == nil || got.Through != 0 || history.protected != 2 {
		t.Fatalf("incomplete proof: %+v, %v", got, err)
	}
	if bounds, err := store.journalBounds(t.Context(), id); err != nil || bounds.floor != 0 {
		t.Fatalf("floor changed: %+v, %v", bounds, err)
	}
}
