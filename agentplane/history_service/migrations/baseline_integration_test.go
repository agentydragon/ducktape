package migrations

import (
	"database/sql"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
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
		if err := Schema(testBackgroundOptions).Up(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	id := uuid.New()
	history := storage.NewStore(db, storage.Options{}).WithReadScope(storage.AllSessions())
	if _, err := history.BindServiceWriter(t.Context(), id, storage.ServiceWriter{SPIFFEID: "spiffe://agentplane/test-history-writer"}, storage.Environment{}, nil); err != nil {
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
	if postgres.Count(t, db, `SELECT count(*) FROM history_service_goose_version WHERE version_id=53 AND is_applied`) != 1 {
		t.Fatal("baseline not recorded")
	}
}

func TestHistoryBaselinePreservesDeployedHistory(t *testing.T) {
	db := baselineDB(t)
	if err := Schema(testBackgroundOptions).Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor,source_id) VALUES($1,3,'fixture-source')`, id)
	postgres.Exec(t, db, `INSERT INTO session_event(session_id,cursor,payload,kind) VALUES($1,3,$2,31)`, id, []byte("fixture retained event"))
	postgres.Exec(t, db, `INSERT INTO history_service_goose_version(version_id,is_applied) SELECT generate_series(1,52),true`)
	var relation uint64
	if err := db.QueryRowContext(t.Context(), `SELECT 'session_event_block'::regclass::oid`).Scan(&relation); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Schema(testBackgroundOptions).Up(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM history_service_goose_version WHERE version_id BETWEEN 1 AND 53 AND is_applied`) != 53 {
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

func TestExecutorEnvironmentUUIDUpgradePreservesAttribution(t *testing.T) {
	db := baselineDB(t)
	schema, err := Schema(testBackgroundOptions).Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := schema.UpTo(t.Context(), 66); err != nil {
		t.Fatal(err)
	}
	session, first, second := uuid.New(), uuid.New(), uuid.New()
	postgres.Exec(t, db, `INSERT INTO session_history(id, last_cursor) VALUES ($1, 0)`, session)
	postgres.Exec(t, db, `INSERT INTO session_history_summary(session_id, executor_environment_uids)
		VALUES ($1, ARRAY[$2::text, $3::text]) ON CONFLICT (session_id)
		DO UPDATE SET executor_environment_uids = EXCLUDED.executor_environment_uids`, session, first.String(), second.String())
	if _, err := schema.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM session_history_summary WHERE session_id = $1
		AND pg_typeof(executor_environment_uids) = 'uuid[]'::regtype
		AND executor_environment_uids = ARRAY[$2::uuid, $3::uuid]`, session, first, second); n != 1 {
		t.Fatal("UUID migration did not preserve executor attribution in first-use order")
	}
}

func TestHistoryBaselineSerializesConcurrentCreation(t *testing.T) {
	db := baselineDB(t)
	var workers sync.WaitGroup
	failures := make(chan error, 2)
	for range 2 {
		workers.Add(1)
		go func() { defer workers.Done(); failures <- Schema(testBackgroundOptions).Up(t.Context(), db) }()
	}
	workers.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM history_service_goose_version WHERE version_id=53 AND is_applied`) != 1 {
		t.Fatal("baseline recorded more than once")
	}
}
