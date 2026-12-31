package migrations

import (
	"database/sql"
	"testing"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

const fixtureIdentityUID = "00000000-0000-4000-8000-0000000000d1"

func namedConfiguration(id, setup string) *sessionconfig.Configuration {
	return &sessionconfig.Configuration{
		SessionId:         id,
		ExecutionIdentity: &identitypb.Identity{Name: "fixture-identity", Uid: fixtureIdentityUID},
		Executor:          &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: "fixture-executor"}},
		SetupScript:       proto.String(setup),
	}
}

func byUID(c *sessionconfig.Configuration) *sessionconfig.Configuration {
	c = proto.CloneOf(c)
	c.ExecutionIdentity = &identitypb.Identity{Uid: c.GetExecutionIdentity().GetUid()}
	return c
}

func deterministic(t *testing.T, message proto.Message) []byte {
	t.Helper()
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func journalPin(t *testing.T, c *sessionconfig.Configuration) []byte {
	t.Helper()
	return deterministic(t, &ingresspb.SamplerJournalBinding{
		SessionId: c.GetSessionId(), SourceId: "fixture-source", ExecutionIdentity: c.GetExecutionIdentity(),
		Executor: c.GetExecutor().GetTarget(),
	})
}

func insertConfiguredSession(t *testing.T, db *sql.DB, c *sessionconfig.Configuration, pinned bool) {
	t.Helper()
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id,cursor)
	SELECT $1,id,'spiffe://agentplane/fixture-sessions',$2,'fixture-model','medium','fixture-source',5 FROM c`,
		c.GetSessionId(), deterministic(t, c))
	if pinned {
		postgres.Exec(t, db, `INSERT INTO sampler_journal_protection
			(session_id,destination,store_id,verified_through,reclaimed_through,writer_service_uri,binding)
			VALUES ($1,'history','00000000-0000-4000-8000-0000000000d2',4,2,'spiffe://agentplane/fixture-sampler',$2)`,
			c.GetSessionId(), journalPin(t, c))
	}
}

func execTx(t *testing.T, tx *sql.Tx, query string, args ...any) {
	t.Helper()
	if _, err := tx.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// identityPass commits one batch with a short lock timeout, as the Runner sets one.
func identityPass(t *testing.T, db *sql.DB) background.Step[string] {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	execTx(t, tx, `SET LOCAL lock_timeout = '100ms'`)
	step, err := sessionIdentityUIDs(5)(t.Context(), tx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return step
}

func TestSessionIdentityUIDsRewriteConfigurationsAndPinsTogether(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	want := map[string]*sessionconfig.Configuration{}
	for _, id := range []string{"a-owned", "b-locked", "c-pin-locked", "d-unpinned", "e-current"} {
		c := namedConfiguration(id, "")
		if id == "e-current" {
			c = byUID(c)
		}
		insertConfiguredSession(t, db, c, id != "d-unpinned")
		want[id] = byUID(c)
	}
	postgres.Exec(t, db, `UPDATE sampler_conversation SET owner=gen_random_uuid(), lease_until=now()+interval '1 hour'
		WHERE id=(SELECT conversation_id FROM sampler_session WHERE id='a-owned')`)
	busy, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Rollback()
	// A writer replacing the configuration in flight: the rewrite must start from its value.
	replaced := namedConfiguration("b-locked", "replacement")
	want["b-locked"] = byUID(replaced)
	execTx(t, busy, "UPDATE sampler_session SET configuration=$1 WHERE id='b-locked'", deterministic(t, replaced))
	execTx(t, busy, "UPDATE sampler_journal_protection SET binding=$1 WHERE session_id='b-locked'", journalPin(t, replaced))
	execTx(t, busy, "SELECT 1 FROM sampler_journal_protection WHERE session_id='c-pin-locked' FOR UPDATE")

	if step := identityPass(t, db); step.Next == nil || *step.Next != "e-current" || step.Rows != 1 || step.Skipped != 3 {
		t.Fatalf("expected only the idle unpinned Session to change, and the three busy ones skipped: %+v", step)
	}
	if err := busy.Commit(); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, "UPDATE sampler_conversation SET owner=NULL, lease_until=NULL")
	if step := identityPass(t, db); step.Rows != 3 || step.Skipped != 0 {
		t.Fatalf("expected the three busy Sessions revisited: %+v", step)
	}
	if step := identityPass(t, db); step.Rows != 0 || step.Skipped != 0 {
		t.Fatalf("repeat was not a no-op: %+v", step)
	}
	for id, c := range want {
		if postgres.Count(t, db, "SELECT count(*) FROM sampler_session WHERE id=$1 AND configuration=$2", id, deterministic(t, c)) != 1 {
			t.Errorf("Session %s does not hold the configuration %v", id, c)
		}
		if id != "d-unpinned" && postgres.Count(t, db, `SELECT count(*) FROM sampler_journal_protection
			WHERE session_id=$1 AND binding=$2 AND store_id='00000000-0000-4000-8000-0000000000d2'
			AND verified_through=4 AND reclaimed_through=2`, id, journalPin(t, c)) != 1 {
			t.Errorf("Session %s does not hold the History pin for %v", id, c)
		}
	}
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_journal_protection") != 4 {
		t.Error("the rewrite invented a History pin")
	}
}
