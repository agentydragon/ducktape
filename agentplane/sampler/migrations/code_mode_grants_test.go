package migrations

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

func TestCodeModeSupervisorLoginCanRunACellButCannotModifySamplerState(t *testing.T) {
	ctx := t.Context()
	dsn := openCodeModeSchema(t)
	owner := postgres.Open(t, dsn)

	// Stage role creation after the schema has already been applied, as when
	// CNPG and a Sampler replica reconcile at different times.
	const role = "fixture_code_mode_supervisor"
	const password = "fixture-password"
	if err := grantCodeModeSupervisor(ctx, owner, schema.LockID, role); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, owner, "CREATE ROLE "+role+" LOGIN PASSWORD '"+password+"'")
	t.Cleanup(func() {
		if _, err := owner.Exec("DROP OWNED BY " + role + "; DROP ROLE " + role); err != nil {
			t.Error(err)
		}
	})
	// Simulate a broader list granted by a previous release.
	postgres.Exec(t, owner, "GRANT DELETE ON code_mode_cell_event TO "+role)
	postgres.Exec(t, owner, "GRANT SELECT (read_event_seq) ON code_mode_cell TO "+role)
	up := UpWithOptions(background.Options{}, role)
	if err := up(ctx, owner); err != nil {
		t.Fatal(err)
	}

	start, err := proto.Marshal(&codemodepb.CellStart{
		Source: "text('fixture')",
		Limits: &codemodepb.CellLimits{
			UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, owner, `WITH origin AS (
		INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
		SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session WHERE id='fixture-session'
		RETURNING id
	) INSERT INTO code_mode_cell(session_id,cell_id,origin_intent_id,catalog_digest,start_proto)
		SELECT 'fixture-session','fixture-cell',origin.id,digest,$1 FROM origin CROSS JOIN code_mode_catalog`, start)

	roleURL := postgres.URLWithApplicationName(t, dsn, "fixture-supervisor")
	roleURL.User = url.UserPassword(role, password)
	workerDB := postgres.Open(t, roleURL.String())
	worker := codestore.New(workerDB)
	cell, err := worker.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || cell == nil || cell.ID != "fixture-cell" {
		t.Fatalf("claim = %+v, %v; want fixture cell", cell, err)
	}
	if err := worker.Renew(ctx, cell, time.Minute); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, owner, "UPDATE code_mode_cell SET cancel_requested = true")
	if requested, err := worker.CancelRequested(ctx, cell); err != nil || !requested {
		t.Fatalf("cancellation = %v, %v; want Sampler's cancellation request", requested, err)
	}
	for _, value := range []string{`"first"`, `"replacement"`} {
		if err := worker.StoreValue(ctx, cell, "fixture-key", []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if value, err := worker.LoadValue(ctx, cell, "fixture-key"); err != nil || string(value) != `"replacement"` {
		t.Fatalf("saved value = %s, %v; want replacement", value, err)
	}
	seq, err := worker.Append(ctx, cell, []*codemodepb.CellEvent{
		{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{Content: &codemodepb.Output_Text{Text: "fixture"}}}},
		{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: "fixture"}}}}},
	}, 512)
	if err != nil || len(seq) != 2 {
		t.Fatalf("append = %v, %v; want output and call", seq, err)
	}
	committed, err := proto.Marshal(&codemodepb.CallResult{Result: &codemodepb.CallResult_Committed{Committed: &codemodepb.Committed{}}})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, owner, `INSERT INTO code_mode_call_result(session_id,cell_id,seq,result_proto)
		VALUES ('fixture-session','fixture-cell',$1,$2)`, seq[1], committed)
	if answer, err := worker.ReadCallResult(ctx, cell, seq[1]); err != nil || answer.GetCommitted() == nil {
		t.Fatalf("call result = %v, %v; want Sampler's committed result", answer, err)
	}
	if err := worker.Finish(ctx, cell, &codemodepb.Finished{Status: codemodepb.Finished_STATUS_CANCELLED}, 512); err != nil {
		t.Fatal(err)
	}

	for _, query := range []string{
		"SELECT id FROM sampler_conversation",
		"UPDATE code_mode_cell SET read_event_seq = 1",
		"SELECT read_event_seq FROM code_mode_cell",
		"INSERT INTO code_mode_call_result(session_id,cell_id,seq,result_proto) VALUES ('fixture-session','fixture-cell',1,'')",
		"DELETE FROM code_mode_cell_event",
		"DELETE FROM code_mode_value",
	} {
		_, err := workerDB.ExecContext(ctx, query)
		var pqErr *pq.Error
		if !errors.As(err, &pqErr) || pqErr.Code != "42501" {
			t.Errorf("%s: %v; want insufficient privilege", query, err)
		}
	}
}
