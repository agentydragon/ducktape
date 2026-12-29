package storage

import (
	"bytes"
	"context"
	"math"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/api/journalproof"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func protectionFixture(t *testing.T, events []*eventlogpb.EventEntry) (*Store, SamplerJournal, uuid.UUID) {
	t.Helper()
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, SamplerServiceActor: testSamplerSPIFFEID, SettleDeltas: true})
	journal := SamplerJournal{
		SessionID: uuid.New(), Writer: ServiceWriter{SPIFFEID: testSamplerSPIFFEID}, Source: events[0].Origin.SourceId,
		Identity: Identity{Name: "retired", UID: uuid.NewString()}, Executor: Environment{Name: "executor", UID: uuid.NewString()},
	}
	if _, err := store.BindServiceWriter(t.Context(), journal.SessionID, journal.Writer, journal.Executor, &journal.Identity); err != nil {
		t.Fatal(err)
	}
	appendEntries(t, store, journal.SessionID, events...)
	p, err := store.SamplerJournalStatus(t.Context(), journal)
	if err != nil || p.StoreID == uuid.Nil || p.ProtectedThrough != 0 || p.Cursor != uint64(len(events)) {
		t.Fatalf("initial protection = %+v, err = %v", p, err)
	}
	return store, journal, p.StoreID
}

func entryDigests(t *testing.T, events []*eventlogpb.EventEntry) [][]byte {
	t.Helper()
	var digests [][]byte
	for _, event := range events {
		digest, err := journalproof.DigestV1(event)
		if err != nil {
			t.Fatal(err)
		}
		digests = append(digests, digest)
	}
	return digests
}

func TestJournalProtectionPinsUIDWithOptionalName(t *testing.T) {
	events := repackTestEntries(4)
	store, journal, storeID := protectionFixture(t, events)
	ctx := t.Context()
	journal.Executor.Name = "old-label"
	_, err := store.SamplerJournalStatus(ctx, journal)
	if err != nil {
		t.Fatalf("an old label changed journal access: %v", err)
	}
	journal.Executor.Name = ""
	if _, _, err := store.ProtectPrefix(ctx, journal, storeID, 0, entryDigests(t, events)); err != nil {
		t.Fatalf("UID-only prefix protection: %v", err)
	}
	journal.Executor.UID = uuid.NewString()
	_, err = store.SamplerJournalStatus(ctx, journal)
	assertError(t, err, ErrNotFound)
}

func TestUIDOnlyExecutorCannotClaimLegacyWriterJournal(t *testing.T) {
	ctx := t.Context()
	events := repackTestEntries(4)
	store, journal, storeID := protectionFixture(t, events)
	// Keep the source, execution identity and executor identical. Only the
	// historical ServiceAccount writer differs from a sampler service journal.
	writerUID := uuid.NewString()
	if _, err := store.db.ExecContext(ctx, `
		UPDATE session_history SET writer_service_uri=NULL,
			writer_namespace='legacy', writer_name='sampler', writer_uid=$2
		WHERE id=$1`, journal.SessionID, writerUID); err != nil {
		t.Fatal(err)
	}
	digests := entryDigests(t, events)
	for _, name := range []string{journal.Executor.Name, ""} {
		journal.Executor.Name = name
		_, err := store.SamplerJournalStatus(ctx, journal)
		assertError(t, err, ErrNotFound)
		_, verified, err := store.ProtectPrefix(ctx, journal, storeID, 0, digests)
		assertError(t, err, ErrNotFound)
		if verified != 0 {
			t.Fatalf("verified through %d for executor name %q", verified, name)
		}
	}
	var protected int64
	if err := store.db.QueryRowContext(ctx, `
		SELECT protected_through FROM session_history WHERE id=$1 AND writer_service_uri IS NULL
			AND writer_namespace='legacy' AND writer_name='sampler' AND writer_uid=$2`,
		journal.SessionID, writerUID).Scan(&protected); err != nil {
		t.Fatal(err)
	}
	if protected != 0 {
		t.Fatalf("advanced legacy writer protection through %d", protected)
	}
}

func TestSamplerJournalStatusSeparatesDataAndSnapshotCursors(t *testing.T) {
	store, journal, _ := protectionFixture(t, repackTestEntries(4))
	ctx := t.Context()
	for _, cursor := range []uint64{2, 4} {
		if err := store.RecordFeedState(ctx, journal.SessionID, &historypb.SessionFeedState{
			Attached: &sessionpb.Attached{SessionId: journal.SessionID.String(), LastCursor: cursor},
		}); err != nil {
			t.Fatal(err)
		}
		p, err := store.SamplerJournalStatus(ctx, journal)
		if err != nil || p.Cursor != 4 || p.SnapshotCursor != cursor {
			t.Fatalf("after committing Session announcement at %d: %+v, %v", cursor, p, err)
		}
	}
}

func TestProtectPrefixRetriesAfterLostReply(t *testing.T) {
	events := repackTestEntries(128)
	events[1].Event.SourceSequences = []uint64{1}
	store, journal, storeID := protectionFixture(t, events)
	ctx := t.Context()
	digests := entryDigests(t, events)
	_, _, err := store.ProtectPrefix(ctx, journal, uuid.New(), 0, digests)
	assertError(t, err, ErrConflict)
	_, _, err = store.ProtectPrefix(ctx, journal, storeID, 1, digests[1:])
	assertError(t, err, ErrConflict)
	for _, invalid := range [][][]byte{nil, {{1}}, make([][]byte, eventblock.MaxEntries+1)} {
		_, _, err = store.ProtectPrefix(ctx, journal, storeID, 0, invalid)
		assertError(t, err, ErrInvalidArgument)
	}
	_, _, err = store.ProtectPrefix(ctx, journal, storeID, math.MaxUint64, digests)
	assertError(t, err, ErrInvalidArgument)
	// A mismatch in a single opaque byte must stop the prefix before that entry.
	changed := proto.CloneOf(events[1])
	changed.Event.GetBoundaryRecord().Payload[1]++
	wrong := entryDigests(t, events)
	wrong[1], err = journalproof.DigestV1(changed)
	if err != nil {
		t.Fatal(err)
	}
	p, verified, err := store.ProtectPrefix(ctx, journal, storeID, 0, wrong)
	if err != nil || verified != 1 || p.ProtectedThrough != 1 {
		t.Fatalf("first mismatch = %+v, verified %d, err %v", p, verified, err)
	}
	// Discard the successful reply. A fresh instance must see the committed cut.
	if _, _, err := store.ProtectPrefix(ctx, journal, storeID, 1, digests[1:64]); err != nil {
		t.Fatal(err)
	}
	restarted := NewStore(store.db, Options{FollowLimits: testFollowLimits, SamplerServiceActor: testSamplerSPIFFEID, EventPackers: repackTestPackers(t)})
	p, err = restarted.SamplerJournalStatus(ctx, journal)
	if err != nil || p.ProtectedThrough != 64 || p.StoreID != storeID {
		t.Fatalf("restarted History = %+v, err %v", p, err)
	}
	for _, page := range []struct {
		after, verified, protected uint64
		digests                    [][]byte
	}{
		{1, 64, 64, digests[1:64]},
		{64, 128, 128, digests[64:]},
		{0, 1, 128, wrong},
		{1, 64, 128, digests[1:64]},
	} {
		p, verified, err := restarted.ProtectPrefix(ctx, journal, storeID, page.after, page.digests)
		if err != nil || verified != page.verified || p.ProtectedThrough != page.protected {
			t.Fatalf("after %d = %+v, verified %d, err %v", page.after, p, verified, err)
		}
	}
	assertEntries(t, readPage(t, store, journal.SessionID, 0, 128).Entries, events...)
}

func TestProtectPrefixStopsAtFirstUnavailableEntry(t *testing.T) {
	for _, kind := range []string{"missing", "removed", "tombstone with surviving row", "settled"} {
		t.Run(kind, func(t *testing.T) {
			events := entries(1, 6)
			if kind == "settled" {
				events = textSpan("hello", "world").Entries
			}
			store, j, storeID := protectionFixture(t, events)
			switch kind {
			case "missing":
				if _, err := store.db.Exec("DELETE FROM session_event WHERE session_id=$1 AND cursor=3", j.SessionID); err != nil {
					t.Fatal(err)
				}
			case "removed":
				removeEntries(t, store.db, j.SessionID, 3)
			case "tombstone with surviving row":
				if _, err := store.db.Exec("INSERT INTO session_event_removed_range(session_id,first_cursor,last_cursor) VALUES($1,3,3)", j.SessionID); err != nil {
					t.Fatal(err)
				}
			}
			p, verified, err := store.ProtectPrefix(t.Context(), j, storeID, 0, entryDigests(t, events))
			if err != nil || p.ProtectedThrough != 2 || verified != 2 {
				t.Fatalf("proof crossed %s: %+v, verified %d, err %v", kind, p, verified, err)
			}
		})
	}
}

func TestProtectedNativeFramePreventsLaterSettlementAndRemoval(t *testing.T) {
	events := textSpan("hello", "world").Entries
	store, j, storeID := protectionFixture(t, events[:3])
	ctx := t.Context()
	p, verified, err := store.ProtectPrefix(ctx, j, storeID, 0, entryDigests(t, events[:3]))
	if err != nil || p.ProtectedThrough != 3 || verified != 3 {
		t.Fatalf("proof = %+v, verified %d, err %v", p, verified, err)
	}
	// A different appender receives the linked semantic delta and completion.
	appendEntries(t, NewStore(store.db, Options{FollowLimits: testFollowLimits, SettleDeltas: true}), j.SessionID, events[3:]...)
	page := readPage(t, store, j.SessionID, 0, 20)
	assertEntries(t, page.Entries, events...)
	if len(page.Settlements) != 0 {
		t.Fatalf("settled protected frame: %v", page.Settlements)
	}
	if _, err := store.db.Exec("INSERT INTO session_event_removed_range(session_id,first_cursor,last_cursor) VALUES($1,3,6)", j.SessionID); err == nil {
		t.Fatal("removed range crossed protection")
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := recordSettlement(ctx, blockReadLimits{}, tx, j.SessionID, settle(events), nil); err == nil {
		t.Fatal("legacy settlement crossed protection")
	}
}

func TestProtectPrefixUsesCanonicalProviderReferenceAndRefusesSeal(t *testing.T) {
	ctx := t.Context()
	diagnostic := samplerHTTPBodyEntry(1, bytes.Repeat([]byte{0, 0xff}, 64), false, time.Now().Add(-time.Hour))
	events := []*eventlogpb.EventEntry{diagnostic}
	store, j, storeID := protectionFixture(t, events)
	legacyWire, err := marshal(diagnostic)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE session_event SET payload=$3 WHERE session_id=$1 AND cursor=$2", j.SessionID, 1, legacyWire); err != nil {
		t.Fatal(err)
	}
	p, verified, err := store.ProtectPrefix(ctx, j, storeID, 0, entryDigests(t, events))
	if err != nil || verified != 0 || p.ProtectedThrough != 0 {
		t.Fatalf("legacy raw event digest unexpectedly protected: %+v, verified %d, err %v", p, verified, err)
	}
	reference, err := canonicalHTTPBodyEntry(diagnostic)
	if err != nil {
		t.Fatal(err)
	}
	digests := entryDigests(t, []*eventlogpb.EventEntry{reference})
	p, verified, err = store.ProtectPrefix(ctx, j, storeID, 0, digests)
	if err != nil || verified != 0 || p.ProtectedThrough != 0 {
		t.Fatalf("synthesized reference proof crossed legacy inline storage: %+v, verified %d, err %v", p, verified, err)
	}
	referenceWire, err := marshal(reference)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE session_event SET payload=$3 WHERE session_id=$1 AND cursor=$2", j.SessionID, 1, referenceWire); err != nil {
		t.Fatal(err)
	}
	p, verified, err = store.ProtectPrefix(ctx, j, storeID, 0, digests)
	if err != nil || verified != 1 || p.ProtectedThrough != 1 {
		t.Fatalf("persisted reference proof = %+v, verified %d, err %v", p, verified, err)
	}
	if err := store.RecordFeedState(ctx, j.SessionID, &historypb.SessionFeedState{
		Attached: &sessionpb.Attached{SessionId: j.SessionID.String(), LastCursor: 1}, Sealed: &sessionpb.Sealed{Cursor: 1},
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err = store.ProtectPrefix(ctx, j, storeID, 0, digests)
	assertError(t, err, ErrConflict)
}

func TestProtectPrefixWaitsForConcurrentRemoval(t *testing.T) {
	events := entries(1, 4)
	store, j, storeID := protectionFixture(t, events)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var pid int
	if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid() FROM session_history WHERE id=$1 FOR UPDATE", j.SessionID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	digests := entryDigests(t, events)
	type outcome struct {
		verified uint64
		err      error
	}
	done := make(chan outcome, 1)
	go func() {
		_, verified, err := store.ProtectPrefix(ctx, j, storeID, 0, digests)
		done <- outcome{verified, err}
	}()
	waitForBackendPID(t, ctx, store.db, `SELECT pid FROM pg_stat_activity
		WHERE wait_event_type='Lock' AND $1=ANY(pg_blocking_pids(pid)) LIMIT 1`, pid)
	if _, err := tx.ExecContext(ctx, "INSERT INTO session_event_removed_range(session_id,first_cursor,last_cursor) VALUES($1,2,2)", j.SessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM session_event WHERE session_id=$1 AND cursor=2", j.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if result := <-done; result.err != nil || result.verified != 1 {
		t.Fatalf("proof raced removal: %+v", result)
	}
}

func TestProtectPrefixRejectsSwappedRowPayloads(t *testing.T) {
	events := entries(1, 2)
	store, j, storeID := protectionFixture(t, events)
	// Same-kind rows of the same encoded length can fool a page reader which
	// keys entries only by decoded cursor. Single-cursor reads would then fail.
	if _, err := store.db.ExecContext(t.Context(), `UPDATE session_event a SET payload=b.payload
		FROM session_event b WHERE a.session_id=$1 AND b.session_id=$1 AND a.cursor<>b.cursor`, j.SessionID); err != nil {
		t.Fatal(err)
	}
	p, verified, err := store.ProtectPrefix(t.Context(), j, storeID, 0, entryDigests(t, events))
	if err == nil || verified != 0 || p.ProtectedThrough != 0 {
		t.Fatalf("swapped rows produced a proof: %+v, verified %d, err %v", p, verified, err)
	}
}
