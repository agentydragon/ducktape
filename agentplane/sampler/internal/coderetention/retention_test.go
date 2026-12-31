package coderetention

import (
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
		{"fixture-target", "fixture-unanswered", 10, false},
		{"fixture-target", "fixture-too-old", 9, false},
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
		if cell.id != "fixture-unanswered" {
			testpg.Exec(t, db, `INSERT INTO code_mode_call_result
				(session_id,cell_id,seq,result_proto) VALUES ($1,$2,1,'12')`, cell.session, cell.id)
		}
	}
	expire := func(age time.Duration, bytes int64, batch int32) int {
		t.Helper()
		var count int
		err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			var err error
			count, err = ExpireInTx(t.Context(), tx, "fixture-target", Limits{Age: age, Bytes: bytes, BatchCells: batch})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return count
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
	if count := expire(6*time.Hour, 100, 10); count != 1 {
		t.Fatalf("age expired %d cells, want 1", count)
	}
	if count := expire(6*time.Hour, 8, 10); count != 0 {
		t.Fatalf("byte cap expired %d cells ahead of an unanswered call", count)
	}
	if count := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell_event
		WHERE cell_id='fixture-unanswered'`); count != 1 {
		t.Fatal("retirement removed an unanswered call")
	}
	testpg.Exec(t, db, `INSERT INTO code_mode_call_result(session_id,cell_id,seq,result_proto)
		VALUES ('fixture-target','fixture-unanswered',1,'12')`)
	if count := expire(6*time.Hour, 8, 1); count != 1 {
		t.Fatalf("byte cap expired %d cells, want the newly settled oldest cell", count)
	}
	if count := expire(6*time.Hour, 8, 1); count != 1 {
		t.Fatalf("byte cap expired %d cells, want the second oldest cell", count)
	}
	if count := expire(6*time.Hour, 8, 1); count != 0 {
		t.Fatalf("idempotent cleanup expired %d cells, want 0", count)
	}
	if got := testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell WHERE result_expired_at IS NOT NULL
		AND start_proto IS NULL AND catalog_digest IS NULL
		AND cell_id IN ('fixture-too-old','fixture-over-cap','fixture-unanswered')`); got != 3 {
		t.Fatalf("kept %d expired handles, want 3", got)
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

func TestCollectionWaitsForOutputAndCallSettlement(t *testing.T) {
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

	collect := func(want bool) {
		t.Helper()
		if err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			got, err := CollectInTx(t.Context(), tx, session, cell)
			if err == nil && got != want {
				t.Errorf("collection = %t, want %t", got, want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	sweep := func(want int64) {
		t.Helper()
		if err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
			got, err := SweepCatalogsInTx(t.Context(), tx, 1)
			if err == nil && got != want {
				t.Errorf("sweep deleted %d catalogs, want %d", got, want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	collect(false)
	sweep(0)
	testpg.Exec(t, db, `UPDATE code_mode_cell SET read_event_seq=2 WHERE session_id=$1 AND cell_id=$2`, session, cell)
	collect(false)
	testpg.Exec(t, db, `INSERT INTO code_mode_call_result(session_id,cell_id,seq,result_proto)
		VALUES ($1,$2,1,'answer')`, session, cell)
	collect(true)
	collect(false)
	sweep(1)
	if testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell_event`) != 0 ||
		testpg.Count(t, db, `SELECT count(*) FROM code_mode_call_result`) != 0 {
		t.Fatal("collection left payloads behind")
	}
	if testpg.Count(t, db, `SELECT count(*) FROM code_mode_cell WHERE session_id=$1 AND cell_id=$2
		AND result_collected_at IS NOT NULL AND start_proto IS NULL AND catalog_digest IS NULL`, session, cell) != 1 {
		t.Fatal("collection did not preserve the cell handle")
	}
}
