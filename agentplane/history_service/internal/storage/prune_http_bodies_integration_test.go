package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func allowPruneHTTPBodyBatch(context.Context, int64) error { return nil }

func newPruneHTTPBodyTestStore(t *testing.T, legacy *Store, retention string) *Store {
	t.Helper()
	policy, err := ParseHTTPBodyRetention(retention)
	if err != nil {
		t.Fatal(err)
	}
	return NewStore(legacy.db, Options{
		HTTPBodyRetention: &policy, SamplerServiceActor: testSamplerSPIFFEID,
		EventPackers: repackTestPackers(t),
	})
}

func TestPruneLegacyHTTPBodiesMixedStorage(t *testing.T) {
	legacy, sessionID, identity := samplerHTTPBodyStore(t, nil)
	now := time.Now().UTC()
	old, young := now.Add(-2*time.Hour), now
	body := bytes.Repeat([]byte{0x22, 0x00, 0xff}, 1000)
	unrelated := entryFrom("sampler-http-body-journal", 3, false)
	entries := []*eventlogpb.EventEntry{
		samplerHTTPBodyEntry(1, body, false, old),
		samplerHTTPBodyEntry(2, body, false, old),
		unrelated,
		samplerHTTPBodyEntry(4, body, false, young),
		samplerHTTPBodyEntry(5, body, false, old),
		samplerHTTPBodyEntry(6, body, false, young),
		samplerHTTPBodyEntry(7, body, false, old),
	}
	for _, entry := range entries {
		if boundary := entry.GetEvent().GetBoundaryRecord(); boundary != nil {
			boundary.MediaType, boundary.RecordId, boundary.CorrelationId = "application/octet-stream", "test-record", "test-operation"
			boundary.ParentId, boundary.FragmentIndex, boundary.FragmentCount = "test-parent", 1, 2
			boundary.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
			entry.Event.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
			entry.ProtoReflect().SetUnknown([]byte{0xa0, 0x06, 0x01})
		}
	}
	entries[6].Event.GetBoundaryRecord().Direction = "sent"
	appendEntries(t, legacy, sessionID, entries...)

	// A permitted non-minimal cursor varint makes an accidental remarshal observable.
	youngWire, err := nonCanonicalCursorWire(entries[3])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.db.ExecContext(t.Context(), `UPDATE session_event SET payload=$2 WHERE session_id=$1 AND cursor=4`, sessionID, youngWire); err != nil {
		t.Fatal(err)
	}
	seedBlockFromRows(t, legacy.db, sessionID, []int64{2, 4, 5}, false)
	before := logicalFrames(t, legacy.db, sessionID)
	store := newPruneHTTPBodyTestStore(t, legacy, "1h")
	if _, err := store.PruneLegacyHTTPBodies(t.Context(), sessionID, nil, true, nil); err == nil {
		t.Fatal("apply accepted a missing guard")
	}
	preview, err := store.PruneLegacyHTTPBodies(t.Context(), sessionID, nil, false, nil)
	if err != nil || preview.Bodies != 3 || preview.OrdinaryRows != 1 || preview.Blocks != 1 || preview.SkippedRetainedBodies != 2 ||
		preview.InlineBodyBytes != int64(3*len(body)) || preview.BeforeStoredBytes <= 0 || preview.AfterStoredBytes <= 0 {
		t.Fatalf("preview = %+v, err = %v", preview, err)
	}
	for cursor, wire := range logicalFrames(t, legacy.db, sessionID) {
		if !bytes.Equal(before[cursor], wire) {
			t.Fatalf("preview changed cursor %d", cursor)
		}
	}

	applied, err := store.PruneLegacyHTTPBodies(t.Context(), sessionID, nil, true, allowPruneHTTPBodyBatch)
	if err != nil || applied.Bodies != preview.Bodies || applied.OrdinaryRows != preview.OrdinaryRows || applied.Blocks != preview.Blocks ||
		applied.BeforeStoredBytes != preview.BeforeStoredBytes || applied.InlineBodyBytes != preview.InlineBodyBytes {
		t.Fatalf("apply = %+v, err = %v", applied, err)
	}
	var physicalBytes int64
	if err := legacy.db.QueryRowContext(t.Context(), `SELECT sum(bytes) FROM (
		SELECT pg_column_size(payload) AS bytes FROM session_event WHERE session_id=$1 AND cursor=1
		UNION ALL SELECT pg_column_size(payload) FROM session_event_block WHERE session_id=$1 AND cursors='{2,4,5}'
	) changed`, sessionID).Scan(&physicalBytes); err != nil || applied.AfterStoredBytes != physicalBytes {
		t.Fatalf("apply bytes = %d, table bytes = %d, err = %v", applied.AfterStoredBytes, physicalBytes, err)
	}
	if ordinary, blocks := packedRows(t, legacy, sessionID); ordinary != 4 || blocks != 1 {
		t.Fatalf("storage layout changed to %d ordinary rows and %d blocks", ordinary, blocks)
	}
	for cursor, wire := range logicalFrames(t, legacy.db, sessionID) {
		if !slices.Contains([]uint64{1, 2, 5}, cursor) && !bytes.Equal(wire, before[cursor]) {
			t.Fatalf("untouched frame %d changed wire bytes", cursor)
		}
	}
	want := slices.Clone(entries)
	digest := sha256.Sum256(body)
	for _, i := range []int{0, 1, 4} {
		want[i] = proto.CloneOf(entries[i])
		boundary := want[i].GetEvent().GetBoundaryRecord()
		boundary.Payload = nil
		boundary.HttpBodySha256 = digest[:]
	}
	reader := store.WithReadScope(OwnedByIdentity(identity))
	assertEntries(t, readPage(t, reader, sessionID, 0, 20).GetEntries(), want...)
	page := followPage(t, reader, sessionID, 2, historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD)
	assertEntries(t, page.Entries, want[3:]...)
	if page.LastCursor != 7 || page.ThroughCursor != 7 {
		t.Fatalf("follow cursor changed: last=%d through=%d", page.LastCursor, page.ThroughCursor)
	}
	if cursor, err := store.Append(t.Context(), sessionID, entries); err != nil || cursor != 7 {
		t.Fatalf("original replay = %d, %v", cursor, err)
	}
	changed := proto.CloneOf(entries[1])
	changed.GetEvent().GetBoundaryRecord().Payload = []byte("different replay")
	if _, err := store.Append(t.Context(), sessionID, []*eventlogpb.EventEntry{changed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting replay returned %v", err)
	}
	if count := httpBodyCount(t, store, sessionID); count != 0 {
		t.Fatalf("cleanup or replay detached %d bodies", count)
	}
	rescan, err := store.PruneLegacyHTTPBodies(t.Context(), sessionID, nil, true, allowPruneHTTPBodyBatch)
	if err != nil || rescan.Bodies != 0 || rescan.Blocks != 0 || rescan.OrdinaryRows != 0 || rescan.SkippedRetainedBodies != 2 {
		t.Fatalf("rescan = %+v, err = %v", rescan, err)
	}
}

func TestPruneLegacyHTTPBodiesRechecksSourceAfterGuardAndCanRetry(t *testing.T) {
	for _, packed := range []bool{false, true} {
		legacy, sessionID, _ := samplerHTTPBodyStore(t, nil)
		now := time.Now().UTC()
		first := samplerHTTPBodyEntry(1, []byte("first body"), false, now.Add(-2*time.Hour))
		second := samplerHTTPBodyEntry(2, []byte("second body"), false, now.Add(-2*time.Hour))
		appendEntries(t, legacy, sessionID, first, second)
		if packed {
			seedBlockFromRows(t, legacy.db, sessionID, []int64{1, 2}, false)
		}
		before := logicalFrames(t, legacy.db, sessionID)
		store := newPruneHTTPBodyTestStore(t, legacy, "1h")
		changedAtGuard := false
		result, err := store.PruneLegacyHTTPBodies(t.Context(), sessionID, nil, true, func(ctx context.Context, _ int64) error {
			changedAtGuard = true
			// A storage-only metadata change is sufficient to invalidate the prepared batch.
			query := `UPDATE session_event SET compactable=true WHERE session_id=$1 AND cursor=2`
			if packed {
				query = `UPDATE session_event_block SET sizes[2]=sizes[2]+1 WHERE session_id=$1`
			}
			_, err := store.db.ExecContext(ctx, query, sessionID)
			return err
		})
		if !changedAtGuard || err != nil || result.Bodies != 0 || result.SkippedChangedBodies != 2 {
			t.Fatalf("packed=%v: stale plan = %+v, err = %v", packed, result, err)
		}
		if packed {
			if _, err := store.db.ExecContext(t.Context(), `UPDATE session_event_block SET sizes[2]=sizes[2]-1 WHERE session_id=$1`, sessionID); err != nil {
				t.Fatal(err)
			}
		}
		for cursor, wire := range logicalFrames(t, legacy.db, sessionID) {
			if !bytes.Equal(wire, before[cursor]) {
				t.Fatalf("packed=%v: stale plan wrote cursor %d", packed, cursor)
			}
		}
		retry, err := store.PruneLegacyHTTPBodies(t.Context(), sessionID, nil, true, allowPruneHTTPBodyBatch)
		if err != nil || retry.Bodies != 2 || retry.SkippedChangedBodies != 0 {
			t.Fatalf("packed=%v: retry = %+v, err = %v", packed, retry, err)
		}
	}
}

func TestPruneLegacyHTTPBodiesSkipsMalformedAndForeignSessions(t *testing.T) {
	legacy := testStore(t)
	samplerActor := "spiffe://agentplane/test-prune-sampler"
	sessionID, foreign := uuid.New(), uuid.New()
	writer := ServiceWriter{SPIFFEID: samplerActor}
	if _, err := legacy.BindServiceWriter(t.Context(), sessionID, writer, Environment{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.BindServiceWriter(t.Context(), foreign, ServiceWriter{SPIFFEID: "spiffe://agentplane/test-prune-foreign"}, Environment{}, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	target := samplerHTTPBodyEntry(1, []byte("eligible despite recent capture"), false, now)
	badTimestamp := samplerHTTPBodyEntry(2, []byte("undated body"), false, now)
	badTimestamp.Event.At = nil
	badDigest := samplerHTTPBodyEntry(3, []byte("invalid digest"), false, now)
	badDigest.Event.GetBoundaryRecord().HttpBodySha256 = []byte{0x42}
	badBlock := samplerHTTPBodyEntry(4, []byte("corrupt packed index"), false, now)
	appendEntries(t, legacy, sessionID, target, badTimestamp, badDigest, badBlock)
	appendEntries(t, legacy, foreign, target)
	seedBlockFromRows(t, legacy.db, sessionID, []int64{4}, false)
	if _, err := legacy.db.ExecContext(t.Context(), `UPDATE session_event_block SET sizes[1]=NULL WHERE session_id=$1`, sessionID); err != nil {
		t.Fatal(err)
	}

	store := newPruneHTTPBodyTestStore(t, legacy, "none")
	store.options.SamplerServiceActor = samplerActor
	noPolicy := store.options
	noPolicy.HTTPBodyRetention = nil
	if _, err := NewStore(legacy.db, noPolicy).PruneLegacyHTTPBodies(t.Context(), sessionID, nil, true, allowPruneHTTPBodyBatch); err == nil {
		t.Fatal("apply accepted a missing retention setting")
	}
	indefinite := newPruneHTTPBodyTestStore(t, legacy, "indefinite")
	indefinite.options.SamplerServiceActor = samplerActor
	if result, err := indefinite.PruneLegacyHTTPBodies(t.Context(), sessionID, nil, true, allowPruneHTTPBodyBatch); err != nil || result.Bodies != 0 || result.SkippedRetainedBodies != 1 {
		t.Fatalf("indefinite retention = %+v, err = %v", result, err)
	}
	result, err := store.PruneLegacyHTTPBodies(t.Context(), uuid.Nil, nil, true, allowPruneHTTPBodyBatch)
	if err != nil || result.Sessions != 1 || result.Bodies != 1 || result.SkippedWriterSessions < 1 ||
		result.SkippedMalformedEntries != 2 || result.SkippedMalformedBlocks != 1 {
		t.Fatalf("all Sessions = %+v, err = %v", result, err)
	}
	if got := storedHTTPBodyReference(t, legacy, foreign, 1); !proto.Equal(got, target) {
		t.Fatal("cleanup changed a foreign writer's event")
	}
	for _, want := range []*eventlogpb.EventEntry{badTimestamp, badDigest} {
		if got := storedHTTPBodyReference(t, legacy, sessionID, want.Cursor); !proto.Equal(got, want) {
			t.Fatalf("cleanup changed malformed cursor %d", want.Cursor)
		}
	}
}

func TestPruneLegacyHTTPBodiesPinnedServiceAccount(t *testing.T) {
	legacy := testStore(t)
	pinnedWriter := ServiceAccountWriter{Namespace: "agentplane-staging", Name: "central-sampler", UID: uuid.NewString()}
	targetID, wrongUIDID, otherAccountID, serviceID, identityID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	wrongUIDWriter := pinnedWriter
	wrongUIDWriter.UID = uuid.NewString()
	otherAccountWriter := ServiceAccountWriter{Namespace: pinnedWriter.Namespace, Name: "other-sampler", UID: uuid.NewString()}
	for _, bind := range []struct {
		id   uuid.UUID
		bind func() error
	}{
		{targetID, func() error { _, err := legacy.BindWriter(t.Context(), targetID, pinnedWriter, ""); return err }},
		{wrongUIDID, func() error { _, err := legacy.BindWriter(t.Context(), wrongUIDID, wrongUIDWriter, ""); return err }},
		{otherAccountID, func() error {
			_, err := legacy.BindWriter(t.Context(), otherAccountID, otherAccountWriter, "")
			return err
		}},
		{serviceID, func() error {
			_, err := legacy.BindServiceWriter(t.Context(), serviceID, ServiceWriter{SPIFFEID: testSamplerSPIFFEID}, Environment{}, nil)
			return err
		}},
		{identityID, func() error {
			_, err := legacy.BindIdentityWriter(t.Context(), identityID, testIdentityWriter, testIdentitySandbox, nil)
			return err
		}},
	} {
		if err := bind.bind(); err != nil {
			t.Fatalf("bind Session %s: %v", bind.id, err)
		}
	}
	now := time.Now().UTC()
	old := samplerHTTPBodyEntry(1, []byte("expired diagnostic"), false, now.Add(-2*time.Hour))
	young := samplerHTTPBodyEntry(2, []byte("retained diagnostic"), false, now)
	appendEntries(t, legacy, targetID, old, young)
	for _, id := range []uuid.UUID{wrongUIDID, otherAccountID, serviceID, identityID} {
		appendEntries(t, legacy, id, old)
	}
	var executionIdentity sql.NullString
	if err := legacy.db.QueryRowContext(t.Context(), `SELECT execution_identity_uid FROM session_history WHERE id=$1`, targetID).Scan(&executionIdentity); err != nil || executionIdentity.Valid {
		t.Fatalf("target execution Identity = %v, err = %v", executionIdentity, err)
	}

	store := newPruneHTTPBodyTestStore(t, legacy, "1h")
	before := map[uuid.UUID]map[uint64][]byte{}
	for _, id := range []uuid.UUID{targetID, wrongUIDID, otherAccountID, serviceID, identityID} {
		before[id] = logicalFrames(t, legacy.db, id)
	}
	preview, err := store.PruneLegacyHTTPBodies(t.Context(), uuid.Nil, &pinnedWriter, false, nil)
	if err != nil || preview.Sessions != 1 || preview.Bodies != 1 || preview.SkippedRetainedBodies != 1 || preview.InlineBodyBytes != int64(len(old.GetEvent().GetBoundaryRecord().GetPayload())) {
		t.Fatalf("pinned preview = %+v, err = %v", preview, err)
	}
	for id, frames := range before {
		assertLogicalFrames(t, logicalFrames(t, legacy.db, id), frames)
	}

	applied, err := store.PruneLegacyHTTPBodies(t.Context(), uuid.Nil, &pinnedWriter, true, allowPruneHTTPBodyBatch)
	if err != nil || applied.Sessions != 1 || applied.Bodies != 1 || applied.SkippedRetainedBodies != 1 {
		t.Fatalf("pinned apply = %+v, err = %v", applied, err)
	}
	wantReference, err := canonicalHTTPBodyEntry(old)
	if err != nil {
		t.Fatal(err)
	}
	if got := storedHTTPBodyReference(t, legacy, targetID, 1); !proto.Equal(got, wantReference) {
		t.Fatal("pinned prune did not replace the expired body with its digest reference")
	}
	if got := storedHTTPBodyReference(t, legacy, targetID, 2); !proto.Equal(got, young) {
		t.Fatal("pinned prune changed the body inside the configured retention window")
	}
	for _, id := range []uuid.UUID{wrongUIDID, otherAccountID, serviceID, identityID} {
		assertLogicalFrames(t, logicalFrames(t, legacy.db, id), before[id])
	}
	rescan, err := store.PruneLegacyHTTPBodies(t.Context(), uuid.Nil, &pinnedWriter, true, allowPruneHTTPBodyBatch)
	if err != nil || rescan.Sessions != 1 || rescan.Bodies != 0 || rescan.SkippedRetainedBodies != 1 {
		t.Fatalf("pinned idempotent rescan = %+v, err = %v", rescan, err)
	}

	wrongSession, err := store.PruneLegacyHTTPBodies(t.Context(), wrongUIDID, &pinnedWriter, false, nil)
	if err != nil || wrongSession.Sessions != 0 || wrongSession.Bodies != 0 || wrongSession.SkippedWriterSessions != 1 {
		t.Fatalf("wrong writer Session selection = %+v, err = %v", wrongSession, err)
	}
}

func TestPruneLegacyHTTPBodiesPinnedWriterRechecksUnderLock(t *testing.T) {
	legacy := testStore(t)
	writer := ServiceAccountWriter{Namespace: "agentplane-staging", Name: "central-sampler", UID: uuid.NewString()}
	sessionID := uuid.New()
	if _, err := legacy.BindWriter(t.Context(), sessionID, writer, ""); err != nil {
		t.Fatal(err)
	}
	entry := samplerHTTPBodyEntry(1, []byte("expired diagnostic"), false, time.Now().Add(-2*time.Hour))
	appendEntries(t, legacy, sessionID, entry)
	before := logicalFrames(t, legacy.db, sessionID)
	store := newPruneHTTPBodyTestStore(t, legacy, "none")
	changedAtGuard := false
	result, err := store.PruneLegacyHTTPBodies(t.Context(), sessionID, &writer, true, func(ctx context.Context, _ int64) error {
		changedAtGuard = true
		_, err := store.db.ExecContext(ctx, `UPDATE session_history SET writer_uid=$2 WHERE id=$1`, sessionID, uuid.NewString())
		return err
	})
	if !changedAtGuard || err != nil || result.Bodies != 0 || result.SkippedChangedBodies != 1 {
		t.Fatalf("lost pinned writer race = %+v, err = %v", result, err)
	}
	assertLogicalFrames(t, logicalFrames(t, legacy.db, sessionID), before)
}
