package sessionstore

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/history_service/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	postgresdb "github.com/agentydragon/ducktape/agentplane/postgres"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

func TestAuditJournalHistoryMatchesPackedPrefixWithoutWrites(t *testing.T) {
	fixture := newJournalAuditFixture(t)
	installJournalAuditWriteGuards(t, fixture.store.DB(), "sampler_event", "sampler_event_block", "sampler_export_checkpoint", "sampler_session", "sampler_conversation")
	installJournalAuditWriteGuards(t, fixture.historyDB, "session_history", "session_event", "session_event_block")

	// Start inside both sparse blocks. Their first cursors precede this page, and
	// the two blocks have distinct event kinds.
	pageTx := mustBeginReadOnly(t, fixture.historyDB)
	pageEntries, _, blocksRead, _, overLimit, err := readAuditHistoryEntries(t.Context(), pageTx, fixture.session.ID, []int64{3, 4}, 1<<20)
	_ = pageTx.Rollback()
	if err != nil {
		t.Fatal(err)
	}
	if overLimit || blocksRead != 2 || !sameAuditEntry(fixture.entries[2], pageEntries[3]) || !sameAuditEntry(fixture.entries[3], pageEntries[4]) {
		t.Fatalf("sparse History page: overLimit=%v blocksRead=%d entries=%v", overLimit, blocksRead, pageEntries)
	}

	localBefore := auditLocalStorageCounts(t, fixture.store.DB(), fixture.session.ID)
	historyBefore := auditHistoryStorageCounts(t, fixture.historyDB, fixture.session.ID)
	result, err := fixture.store.AuditJournalHistory(t.Context(), fixture.historyDB, JournalAuditOptions{
		SessionID: fixture.session.ID, Destination: "history", RecentTail: 1,
		MaxSessions: 1, MaxEntriesPerSession: 100, MaxEncodedBytesPerSession: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Sessions) != 1 {
		t.Fatalf("got %d audited Sessions, want 1", len(result.Sessions))
	}
	got := result.Sessions[0]
	if !got.Quiescent || got.Cursor != 5 || got.Checkpoint != 4 || got.HistoryCursor != 5 ||
		got.ExactMatchedThrough != 4 || got.ExactMatchedEntries != 4 || got.ExactMatchedRows != 1 || got.ExactMatchedBlocks != 1 ||
		got.ExactMatchedEncodedBytes != int64(len(fixture.packedPayload)) || got.Blocker != "prefix_matched_unprotected" || got.HistoryProtection != "absent" {
		t.Fatalf("unexpected audit session: %+v", got)
	}
	if got.ReclaimableEntries != 0 || got.ReclaimableRows != 0 || got.ReclaimableBlocks != 0 || got.ReclaimableEncodedBytes != 0 ||
		result.Totals.ReclaimableEntries != 0 || result.Totals.ReclaimableRows != 0 || result.Totals.ReclaimableBlocks != 0 || result.Totals.ReclaimableEncodedBytes != 0 {
		t.Fatalf("audit reported reclaimable data: session=%+v totals=%+v", got, result.Totals)
	}
	if localAfter := auditLocalStorageCounts(t, fixture.store.DB(), fixture.session.ID); localAfter != localBefore {
		t.Fatalf("audit changed Sampler storage: before=%v after=%v", localBefore, localAfter)
	}
	if historyAfter := auditHistoryStorageCounts(t, fixture.historyDB, fixture.session.ID); historyAfter != historyBefore {
		t.Fatalf("audit changed History storage: before=%v after=%v", historyBefore, historyAfter)
	}
}

func TestAuditJournalRejectsDifferentHistoryBinding(t *testing.T) {
	for _, tc := range []struct{ name, statement string }{
		{"source", "UPDATE session_history SET source_id='other-source'"},
		{"service", "UPDATE session_history SET writer_service_uri='spiffe://agentplane/other'"},
		{"identity successor", "UPDATE session_history SET execution_identity_uid='other-uid'"},
		{"environment name", "UPDATE session_history SET environment_name='other-name'"},
		{"environment successor", "UPDATE session_history SET environment_uid='other-uid'"},
		{"missing environment", "UPDATE session_history SET environment_name=NULL, environment_uid=NULL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newJournalAuditFixture(t)
			postgres.Exec(t, f.historyDB, tc.statement)
			result, err := f.store.AuditJournalHistory(t.Context(), f.historyDB, JournalAuditOptions{
				SessionID: f.session.ID, Destination: "history", RecentTail: 1,
				MaxSessions: 1, MaxEntriesPerSession: 100, MaxEncodedBytesPerSession: 1 << 20,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Sessions[0]; got.Blocker != "history_binding_mismatch" || got.ExactMatchedEntries != 0 || got.HistoryRowsRead != 0 {
				t.Fatalf("audit accepted a different binding: %+v", got)
			}
		})
	}
}

func TestAuditJournalHistoryBoundsAndStopsPrefix(t *testing.T) {
	tests := []struct {
		name             string
		recentTail       uint64
		maxEntries       int
		maxBytes         int64
		splitLocal       bool
		inlineDiagnostic bool
		pendingBodyAt    uint64
		historyCase      string
		blocker          string
		blockedAt        uint64
		truncated        bool
		matchedEntries   int64
		matchedThrough   uint64
		missing          int64
		mismatched       int64
		historyRowsRead  int64
	}{
		{name: "entry cap does not split a physical block", recentTail: 1, maxEntries: 3, maxBytes: 1 << 20, blocker: "inspection_budget", blockedAt: 1, truncated: true},
		{name: "byte cap stops before a physical block", recentTail: 1, maxEntries: 100, maxBytes: 1, blocker: "inspection_budget", blockedAt: 1, truncated: true},
		{name: "recent tail crossing retains whole block", recentTail: 2, maxEntries: 100, maxBytes: 1 << 20, blocker: "recent_tail_block_boundary", blockedAt: 1},
		{name: "ordinary boundary payload remains eligible", recentTail: 1, maxEntries: 100, maxBytes: 1 << 20, blocker: "prefix_matched_unprotected", matchedEntries: 4, matchedThrough: 4, historyRowsRead: 2},
		{name: "provider wire inline payload blocks", recentTail: 1, maxEntries: 100, maxBytes: 1 << 20, inlineDiagnostic: true, blocker: "inline_diagnostic_payload", blockedAt: 3},
		{name: "pending HTTP body at old destination blocks", recentTail: 1, maxEntries: 100, maxBytes: 1 << 20, pendingBodyAt: 2, blocker: "pending_http_body", blockedAt: 2},
		{name: "missing History entry ends matched prefix", recentTail: 1, maxEntries: 100, maxBytes: 1 << 20, splitLocal: true, historyCase: "missing", blocker: "history_missing", blockedAt: 3, matchedEntries: 1, matchedThrough: 1, missing: 1, historyRowsRead: 2},
		{name: "mismatched History entry ends matched prefix", recentTail: 1, maxEntries: 100, maxBytes: 1 << 20, splitLocal: true, historyCase: "mismatched", blocker: "history_entry_mismatch", blockedAt: 4, matchedEntries: 1, matchedThrough: 1, mismatched: 1, historyRowsRead: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newJournalAuditFixture(t)
			if tt.splitLocal {
				splitAuditLocalBlock(t, fixture)
			}
			if tt.inlineDiagnostic {
				setAuditInlineProviderWire(t, fixture)
			}
			switch tt.historyCase {
			case "missing":
				if _, err := fixture.historyDB.ExecContext(t.Context(), `DELETE FROM session_event_block WHERE session_id=$1 AND first_cursor=1`, fixture.session.ID); err != nil {
					t.Fatal(err)
				}
				insertAuditHistoryBlock(t, fixture.historyDB, fixture.session.ID, fixture.entries[0])
			case "mismatched":
				if _, err := fixture.historyDB.ExecContext(t.Context(), `DELETE FROM session_event_block WHERE session_id=$1 AND first_cursor=2`, fixture.session.ID); err != nil {
					t.Fatal(err)
				}
				changed := proto.CloneOf(fixture.entries[3])
				changed.Origin.Sequence++
				insertAuditHistoryBlock(t, fixture.historyDB, fixture.session.ID, fixture.entries[1], changed)
			}
			if tt.pendingBodyAt != 0 {
				if _, err := fixture.store.DB().ExecContext(t.Context(), `INSERT INTO sampler_http_body(session_id,sequence,destination,payload)
					VALUES($1,$2,'old-history-target',$3)`, fixture.session.ID, tt.pendingBodyAt, []byte("pending body")); err != nil {
					t.Fatal(err)
				}
			}
			installJournalAuditWriteGuards(t, fixture.store.DB(), "sampler_event", "sampler_event_block", "sampler_export_checkpoint", "sampler_session", "sampler_conversation", "sampler_http_body")
			installJournalAuditWriteGuards(t, fixture.historyDB, "session_history", "session_event", "session_event_block")

			result, err := fixture.store.AuditJournalHistory(t.Context(), fixture.historyDB, JournalAuditOptions{
				SessionID: fixture.session.ID, Destination: "history", RecentTail: tt.recentTail,
				MaxSessions: 1, MaxEntriesPerSession: tt.maxEntries, MaxEncodedBytesPerSession: tt.maxBytes,
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Sessions) != 1 {
				t.Fatalf("got %d audited Sessions, want 1", len(result.Sessions))
			}
			got := result.Sessions[0]
			if got.Blocker != tt.blocker || got.BlockedAt != tt.blockedAt || got.InspectionTruncated != tt.truncated ||
				got.ExactMatchedEntries != tt.matchedEntries || got.ExactMatchedThrough != tt.matchedThrough ||
				got.HistoryMissingEntries != tt.missing || got.HistoryMismatchedEntries != tt.mismatched || got.HistoryRowsRead != tt.historyRowsRead {
				t.Fatalf("unexpected bounded audit: %+v", got)
			}
			if got.ReclaimableEntries != 0 || got.ReclaimableRows != 0 || got.ReclaimableBlocks != 0 || got.ReclaimableEncodedBytes != 0 {
				t.Fatalf("bounded audit reported reclaimable data: %+v", got)
			}
		})
	}
}

type journalAuditFixture struct {
	store         *Store
	session       *Session
	historyDB     *sql.DB
	entries       []*eventlogpb.EventEntry
	packedPayload []byte
}

func newJournalAuditFixture(t *testing.T) journalAuditFixture {
	t.Helper()
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAuditEvents(t, store, session.ID,
		&eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{BoundaryRecord: &eventpb.BoundaryRecord{
			Boundary: "tool", Direction: "result", MediaType: "application/octet-stream", Payload: []byte("ordinary tool evidence"),
		}}},
		&eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}},
		&eventpb.Event{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{ItemId: "tail", Text: "recent"}}},
	)
	session, err := store.GetSession(t.Context(), session.ID, "fixture-account")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := readJournalRange(t.Context(), store.DB(), session.ID, 1, 4)
	if err != nil {
		t.Fatal(err)
	}
	entries[0].GetEvent().Observation = &eventpb.Event_BoundaryRecord{BoundaryRecord: &eventpb.BoundaryRecord{
		Boundary: "tool", Direction: "result", MediaType: "application/octet-stream", Payload: []byte("ordinary initial tool evidence"),
	}}
	packedPayload := encodeAuditTestBlock(t, entries)
	if _, err := store.DB().ExecContext(t.Context(), `DELETE FROM sampler_event WHERE session_id=$1 AND sequence<=4`, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_event_block(session_id,first_sequence,last_sequence,payload)
		VALUES($1,1,4,$2)`, session.ID, packedPayload); err != nil {
		t.Fatal(err)
	}
	if err := store.CommitCheckpoint(t.Context(), session.ID, "history", 4); err != nil {
		t.Fatal(err)
	}
	historyDB := newJournalAuditHistoryDB(t)
	insertAuditHistorySession(t, historyDB, session, 5)
	insertAuditHistoryBlock(t, historyDB, session.ID, entries[0], entries[2])
	insertAuditHistoryBlock(t, historyDB, session.ID, entries[1], entries[3])
	return journalAuditFixture{store: store, session: session, historyDB: historyDB, entries: entries, packedPayload: packedPayload}
}

func setAuditInlineProviderWire(t *testing.T, fixture journalAuditFixture) {
	t.Helper()
	changed := proto.CloneOf(fixture.entries[2])
	boundary := changed.GetEvent().GetBoundaryRecord()
	boundary.Boundary = "provider_wire"
	boundary.Direction = "received"
	boundary.Payload = []byte("inline provider response")
	boundary.HttpBodySha256 = nil
	fixture.entries[2] = changed
	localBlock := encodeAuditTestBlock(t, fixture.entries[:4])
	if _, err := fixture.store.DB().ExecContext(t.Context(), `UPDATE sampler_event_block SET payload=$2
		WHERE session_id=$1 AND first_sequence=1`, fixture.session.ID, localBlock); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.historyDB.ExecContext(t.Context(), `DELETE FROM session_event_block WHERE session_id=$1 AND first_cursor=1`, fixture.session.ID); err != nil {
		t.Fatal(err)
	}
	insertAuditHistoryBlock(t, fixture.historyDB, fixture.session.ID, fixture.entries[0], changed)
}

func splitAuditLocalBlock(t *testing.T, fixture journalAuditFixture) {
	t.Helper()
	if _, err := fixture.store.DB().ExecContext(t.Context(), `DELETE FROM sampler_event_block WHERE session_id=$1 AND first_sequence=1`, fixture.session.ID); err != nil {
		t.Fatal(err)
	}
	row, err := eventcodec.Encode(marshalAuditEntry(t, fixture.entries[0]))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.store.DB().ExecContext(t.Context(), `INSERT INTO sampler_event(session_id,sequence,entry) VALUES($1,1,$2)`, fixture.session.ID, row); err != nil {
		t.Fatal(err)
	}
	block := encodeAuditTestBlock(t, fixture.entries[1:4])
	if _, err := fixture.store.DB().ExecContext(t.Context(), `INSERT INTO sampler_event_block(session_id,first_sequence,last_sequence,payload)
		VALUES($1,2,4,$2)`, fixture.session.ID, block); err != nil {
		t.Fatal(err)
	}
}

func TestReadAuditHistoryEntriesRejectsDuplicateStorage(t *testing.T) {
	historyDB := newJournalAuditHistoryDB(t)
	entry := &eventlogpb.EventEntry{
		Cursor: 1,
		Origin: &eventlogpb.EventOrigin{SourceId: "source", Sequence: 1},
		Event:  &eventpb.Event{Observation: &eventpb.Event_ExecutionProgress{ExecutionProgress: &eventpb.ExecutionProgress{OperationId: "one"}}},
	}
	frame := marshalAuditEntry(t, entry)
	block := encodeAuditFrames(t, [][]byte{frame})
	const sessionID = "00000000-0000-4000-8000-000000000001"
	postgres.Exec(t, historyDB, `INSERT INTO session_history(id,last_cursor) VALUES($1,1)`, sessionID)
	if _, err := historyDB.ExecContext(t.Context(), `INSERT INTO session_event(session_id,cursor,payload,kind) VALUES($1,1,$2,$3)`, sessionID, frame, eventKind(entry)); err != nil {
		t.Fatal(err)
	}
	if _, err := historyDB.ExecContext(t.Context(), `INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
		VALUES($1,1,1,$2,$3,$4,$5)`, sessionID, eventKind(entry), pq.Array([]int64{1}), pq.Array([]int32{int32(len(frame))}), block); err != nil {
		t.Fatal(err)
	}
	tx := mustBeginReadOnly(t, historyDB)
	defer tx.Rollback()
	_, _, _, _, _, err := readAuditHistoryEntries(t.Context(), tx, sessionID, []int64{1}, 1<<20)
	if err == nil || !strings.Contains(err.Error(), "overlapping History storage at cursor 1") {
		t.Fatalf("read duplicate singleton and block: got %v, want overlap error", err)
	}
}

func appendAuditEvents(t *testing.T, store *Store, sessionID string, events ...*eventpb.Event) {
	t.Helper()
	err := store.transaction(t.Context(), "sampler.test_journal_audit_append", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		for _, event := range events {
			if _, err := store.appendEvent(ctx, tx, session, event); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func newJournalAuditHistoryDB(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	// This private clone starts with Sampler's schema. History bootstraps an empty database.
	postgres.Exec(t, db, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	if err := historytesting.SetupIntegrationDatabase(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertAuditHistorySession(t *testing.T, db *sql.DB, session *Session, cursor uint64) {
	t.Helper()
	configuration := new(sessionconfig.Configuration)
	if err := proto.Unmarshal(session.Configuration, configuration); err != nil {
		t.Fatal(err)
	}
	identity, executor := configuration.GetExecutionIdentity(), configuration.GetExecutor().GetTarget()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO session_history(id,source_id,last_cursor,writer_service_uri,
		execution_identity_name,execution_identity_uid,environment_name,environment_uid)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, session.ID, session.SourceID, cursor, peertls.CentralSamplerURI,
		identity.GetName(), identity.GetUid(), executor.GetName(), executor.GetUid()); err != nil {
		t.Fatal(err)
	}
}

func insertAuditHistoryBlock(t *testing.T, db *sql.DB, sessionID string, entries ...*eventlogpb.EventEntry) {
	t.Helper()
	if len(entries) == 0 {
		t.Fatal("History block must contain entries")
	}
	frames := make([][]byte, len(entries))
	cursors := make([]int64, len(entries))
	sizes := make([]int32, len(entries))
	kind := eventKind(entries[0])
	for index, entry := range entries {
		if eventKind(entry) != kind {
			t.Fatalf("History block contains mixed event kinds: %d and %d", kind, eventKind(entry))
		}
		frames[index] = marshalAuditEntry(t, entry)
		cursors[index] = int64(entry.GetCursor())
		sizes[index] = int32(len(frames[index]))
	}
	payload := encodeAuditFrames(t, frames)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
		VALUES($1,$2,$3,$4,$5,$6,$7)`, sessionID, cursors[0], cursors[len(cursors)-1], kind,
		pq.Array(cursors), pq.Array(sizes), payload); err != nil {
		t.Fatal(err)
	}
}

func encodeAuditTestBlock(t *testing.T, entries []*eventlogpb.EventEntry) []byte {
	t.Helper()
	frames := make([][]byte, len(entries))
	for index, entry := range entries {
		frames[index] = marshalAuditEntry(t, entry)
	}
	return encodeAuditFrames(t, frames)
}

func marshalAuditEntry(t *testing.T, entry *eventlogpb.EventEntry) []byte {
	t.Helper()
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func encodeAuditFrames(t *testing.T, frames [][]byte) []byte {
	t.Helper()
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: eventblock.MaxBytes, TargetEntries: len(frames), Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := packer.Encode(frames)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func mustBeginReadOnly(t *testing.T, db *sql.DB) *sql.Tx {
	t.Helper()
	options := postgresdb.SnapshotOptions()
	tx, err := db.BeginTx(t.Context(), &options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func auditLocalStorageCounts(t *testing.T, db *sql.DB, sessionID string) [3]int64 {
	t.Helper()
	var counts [3]int64
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM sampler_event WHERE session_id=$1),
		(SELECT count(*) FROM sampler_event_block WHERE session_id=$1),
		(SELECT cursor FROM sampler_export_checkpoint WHERE session_id=$1 AND destination='history')`, sessionID).
		Scan(&counts[0], &counts[1], &counts[2])
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

func auditHistoryStorageCounts(t *testing.T, db *sql.DB, sessionID string) [3]int64 {
	t.Helper()
	var counts [3]int64
	err := db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM session_event WHERE session_id=$1),
		(SELECT count(*) FROM session_event_block WHERE session_id=$1),
		(SELECT last_cursor FROM session_history WHERE id=$1)`, sessionID).
		Scan(&counts[0], &counts[1], &counts[2])
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

func installJournalAuditWriteGuards(t *testing.T, db *sql.DB, tables ...string) {
	t.Helper()
	postgres.Exec(t, db, `CREATE FUNCTION reject_journal_audit_test_write() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'audit attempted a write'; END $$`)
	for _, table := range tables {
		if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER reject_journal_audit_test_write
			BEFORE INSERT OR UPDATE OR DELETE ON `+table+` FOR EACH ROW EXECUTE FUNCTION reject_journal_audit_test_write()`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAuditOnlyCountsRetainedSuffix(t *testing.T) {
	fixture := newJournalAuditFixture(t)
	splitAuditLocalBlock(t, fixture)
	simulateReclaimedRows(t, fixture.store, fixture.session.ID, 1)
	result, err := fixture.store.AuditJournalHistory(t.Context(), fixture.historyDB, JournalAuditOptions{
		SessionID: fixture.session.ID, Destination: "history", RecentTail: 1, MaxSessions: 1, MaxEntriesPerSession: 100, MaxEncodedBytesPerSession: 1 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Sessions[0]; got.ReclaimedThrough != 1 || got.ExactMatchedEntries != 3 || got.ExactMatchedThrough != 4 {
		t.Fatalf("suffix audit: %+v", got)
	}
}
