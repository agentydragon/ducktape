package migrations

import (
	"database/sql"
	"sync"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func baselineDB(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, migrationDatabase.Clone(t))
}

func TestHistoryBaselineCreatesUsableHistory(t *testing.T) {
	db := baselineDB(t)
	for range 2 {
		if err := Schema().Up(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	id := uuid.New()
	history := storage.NewStore(db, storage.Options{}).WithReadScope(storage.AllSessions())
	if _, err := history.BindWriter(t.Context(), id, storage.ServiceAccountWriter{Namespace: "fixture", Name: "fixture-writer", UID: "fixture-uid"}, ""); err != nil {
		t.Fatal(err)
	}
	entry := &eventlogpb.EventEntry{Cursor: 1, Origin: &eventlogpb.EventOrigin{SourceId: "fixture-source", Sequence: 1}, Event: &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}}
	if _, err := history.Append(t.Context(), id, []*eventlogpb.EventEntry{entry}); err != nil {
		t.Fatal(err)
	}
	page, err := history.ReadPage(t.Context(), id, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 1 || !proto.Equal(page.Entries[0], entry) {
		t.Fatal("fresh baseline cannot read appended history")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM session_fold_pending WHERE session_id=$1`, id) != 1 {
		t.Fatal("fold trigger did not queue history")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM history_service_goose_version WHERE version_id=37 AND is_applied`) != 1 {
		t.Fatal("baseline not recorded")
	}
}

func TestHistoryBaselinePreservesDeployedHistory(t *testing.T) {
	db := baselineDB(t)
	if err := Schema().Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor,source_id) VALUES($1,3,'fixture-source')`, id)
	postgres.Exec(t, db, `INSERT INTO session_event(session_id,cursor,payload,kind) VALUES($1,3,$2,31)`, id, []byte("fixture retained event"))
	postgres.Exec(t, db, `INSERT INTO history_service_goose_version(version_id,is_applied) SELECT generate_series(1,36),true`)
	var relation uint64
	if err := db.QueryRowContext(t.Context(), `SELECT 'session_event_block'::regclass::oid`).Scan(&relation); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Schema().Up(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM history_service_goose_version WHERE version_id BETWEEN 1 AND 37 AND is_applied`) != 37 {
		t.Fatal("adoption rewrote Goose history")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE oid=$1 AND relname='session_event_block'`, relation) != 1 {
		t.Fatal("adoption recreated blocks")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM session_event WHERE session_id=$1 AND cursor=3 AND payload=$2`, id, []byte("fixture retained event")) != 1 {
		t.Fatal("adoption changed event bytes")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM session_history WHERE id=$1 AND last_cursor=3 AND source_id='fixture-source'`, id) != 1 {
		t.Fatal("adoption changed session watermark")
	}
}

func TestHistoryBaselineSerializesConcurrentCreation(t *testing.T) {
	db := baselineDB(t)
	var workers sync.WaitGroup
	failures := make(chan error, 2)
	for range 2 {
		workers.Add(1)
		go func() { defer workers.Done(); failures <- Schema().Up(t.Context(), db) }()
	}
	workers.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM history_service_goose_version WHERE version_id=37 AND is_applied`) != 1 {
		t.Fatal("baseline recorded more than once")
	}
}

func TestBinaryAttachments(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, Schema(), 37)
	id := uuid.New()
	postgres.Exec(t, db, `INSERT INTO thread_history_summary(thread_id,attached) VALUES
 ($1,'{"lastCursor":"123","executionPrincipal":{"name":"legacy"}}'),($2,NULL),($3,'{}')`, id, uuid.New(), uuid.New())
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor,source_id) VALUES($1,123,'fixture-source')`, id)
	migratetest.UpTo(t, db, Schema(), 40)
	var raw []byte
	if err := db.QueryRowContext(t.Context(), "SELECT attached FROM thread_history_summary WHERE thread_id=$1", id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var got sessionpb.Attached
	if err := proto.Unmarshal(raw, &got); err != nil || !proto.Equal(&got, &sessionpb.Attached{LastCursor: 123}) {
		t.Fatalf("attachment %v: %v", &got, err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM session_history WHERE id=$1 AND last_cursor=123 AND exporter_generation=0", id) != 1 {
		t.Fatal("migration changed legacy writer state")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM thread_history_summary WHERE attached IS NULL") != 1 {
		t.Fatal("lost presence")
	}
}

func TestBinaryAttachmentsRejectsUnrecognizedData(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, Schema(), 37)
	postgres.Exec(t, db, `INSERT INTO thread_history_summary(thread_id,attached) VALUES
 ($1,'{"executionPrincipal":{},"unrecognized":"retain"}')`, uuid.New())
	if err := Schema().Up(t.Context(), db); err == nil {
		t.Fatal("discarded an unrelated field")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM thread_history_summary WHERE attached->>'unrecognized'='retain'") != 1 {
		t.Fatal("failed migration did not preserve the attachment")
	}
}

func TestBinaryEntities(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, Schema(), 38)
	postgres.Exec(t, db, `INSERT INTO thread_entity(thread_id,projection_epoch,entity_kind,entity_id,cursor,revision_cursor,pending,entity_index,state)
 SELECT $1,'epoch',kind,'one',1,2,false,n,CASE WHEN kind='item' THEN '{"turnId":"retained"}'::json ELSE '{}'::json END
 FROM unnest(ARRAY['item','command','lifecycle','confirmed_input','view_state']) WITH ORDINALITY AS variants(kind,n)`, uuid.New())
	if err := Schema().Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := db.QueryRowContext(t.Context(), "SELECT state FROM thread_entity WHERE entity_kind='item'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var item historypb.SessionViewItem
	if err := proto.Unmarshal(raw, &item); err != nil || item.GetTurnId() != "retained" {
		t.Fatalf("converted item %v: %v", &item, err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM thread_entity WHERE octet_length(state)=0") != 4 {
		t.Fatal("lost empty messages")
	}
}

func TestBinaryEntityBatches(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, Schema(), 38)
	const count = 513
	postgres.Exec(t, db, `INSERT INTO thread_entity(thread_id,projection_epoch,entity_kind,entity_id,cursor,revision_cursor,pending,entity_index,state)
 SELECT $1,'epoch','item',n::text,1,2,false,n,json_build_object('turnId',n::text)
 FROM generate_series(1,$2::int) AS n`, uuid.New(), count)
	// A failed conversion must leave the JSON intact and the migration retryable.
	postgres.Exec(t, db, `INSERT INTO thread_entity(thread_id,projection_epoch,entity_kind,entity_id,cursor,revision_cursor,pending,entity_index,state)
 VALUES ($1,'epoch','item','invalid',1,2,false,1,'{"unknown":true}')`, uuid.New())
	if err := Schema().Up(t.Context(), db); err == nil {
		t.Fatal("accepted unknown entity data")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM thread_entity WHERE state->>'turnId'=entity_id") != count {
		t.Fatal("failed migration did not preserve the original entities")
	}
	postgres.Exec(t, db, "DELETE FROM thread_entity WHERE entity_id='invalid'")
	if err := Schema().Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(t.Context(), "SELECT entity_id,state FROM thread_entity")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			t.Fatal(err)
		}
		var item historypb.SessionViewItem
		if err := proto.Unmarshal(raw, &item); err != nil || item.GetTurnId() != id {
			t.Fatalf("entity %s: got %v: %v", id, &item, err)
		}
		seen++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if seen != count {
		t.Fatalf("converted %d entities, want %d", seen, count)
	}
}

func TestSessionViewRollingWrites(t *testing.T) {
	db := baselineDB(t)
	if err := Schema().Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	const legacy = `INSERT INTO thread_checkpoint(thread_id,source_id,projection_epoch,through_cursor)
 VALUES($1,'fixture-source','epoch',$2) ON CONFLICT(thread_id) DO UPDATE SET through_cursor=EXCLUDED.through_cursor`
	postgres.Exec(t, db, legacy, id, 1)
	postgres.Exec(t, db, `UPDATE session_view_checkpoint SET through_cursor=2 WHERE session_id=$1`, id)
	if got := postgres.Count(t, db, `SELECT through_cursor FROM thread_checkpoint WHERE thread_id=$1`, id); got != 2 {
		t.Fatalf("legacy reader saw cursor %d, want 2", got)
	}
	postgres.Exec(t, db, legacy, id, 3)
	if got := postgres.Count(t, db, `SELECT through_cursor FROM session_view_checkpoint WHERE session_id=$1`, id); got != 3 {
		t.Fatalf("Session view cursor %d, want 3", got)
	}
}
