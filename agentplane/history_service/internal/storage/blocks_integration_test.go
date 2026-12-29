package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	"github.com/agentydragon/ducktape/agentplane/history_service/testing/spans"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	dbpostgres "github.com/agentydragon/ducktape/agentplane/postgres"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func packedRows(t *testing.T, store *Store, sessionID uuid.UUID) (int, int) {
	t.Helper()
	var raw, blocks int
	if err := store.db.QueryRowContext(t.Context(), `SELECT
		(SELECT count(*) FROM session_event WHERE session_id=$1),
		(SELECT count(*) FROM session_event_block WHERE session_id=$1)`, sessionID).Scan(&raw, &blocks); err != nil {
		t.Fatal(err)
	}
	return raw, blocks
}

func executionEvidenceEntry(cursor uint64, boundary bool) *eventlogpb.EventEntry {
	entry := entry(cursor)
	if boundary {
		entry.Event.Observation = &eventpb.Event_BoundaryRecord{BoundaryRecord: &eventpb.BoundaryRecord{
			Boundary: "provider", Direction: "response", Payload: []byte{0, 0xff, byte(cursor)},
			MediaType: "application/octet-stream", CorrelationId: "intent", RecordId: "record",
			FragmentIndex: uint32(cursor % 3), FragmentCount: 3,
		}}
		return entry
	}
	entry.Event.Observation = &eventpb.Event_ExecutionProgress{ExecutionProgress: &eventpb.ExecutionProgress{
		OperationId: "operation", Kind: eventpb.ExecutionProgress_KIND_PROVIDER,
		Phase: eventpb.ExecutionProgress_PHASE_RECEIVED,
	}}
	return entry
}

func TestCompactionBeforeCompletionPreservesAllReadContracts(t *testing.T) {
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: repackTestPackers(t)})
	sessionID := opened(t, store)
	chunks := make([]string, 320)
	for index := range chunks {
		chunks[index] = "text\x00🙂"
	}
	span := spans.CodexReasoning([][]string{chunks})
	prefix := span.Entries[:len(span.Entries)-2]
	prefix[4].ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
	// Small ingress batches cross multiple block boundaries before any completion exists.
	for start := 0; start < len(prefix); start += 31 {
		appendEntries(t, store, sessionID, prefix[start:min(start+31, len(prefix))]...)
	}
	raw, blocks := packedRows(t, store, sessionID)
	if blocks == 0 || raw >= len(prefix)/2 {
		t.Fatalf("compaction left %d singleton rows and %d blocks for %d events", raw, blocks, len(prefix))
	}
	// A newly created reader has compaction disabled, as all API and projector readers do.
	reader := NewStore(store.db, Options{FollowLimits: testFollowLimits})
	assertEntries(t, readPage(t, reader, sessionID, 0, 1000).Entries, prefix...)
	assertEntries(t, readPage(t, reader, sessionID, 37, 17).Entries, prefix[37:54]...)
	for after := uint64(0); after < uint64(len(prefix)); {
		page := followPage(t, reader, sessionID, after)
		assertEntries(t, page.Entries, prefix[after:after+uint64(len(page.Entries))]...)
		if page.ThroughCursor <= after {
			t.Fatal("follow did not advance")
		}
		after = page.ThroughCursor
	}
	filtered := followPage(t, reader, sessionID, 37, historypb.EventKind_EVENT_KIND_NATIVE, historypb.EventKind_EVENT_KIND_NATIVE)
	var native []*eventlogpb.EventEntry
	for _, entry := range prefix[37:] {
		if entry.Event.GetNative() != nil {
			native = append(native, entry)
		}
	}
	assertEntries(t, filtered.Entries, native[:testFollowEntries]...)
	for _, reverse := range []bool{false, true} {
		var before, after *uint64
		want := prefix[37:54]
		if reverse {
			before = pointer(55)
		} else {
			after = pointer(37)
		}
		page := observationPage(t, reader, sessionID, before, after, 17)
		for index, observation := range page.Observations {
			if observation.Cursor != want[index].Cursor || int32(observation.Kind) != observationNumber(want[index]) {
				t.Fatalf("observation %d: %+v", index, observation)
			}
		}
	}
	sequences := []uint64{32, 1, 128, 32, uint64(len(prefix)), uint64(len(prefix) + 9)}
	page, err := reader.ReadSequences(t.Context(), sessionID, sequences, 2)
	if err != nil {
		t.Fatal(err)
	}
	for index, sequence := range sequences {
		if sequence > uint64(len(prefix)) {
			if page.Reads[index].NextEntry != nil {
				t.Fatal("read past tail returned an entry")
			}
			continue
		}
		if page.Reads[index].Unstored || !proto.Equal(page.Reads[index].NextEntry, prefix[sequence-1]) {
			t.Fatalf("sequence %d differs", sequence)
		}
	}
	appendEntries(t, reader, sessionID, prefix[31:39]...)
	changed := proto.CloneOf(prefix[32])
	changed.Event.Observation = &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{ItemId: "changed", Text: "conflict"}}
	if _, err := reader.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{changed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting packed replay: %v", err)
	}
	// Disabling writes and appending a completion does not invalidate previously packed history.
	appendEntries(t, reader, sessionID, span.Entries[len(prefix):]...)
	assertEntries(t, readPage(t, reader, sessionID, 0, 1000).Entries, span.Entries...)
}

func TestSettlementPrunesPackedPairsWithoutLosingInterleavedFrames(t *testing.T) {
	provider, reader := metrics.New(t)
	appendMetrics, err := NewAppendMetrics(provider.Meter("history-storage-test"))
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, AppendMetrics: appendMetrics, EventPackers: repackTestPackers(t), SettleDeltas: true})
	sessionID := opened(t, store)
	chunks := make([]string, 80)
	for index := range chunks {
		chunks[index] = "hello"
	}
	span := spans.ClaudeText(chunks, spans.TextOptions{Interpose: func(s *spans.Span) {
		s.Native(map[string]any{"type": "test-extra-frame"})
	}})
	prefix := span.Entries[:len(span.Entries)-2]
	appendEntries(t, store, sessionID, prefix...)
	if _, blocks := packedRows(t, store, sessionID); blocks == 0 {
		t.Fatal("prefix was not packed")
	}
	appendEntries(t, store, sessionID, span.Entries[len(prefix):]...)
	page := readPage(t, store, sessionID, 0, 1000)
	want := append([]*eventlogpb.EventEntry{}, span.Entries[:2]...)
	want = append(want, span.Entries[len(span.Entries)-3:]...)
	assertEntries(t, page.Entries, want...)
	if len(page.Settlements) != 1 || page.Settlements[0].ChunkCount != 80 {
		t.Fatalf("settlements: %v", page.Settlements)
	}
	storageMetric := metrics.Collect(t, reader)["agentplane_history_storage_events_total"]
	storageEvents, ok := storageMetric.Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("storage events metric = %+v", storageMetric)
	}
	var settlementSurvivors int64
	for _, point := range storageEvents.DataPoints {
		operation, exists := point.Attributes.Value(attribute.Key("operation"))
		if exists && operation.AsString() == storageOperationSettlementSurvivorInsert {
			settlementSurvivors += point.Value
		}
	}
	if settlementSurvivors == 0 {
		t.Fatal("settlement did not report any packed-block survivor writes")
	}
	reads, err := store.ReadSequences(t.Context(), sessionID, []uint64{3, prefix[len(prefix)-1].Cursor}, 10)
	if err != nil || !reads.Reads[0].Unstored || !proto.Equal(reads.Reads[1].NextEntry, prefix[len(prefix)-1]) {
		t.Fatalf("settled and retained packed sequences: %v, %v", reads, err)
	}
}

func TestLongUnfinishedItemIsCompactedBeyondSettlementScanLimit(t *testing.T) {
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: repackTestPackers(t)})
	sessionID := opened(t, store)
	chunks := make([]string, 10_050)
	for index := range chunks {
		chunks[index] = "token "
	}
	span := spans.CodexReasoning([][]string{chunks})
	prefix := span.Entries[:len(span.Entries)-2]
	appendEntries(t, store, sessionID, prefix...)
	raw, blocks := packedRows(t, store, sessionID)
	if blocks == 0 || raw+blocks > len(prefix)/20 {
		t.Fatalf("%d events occupy %d rows and %d blocks", len(prefix), raw, blocks)
	}
	for _, after := range []uint64{0, 5001, uint64(len(prefix) - 20)} {
		page := readPage(t, store, sessionID, after, 17)
		assertEntries(t, page.Entries, prefix[after:after+uint64(len(page.Entries))]...)
	}
	var stored int64
	if err := store.db.QueryRowContext(t.Context(), `SELECT COALESCE(sum(size),0) FROM (
		SELECT pg_column_size(payload) AS size FROM session_event WHERE session_id=$1
		UNION ALL SELECT pg_column_size(payload) FROM session_event_block WHERE session_id=$1) storage`, sessionID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var original int64
	for _, entry := range prefix {
		original += int64(proto.Size(entry))
	}
	if stored >= original/2 {
		t.Fatalf("packed payloads %d bytes, original %d", stored, original)
	}
}

func TestCompactionLeavesOversizedFramesReadable(t *testing.T) {
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: repackTestPackers(t)})
	sessionID := opened(t, store)
	batch := []*eventlogpb.EventEntry{nativeEntry(1, strings.Repeat("large", testFollowBytes))}
	batch = append(batch, nativeEntry(2, strings.Repeat("a", 128<<10+1)), nativeEntry(3, strings.Repeat("b", 128<<10+1)))
	for cursor := uint64(4); cursor < 104; cursor++ {
		batch = append(batch, nativeEntry(cursor, "small"))
	}
	appendEntries(t, store, sessionID, batch...)
	if _, blocks := packedRows(t, store, sessionID); blocks == 0 {
		t.Fatal("oversized frames blocked packing of later small frames")
	}
	first := followPage(t, store, sessionID, 0)
	assertEntries(t, first.Entries, batch[0])
	if first.ThroughCursor != 1 {
		t.Fatalf("oversized frame advanced to %d", first.ThroughCursor)
	}
	assertEntries(t, followPage(t, store, sessionID, 1).Entries, batch[1:]...)
}

func TestCorruptPackedContentOrIndexFailsBodyRead(t *testing.T) {
	for _, corrupt := range []string{
		"UPDATE session_event_block SET payload=$2 WHERE session_id=$1",
		"UPDATE session_event_block SET sizes[1]=sizes[1]+1 WHERE session_id=$1 AND $2::bytea IS NOT NULL",
	} {
		store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: repackTestPackers(t)})
		id := opened(t, store)
		var batch []*eventlogpb.EventEntry
		for cursor := uint64(1); cursor <= 80; cursor++ {
			batch = append(batch, nativeEntry(cursor, "frame"))
		}
		appendEntries(t, store, id, batch...)
		if _, err := store.db.ExecContext(t.Context(), corrupt, id, []byte("APB\x01\x00\x00\x00\x09invalid")); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ReadPage(t.Context(), id, 0, 128); err == nil {
			t.Fatal("corrupt block was served as valid history")
		}
	}
}

func TestReadVersionedSparseBlockOfPreviouslyUnpackedKind(t *testing.T) {
	store := testStore(t)
	id := opened(t, store)
	originals := []*eventlogpb.EventEntry{entry(1), executionEvidenceEntry(2, true), entry(3)}
	appendEntries(t, store, id, originals...)
	p, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 65536, TargetEntries: 32, Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	a, err := marshal(originals[0])
	if err != nil {
		t.Fatal(err)
	}
	b, err := nonCanonicalCursorWire(originals[2])
	if err != nil {
		t.Fatal(err)
	}
	wire, err := p.Encode([][]byte{a, b})
	if err != nil {
		t.Fatal(err)
	}
	kind := observationNumber(originals[0])
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
    VALUES($1,1,3,$2,'{1,3}',ARRAY[$3::bigint,$4::bigint],$5)`, id, kind, len(a), proto.Size(originals[2]), wire); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `DELETE FROM session_event WHERE session_id=$1 AND cursor IN (1,3)`, id); err != nil {
		t.Fatal(err)
	}
	assertEntries(t, readPage(t, store, id, 0, 3).Entries, originals...)
	assertEntries(t, followPage(t, store, id, 1, historypb.EventKind(kind)).Entries, originals[2])
	reads, err := store.ReadSequences(t.Context(), id, []uint64{1, 2, 3}, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range reads.Reads {
		if !proto.Equal(r.NextEntry, originals[i]) {
			t.Fatalf("sequence %d lost", i+1)
		}
	}
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	refs, err := eventReferences(t.Context(), tx, id, 0, 2, nil, 2, true)
	if err != nil || len(refs) != 2 || refs[0].cursor != 2 || refs[1].cursor != 1 {
		t.Fatalf("reverse: %+v, %v", refs, err)
	}
	if err := deleteEventRangesObserved(t.Context(), blockReadLimits{}, tx, id, []*historypb.CursorRange{{First: 1, Last: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	refs, err = eventReferences(t.Context(), tx, id, 2, 3, nil, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	surviving, err := loadEntries(t.Context(), blockReadLimits{}, tx, id, refs)
	if err != nil || len(surviving) != 1 || !proto.Equal(surviving[0], originals[2]) {
		t.Fatalf("after removal: %v, %v", surviving, err)
	}
	var stored []byte
	if err := tx.QueryRowContext(t.Context(), `SELECT payload FROM session_event WHERE session_id=$1 AND cursor=3`, id).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, b) {
		t.Fatal("range deletion rewrote the surviving versioned frame")
	}
}

func TestVersionedWriterPacksLargeBoundaryOnCrossing(t *testing.T) {
	p, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 2 << 20, TargetEntries: 32, Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	store := NewStore(testDB(t), Options{FollowLimits: testFollowLimits, EventPackers: map[historypb.EventKind]*eventblock.Packer{historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD: p}})
	id := opened(t, store)
	var original []*eventlogpb.EventEntry
	for i := uint64(1); i <= 4; i++ {
		e := executionEvidenceEntry(i, true)
		e.Event.GetBoundaryRecord().Payload = []byte(strings.Repeat("journal", 100000))
		appendEntries(t, store, id, e)
		original = append(original, e)
		if i == 2 {
			if raw, blocks := packedRows(t, store, id); raw != 2 || blocks != 0 {
				t.Fatalf("early seal: %d %d", raw, blocks)
			}
		}
	}
	if raw, blocks := packedRows(t, store, id); raw != 1 || blocks != 1 {
		t.Fatalf("after crossing: %d rows, %d blocks", raw, blocks)
	}
	got, err := store.ReadSequences(t.Context(), id, []uint64{1, 2, 3, 4}, 4)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range got.Reads {
		if !proto.Equal(r.NextEntry, original[i]) {
			t.Fatalf("read differs at %d", i+1)
		}
	}
}

func repackTestPackers(t *testing.T) map[historypb.EventKind]*eventblock.Packer {
	t.Helper()
	return historytesting.EventPackers(t, 32)
}

func repackTestEntries(count int) []*eventlogpb.EventEntry {
	entries := make([]*eventlogpb.EventEntry, 0, count)
	for index := range count {
		cursor := uint64(index + 1)
		if index%2 == 0 {
			entries = append(entries, nativeEntry(cursor, strings.Repeat("stable-payload-", 80)))
		} else {
			entries = append(entries, executionEvidenceEntry(cursor, index%4 == 1))
		}
	}
	if len(entries) > 5 {
		entries[5].ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
	}
	return entries
}

func nonCanonicalCursorWire(entry *eventlogpb.EventEntry) ([]byte, error) {
	wire, err := proto.Marshal(entry)
	if err != nil {
		return nil, err
	}
	number, typ, tagSize := protowire.ConsumeTag(wire)
	if tagSize < 0 {
		return nil, protowire.ParseError(tagSize)
	}
	value, valueSize := protowire.ConsumeVarint(wire[tagSize:])
	if valueSize < 0 {
		return nil, protowire.ParseError(valueSize)
	}
	if number != 1 || typ != protowire.VarintType || value != entry.GetCursor() || value >= 128 {
		return nil, errors.New("fixture cursor does not have the expected wire representation")
	}
	prefix := protowire.AppendTag(nil, 1, protowire.VarintType)
	prefix = append(prefix, byte(value)|0x80, 0)
	return append(prefix, wire[tagSize+valueSize:]...), nil
}

func seedBlockFromRows(t *testing.T, db *sql.DB, sessionID uuid.UUID, cursors []int64) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT cursor,kind,payload FROM session_event
		WHERE session_id=$1 AND cursor=ANY($2::bigint[]) ORDER BY cursor`, sessionID, pq.Array(cursors))
	if err != nil {
		t.Fatal(err)
	}
	var wire [][]byte
	var values, sizes []int64
	var firstKind historypb.EventKind
	for rows.Next() {
		var cursor uint64
		var kind historypb.EventKind
		var payload []byte
		if err := rows.Scan(&cursor, &kind, &payload); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		entry, err := unmarshalRawEntry(payload)
		if err != nil || entry.GetCursor() != cursor || historypb.EventKind(observationNumber(entry)) != kind {
			rows.Close()
			t.Fatalf("invalid fixture frame at %d: %v", cursor, err)
		}
		if len(wire) == 0 {
			firstKind = kind
		}
		wire, values, sizes = append(wire, bytes.Clone(payload)), append(values, int64(cursor)), append(sizes, int64(proto.Size(entry)))
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(wire) != len(cursors) || len(wire) == 0 {
		t.Fatalf("loaded %d fixture frames for %d cursors", len(wire), len(cursors))
	}
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: eventblock.MaxBytes, TargetEntries: eventblock.MaxEntries, Level: 1})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := packer.Encode(wire)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbpostgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `DELETE FROM session_event WHERE session_id=$1 AND cursor=ANY($2::bigint[])`, sessionID, pq.Array(values)); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO session_event_block
			(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload) VALUES($1,$2,$3,$4,$5,$6,$7)`,
			sessionID, values[0], values[len(values)-1], firstKind, pq.Array(values), pq.Array(sizes), payload)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func waitForBackendPID(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) int {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var pid int
		err := db.QueryRowContext(ctx, query, args...).Scan(&pid)
		if err == nil {
			return pid
		}
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("query for PostgreSQL backend PID: %v", err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for PostgreSQL backend PID: %v", ctx.Err())
		case <-ticker.C:
		}
	}
}

func TestSparseReadsAcrossBlockBatches(t *testing.T) {
	store := testStore(t)
	id := opened(t, store)
	var sequences []uint64
	for i := 1; i <= blockReadBatch+1; i++ {
		cursor := uint64(i)
		appendEntries(t, store, id, nativeEntry(cursor, "sparse"))
		seedBlockFromRows(t, store.db, id, []int64{int64(i)})
		sequences = append(sequences, blockReadBatch+2-cursor)
	}
	sequences = append(sequences, 1)
	page, err := store.ReadSequences(t.Context(), id, sequences, len(sequences))
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Reads) != len(sequences) {
		t.Fatalf("got %d reads, want %d", len(page.Reads), len(sequences))
	}
	for i, want := range sequences {
		if got := page.Reads[i].NextEntry.GetCursor(); got != want {
			t.Fatalf("read %d: got cursor %d, want %d", i, got, want)
		}
	}
}
