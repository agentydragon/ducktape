package coderetention

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	testpg "github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var database *testpg.Database

func TestMain(m *testing.M) {
	os.Exit(testpg.RunIntegrationTests(m.Run, migrations.Up, &database))
}

func linkPendingCall(t *testing.T, db *sql.DB, session, cell string) {
	t.Helper()
	testpg.Exec(t, db, `WITH intent AS (
		INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto)
		SELECT gen_random_uuid(),conversation_id,1,'tool','' FROM sampler_session WHERE id=$1
		RETURNING id
	) INSERT INTO code_mode_call_intent(session_id,cell_id,seq,intent_id)
	SELECT $1,$2,1,id FROM intent`, session, cell)
}

func settleCall(t *testing.T, db *sql.DB, session, cell string) {
	t.Helper()
	testpg.Exec(t, db, `WITH settled AS (
		UPDATE sampler_intent i SET result_proto='answer'
		FROM code_mode_call_intent l WHERE l.intent_id=i.id AND l.session_id=$1 AND l.cell_id=$2 AND l.seq=1
		RETURNING l.session_id,l.cell_id,l.seq
	) INSERT INTO code_mode_call_result(session_id,cell_id,seq,result_proto)
	SELECT session_id,cell_id,seq,'12' FROM settled`, session, cell)
}

func TestExpirationKeepsNewerResultsAndCellIdentity(t *testing.T) {
	db := testpg.Open(t, database.Clone(t))
	for _, session := range []string{"fixture-target", "fixture-other"} {
		testpg.Exec(t, db, `WITH c AS (
			INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
		) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
		SELECT $1,id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c`, session)
		testpg.Exec(t, db, `INSERT INTO code_mode_value(session_id,key,value) VALUES ($1,'fixture-key','null')`, session)
	}
	testpg.Exec(t, db, `INSERT INTO code_mode_catalog(digest,tools)
		VALUES (encode(sha256(convert_to('[]', 'UTF8')), 'hex'),'[]')`)
	for _, cell := range []struct {
		session, id string
		hours       int
		collected   bool
	}{
		{"fixture-target", "fixture-unsent-notify", 11, false},
		{"fixture-target", "fixture-unanswered", 10, false},
		{"fixture-target", "fixture-too-old", 9, false},
		{"fixture-target", "fixture-cancelled-unprepared", 3, false},
		{"fixture-target", "fixture-over-cap", 2, false},
		{"fixture-target", "fixture-new", 1, false},
		{"fixture-target", "fixture-collected", 10, true},
		{"fixture-other", "fixture-old-other", 10, false},
	} {
		testpg.Exec(t, db, `WITH origin AS (
			INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
			SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session WHERE id=$1
			RETURNING id
		) INSERT INTO code_mode_cell
			(session_id,cell_id,origin_intent_id,catalog_digest,start_proto,finished_at,last_event_seq,result_collected_at)
		SELECT $1,$2,origin.id,CASE WHEN NOT $4 THEN digest END,CASE WHEN NOT $4 THEN '12'::bytea END,
			clock_timestamp()-make_interval(hours => $3),1,CASE WHEN $4 THEN clock_timestamp() END
		FROM origin CROSS JOIN code_mode_catalog`, cell.session, cell.id, cell.hours, cell.collected)
		if cell.collected {
			continue
		}
		testpg.Exec(t, db, `INSERT INTO code_mode_cell_event
			(session_id,cell_id,seq,kind,event_proto) VALUES ($1,$2,1,'call','1234')`, cell.session, cell.id)
		switch cell.id {
		case "fixture-unanswered":
			linkPendingCall(t, db, cell.session, cell.id)
		case "fixture-cancelled-unprepared":
			testpg.Exec(t, db, `UPDATE code_mode_cell SET cancel_requested=true WHERE session_id=$1 AND cell_id=$2`,
				cell.session, cell.id)
		case "fixture-unsent-notify":
			// No call intent or result: the Session never committed the notification.
		default:
			testpg.Exec(t, db, `INSERT INTO code_mode_call_result
				(session_id,cell_id,seq,result_proto) VALUES ($1,$2,1,'12')`, cell.session, cell.id)
		}
	}
	expire := func(age time.Duration, bytes int64, batch int32) int {
		t.Helper()
		var summary evictionSummary
		err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			var err error
			summary, err = retireInTx(t.Context(), tx, "fixture-target", Limits{Age: age, Bytes: bytes, BatchCells: batch})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if age == 6*time.Hour && bytes == 100 && summary.expired() > 0 && (summary.capacity.cells != 0 || summary.age.bytes <= 0) {
			t.Fatalf("age sweep accounting: %+v", summary)
		}
		return summary.expired()
	}
	// A model tool reply can be between its observation and cursor commit.
	testpg.Exec(t, db, `WITH pending AS (
		INSERT INTO sampler_intent(id, conversation_id, generation, effect_kind, request_proto)
		SELECT gen_random_uuid(), conversation_id, 1, 'cell', '' FROM sampler_session WHERE id = 'fixture-target'
		RETURNING id, conversation_id
	) UPDATE sampler_conversation c SET pending_intent_id=pending.id, pending_intent_kind='cell'
	FROM pending WHERE pending.conversation_id=c.id`)
	if count := expire(6*time.Hour, 8, 10); count != 0 {
		t.Fatalf("retired %d results while a reply could still carry a cursor", count)
	}
	testpg.Exec(t, db, `UPDATE sampler_conversation c SET pending_intent_id=NULL, pending_intent_kind=NULL
		FROM sampler_session s WHERE s.conversation_id=c.id AND s.id='fixture-target'`)
	if count := expire(6*time.Hour, 100, 10); count != 2 {
		t.Fatalf("age expired %d cells, want the uncommitted notification and the other old result", count)
	}
	if count := expire(6*time.Hour, 8, 10); count != 0 {
		t.Fatalf("byte cap expired %d cells ahead of an unanswered call", count)
	}
	if count := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell_event
		WHERE cell_id='fixture-unanswered'`); count != 1 {
		t.Fatal("retirement removed an unanswered call")
	}
	settleCall(t, db, "fixture-target", "fixture-unanswered")
	if count := expire(6*time.Hour, 8, 1); count != 1 {
		t.Fatalf("byte cap expired %d cells, want the newly settled oldest cell", count)
	}
	for _, cell := range []string{"fixture-cancelled-unprepared", "fixture-over-cap"} {
		if count := expire(6*time.Hour, 8, 1); count != 1 {
			t.Fatalf("byte cap expired %d cells, want 1", count)
		}
		if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell WHERE
			session_id='fixture-target' AND cell_id=$1 AND result_expired_at IS NOT NULL`, cell); got != 1 {
			t.Fatalf("byte cap did not expire %s in finish order", cell)
		}
	}
	if count := expire(6*time.Hour, 8, 1); count != 0 {
		t.Fatalf("idempotent cleanup expired %d cells, want 0", count)
	}
	if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell WHERE result_expired_at IS NOT NULL
		AND start_proto IS NULL AND catalog_digest IS NULL
		AND cell_id IN ('fixture-too-old','fixture-over-cap','fixture-unanswered','fixture-unsent-notify','fixture-cancelled-unprepared')`); got != 5 {
		t.Fatalf("kept %d expired handles, want 5", got)
	}
	if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell
		WHERE cell_id = 'fixture-collected' AND result_collected_at IS NOT NULL AND result_expired_at IS NULL`); got != 1 {
		t.Fatal("cleanup changed the collected cell handle")
	}
	if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell_event`); got != 2 {
		t.Fatalf("kept %d events, want 2", got)
	}
	if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_call_result
		WHERE cell_id IN ('fixture-new','fixture-old-other')`); got != 2 {
		t.Fatalf("kept %d protected call results, want 2", got)
	}
	if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_call_result`); got != 2 {
		t.Fatalf("kept %d call results, want 2", got)
	}
	if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_value`); got != 2 {
		t.Fatalf("kept %d saved values, want 2", got)
	}
}

func TestSweepDistinguishesDeliveredFromExpired(t *testing.T) {
	db := testpg.Open(t, database.Clone(t))
	const session = "fixture-collect"
	const cell = "fixture-cell"
	testpg.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT $1,id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c`, session)
	testpg.Exec(t, db, `INSERT INTO code_mode_catalog(digest,tools)
		VALUES (encode(sha256(convert_to('[]', 'UTF8')), 'hex'),'[]')`)
	testpg.Exec(t, db, `WITH origin AS (
			INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
			SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session WHERE id=$1
			RETURNING id
		) INSERT INTO code_mode_cell
		(session_id,cell_id,origin_intent_id,catalog_digest,start_proto,finished_at,last_event_seq)
		SELECT $1,$2,origin.id,digest,'start',clock_timestamp(),2 FROM origin CROSS JOIN code_mode_catalog`, session, cell)
	testpg.Exec(t, db, `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
		VALUES ($1,$2,1,'call','call'),($1,$2,2,'finished','done')`, session, cell)
	linkPendingCall(t, db, session, cell)

	sweep := func() {
		t.Helper()
		_, expired, err := SweepPage(t.Context(), db, "", 1, Limits{Age: time.Minute, Bytes: 1, BatchCells: 1})
		if err != nil || expired != 0 {
			t.Fatalf("expired %d delivered results, error = %v", expired, err)
		}
	}
	sweep()
	testpg.Exec(t, db, `UPDATE code_mode_cell SET read_event_seq=2 WHERE session_id=$1 AND cell_id=$2`, session, cell)
	sweep()
	if n := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell_event`); n != 2 {
		t.Fatalf("removed payloads with an unanswered call: %d remain", n)
	}
	settleCall(t, db, session, cell)
	sweep()
	sweep()
	if testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell_event`) != 0 ||
		testpg.Count(t, db, `SELECT count(*) FROM code_mode_call_result`) != 0 {
		t.Fatal("collection left payloads behind")
	}
	if testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell WHERE session_id=$1 AND cell_id=$2
		AND result_collected_at IS NOT NULL AND start_proto IS NULL AND catalog_digest IS NULL`, session, cell) != 1 {
		t.Fatal("collection did not preserve the cell handle")
	}
}

func TestSweepPageSkipsBusySessionAndReturnsToIt(t *testing.T) {
	db := testpg.Open(t, database.Clone(t))
	const busy, idle = "fixture-a-busy", "fixture-b-idle"
	testpg.Exec(t, db, `INSERT INTO code_mode_catalog(digest,tools)
		VALUES (encode(sha256(convert_to('[]', 'UTF8')), 'hex'),'[]')`)
	for _, session := range []string{busy, idle} {
		testpg.Exec(t, db, `WITH c AS (
			INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
		) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
		SELECT $1,id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c`, session)
		testpg.Exec(t, db, `WITH origin AS (
			INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
			SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session WHERE id=$1
			RETURNING id
		) INSERT INTO code_mode_cell (session_id,cell_id,origin_intent_id,catalog_digest,start_proto,finished_at)
		SELECT $1,'fixture-cell',origin.id,digest,'start',clock_timestamp()-interval '1 hour'
		FROM origin CROSS JOIN code_mode_catalog`, session)
	}

	lock, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if err := lock.QueryRowContext(t.Context(), `SELECT c.id FROM sampler_conversation c
		JOIN sampler_session s ON s.conversation_id=c.id WHERE s.id=$1 FOR UPDATE OF c`, busy).Scan(new(string)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	limits := Limits{Age: time.Minute, Bytes: 100, BatchCells: 1}
	page := func(after, wantNext string, wantExpired int) {
		t.Helper()
		next, expired, err := SweepPage(ctx, db, after, 1, limits)
		if err != nil || next != wantNext || expired != wantExpired {
			t.Fatalf("sweep after %q returned %q, %d, %v; want %q, %d, nil", after, next, expired, err, wantNext, wantExpired)
		}
	}
	page("", busy, 0)
	page(busy, idle, 1)
	page(idle, "", 0)
	if n := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell
		WHERE session_id='fixture-b-idle' AND result_expired_at IS NOT NULL AND start_proto IS NULL`); n != 1 {
		t.Fatalf("expired idle Session handles = %d, want 1", n)
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	page("", busy, 1)
	page(busy, "", 0)
}
