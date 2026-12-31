package migrations

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/lib/pq"
)

func openCodeModeSchema(t *testing.T) string {
	t.Helper()
	dsn := integrationDatabase.Clone(t)
	db := postgres.Open(t, dsn)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT 'fixture-session',id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c`)
	postgres.Exec(t, db, `INSERT INTO code_mode_catalog(digest,tools)
		VALUES (encode(sha256(convert_to('[]', 'UTF8')), 'hex'),'[]')`)
	return dsn
}

func TestCodeModeWakeupsFollowCommittedRows(t *testing.T) {
	dsn := openCodeModeSchema(t)
	db := postgres.Open(t, dsn)
	listener := pq.NewListener(dsn, time.Second, time.Second, nil)
	defer listener.Close()
	for _, channel := range []string{"code_mode_cells", "code_mode_cell_activity", "code_mode_cell_input"} {
		if err := listener.Listen(channel); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), `WITH origin AS (
			INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
			SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session WHERE id='fixture-session'
			RETURNING id
		) INSERT INTO code_mode_cell(session_id,cell_id,origin_intent_id,catalog_digest,start_proto)
		SELECT 'fixture-session','fixture-rolled-back',origin.id,digest,'' FROM origin CROSS JOIN code_mode_catalog`); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	postgres.Exec(t, db, `WITH origin AS (
			INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
			SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session WHERE id='fixture-session'
			RETURNING id
		) INSERT INTO code_mode_cell(session_id,cell_id,origin_intent_id,catalog_digest,start_proto)
		SELECT 'fixture-session','fixture-cell',origin.id,digest,'' FROM origin CROSS JOIN code_mode_catalog`)
	postgres.Exec(t, db, `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto) VALUES
		('fixture-session','fixture-cell',1,'output',''),
		('fixture-session','fixture-cell',2,'call','')`)
	postgres.Exec(t, db, `INSERT INTO code_mode_call_result(session_id,cell_id,seq,result_proto)
		VALUES ('fixture-session','fixture-cell',2,'')`)
	postgres.Exec(t, db, `UPDATE code_mode_cell SET cancel_requested = true WHERE session_id = 'fixture-session'`)

	for _, want := range []struct{ channel, payload string }{
		{"code_mode_cells", "fixture-session"},
		{"code_mode_cell_activity", "fixture-session"},
		{"code_mode_cell_input", `["fixture-session", "fixture-cell"]`},
		{"code_mode_cell_input", `["fixture-session", "fixture-cell"]`},
	} {
		select {
		case n := <-listener.Notify:
			if n == nil || n.Channel != want.channel || n.Extra != want.payload {
				t.Fatalf("notification = %+v; want %s %s", n, want.channel, want.payload)
			}
		case <-t.Context().Done():
			t.Fatalf("waiting for %s: %v", want.channel, t.Context().Err())
		}
	}
}

func TestCodeModeCatalogSharedUntilCellsReleaseIt(t *testing.T) {
	db := postgres.Open(t, openCodeModeSchema(t))
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT 'fixture-other-session',id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c`)
	postgres.Exec(t, db, `WITH origin AS (
			INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
			SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session RETURNING id,conversation_id
		) INSERT INTO code_mode_cell(session_id,cell_id,origin_intent_id,catalog_digest,start_proto)
		SELECT s.id,'fixture-cell',o.id,c.digest,'' FROM sampler_session s JOIN origin o USING (conversation_id)
		CROSS JOIN code_mode_catalog c`)
	if count := postgres.Count(t, db, `SELECT count(*) FROM code_mode_cell`); count != 2 {
		t.Fatalf("catalog was not shared by two cells: %d", count)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM code_mode_catalog`); err == nil {
		t.Fatal("deleted a catalog referenced by live cells")
	}
	postgres.Exec(t, db, `UPDATE code_mode_cell
		SET finished_at=clock_timestamp(), result_collected_at=clock_timestamp(), start_proto=NULL, catalog_digest=NULL`)
	postgres.Exec(t, db, `DELETE FROM code_mode_catalog`)
	if count := postgres.Count(t, db, `SELECT count(*) FROM code_mode_cell WHERE result_collected_at IS NOT NULL`); count != 2 {
		t.Fatalf("collection did not keep both cell handles: %d", count)
	}
}

func TestCodeModeSavedValuePreservesOpaqueJSON(t *testing.T) {
	db := postgres.Open(t, openCodeModeSchema(t))
	const value = `{ "escaped NUL": "\u0000", "lone surrogate": "\ud800" }`
	postgres.Exec(t, db, `INSERT INTO code_mode_value(session_id,key,value)
		VALUES ('fixture-session','fixture-key',$1)`, value)
	var got string
	if err := db.QueryRowContext(t.Context(), `SELECT value::text FROM code_mode_value
		WHERE session_id = 'fixture-session' AND key = 'fixture-key'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != value {
		t.Fatalf("saved value = %q; want %q", got, value)
	}
}
