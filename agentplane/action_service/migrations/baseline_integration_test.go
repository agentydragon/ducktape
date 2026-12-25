package migrations

import (
	"database/sql"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func cloneDatabase(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

func seed(t *testing.T, db *sql.DB) {
	t.Helper()
	postgres.Exec(t, db, `INSERT INTO action_request (id, idempotency_key, arguments, state, version, created_at, updated_at, title, caller_namespace, caller_name, action_group, action_name) VALUES ('00000000-0000-0000-0000-000000000001', 'key', '{"human":true}', 'denied', 1, now(), now(), 'keep', 'ns', 'name', 'group', 'action')`)
}

func TestFreshBaseline(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seed(t, db)
	if got := postgres.Count(t, db, `SELECT count(*) FROM action_service_goose_version WHERE version_id=25 AND is_applied`); got != 1 {
		t.Fatalf("baseline rows = %d", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM action_request WHERE arguments::jsonb='{"human":true}'::jsonb`); got != 1 {
		t.Fatalf("request rows = %d", got)
	}
}

func TestBaselineKeepsOpaqueValues(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seed(t, db)
	const raw = `{ "value" : "before\u0000after\ud800" }`
	const scopes = `[ "scope\u0000value" ]`
	postgres.Exec(t, db, `UPDATE action_request SET arguments=$1`, raw)
	postgres.Exec(t, db, `INSERT INTO action_execution(id,request_id,state,created_at,result)
		SELECT '00000000-0000-0000-0000-000000000002',id,'succeeded',now(),$1 FROM action_request`, raw)
	postgres.Exec(t, db, `INSERT INTO mcp_server_linkage(server_id,server_url,revision,scopes)
		VALUES ('retained','https://example.test',1,$1)`, scopes)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND column_name IN
		('arguments_jsonb','result_jsonb','error_jsonb','scope_jsonb','scopes_jsonb')`) != 0 {
		t.Fatal("legacy action payload copies remain")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM action_request WHERE arguments::text=$1`, raw) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM action_execution WHERE result::text=$1`, raw) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM mcp_server_linkage WHERE scopes::text=$1`, scopes) != 1 {
		t.Fatal("plain JSON payloads changed")
	}
}

func TestAuditThreadResults(t *testing.T) {
	db := cloneDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	seed(t, db)
	postgres.Exec(t, db, `INSERT INTO action_execution(id,request_id,state,created_at,result)
		SELECT gen_random_uuid(),id,'succeeded',now(),'{}' FROM action_request`)
	for _, tc := range []struct {
		method, raw string
		want        ThreadResultCounts
	}{
		{"read_thread", `{"messages":[{"body":"a\u0000b"}],"thread":{"last_change":"9007199254740993"}}`, ThreadResultCounts{Verified: 1}},
		{"read_message", `{"message":{"message_id":"id","body":"hello"}}`, ThreadResultCounts{Verified: 1}},
		{"post_message", `{"message":{"revision":"1"}}`, ThreadResultCounts{Verified: 1}},
		{"edit_message", `{"message":{"revision":"2"}}`, ThreadResultCounts{Verified: 1}},
		{"read_thread", `{"messages":[]}`, ThreadResultCounts{Unverified: 1}},
		{"read_thread", `{"thread":{"lastChange":"5"}}`, ThreadResultCounts{Unverified: 1}},
		{"read_message", `{"message":{"position":9007199254740993}}`, ThreadResultCounts{Unverified: 1}},
		{"post_message", `{"message":{"body":"one","body":"two"}}`, ThreadResultCounts{Unverified: 1}},
		{"edit_message", `{"retired":"field"}`, ThreadResultCounts{Unverified: 1}},
	} {
		postgres.Exec(t, db, "UPDATE action_request SET action_group='threads', action_name=$1", tc.method)
		postgres.Exec(t, db, "UPDATE action_execution SET result=$1", tc.raw)
		counts, err := AuditThreadResults(t.Context(), db)
		if err != nil || len(counts) != 1 || counts[tc.method] != tc.want {
			t.Fatalf("%s %s: %v, %v", tc.method, tc.raw, counts, err)
		}
	}
	postgres.Exec(t, db, "UPDATE action_request SET action_name='retired'")
	if counts, err := AuditThreadResults(t.Context(), db); err != nil || counts["unknown"].Unverified != 1 {
		t.Fatalf("unknown method missed: %v, %v", counts, err)
	}
	postgres.Exec(t, db, "UPDATE action_execution SET result=NULL, result_proto='binary'")
	if counts, err := AuditThreadResults(t.Context(), db); err != nil || len(counts) != 0 {
		t.Fatalf("binary reply included: %v, %v", counts, err)
	}
	postgres.Exec(t, db, "UPDATE action_execution SET result='{}', result_proto=NULL")
	postgres.Exec(t, db, "UPDATE action_request SET action_group='tool'")
	if counts, err := AuditThreadResults(t.Context(), db); err != nil || len(counts) != 0 {
		t.Fatalf("opaque tool included: %v, %v", counts, err)
	}
}

func TestBackfillThreadResults(t *testing.T) {
	ctx := t.Context()
	db := cloneDatabase(t)
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO action_request (id,idempotency_key,arguments,state,version,created_at,updated_at,title,caller_namespace,caller_name,action_group,action_name)
 SELECT lpad(n::text,32,'0')::uuid,n::text,'{}','denied',1,now(),now(),'test','ns','caller',
 CASE WHEN n=3 THEN 'tool' ELSE 'threads' END,'read_message' FROM generate_series(1,3) n`)
	postgres.Exec(t, db, `INSERT INTO action_execution(id,request_id,state,created_at,result)
 SELECT id,id,'succeeded',now(),'{"message":{"body":"hello"}}' FROM action_request`)
	begin := func() *sql.Tx {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tx.Rollback() })
		return tx
	}
	batch := threadResults(2)
	postgres.Exec(t, db, `UPDATE action_execution SET result='{"secret":true}' WHERE id='00000000-0000-0000-0000-000000000002'`)
	tx := begin()
	if _, err := batch(ctx, tx, nil); err == nil || err.Error() != "Threads result failed binary replay verification" {
		t.Fatalf("expected redacted error, got %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `UPDATE action_execution SET result='{"message":{"body":"hello"}}'`)
	lock := begin()
	if _, err := lock.ExecContext(ctx, `SELECT id FROM action_execution ORDER BY id LIMIT 1 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	run := func(after *string, changed, skipped int64) *string {
		t.Helper()
		tx := begin()
		step, err := batch(ctx, tx, after)
		if err != nil || step.Rows != changed || step.Skipped != skipped {
			t.Fatalf("batch = %+v, %v", step, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return step.Next
	}
	next := run(nil, 1, 1)
	if next == nil {
		t.Fatal("missing cursor")
	}
	next = run(next, 0, 0)
	if next == nil || run(next, 0, 0) != nil {
		t.Fatal("expected tool page then end of pass")
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	run(nil, 1, 0)
	run(nil, 0, 0)
	if counts, err := AuditThreadResults(ctx, db); err != nil || len(counts) > 0 {
		t.Fatalf("postflight: %v, %v", counts, err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM action_execution WHERE result IS NULL AND result_field IS NULL AND result_proto IS NOT NULL`) != 2 ||
		postgres.Count(t, db, `SELECT count(*) FROM action_execution WHERE result::text='{"message":{"body":"hello"}}'`) != 1 {
		t.Fatal("expected two binary replies and untouched tool JSON")
	}
}
