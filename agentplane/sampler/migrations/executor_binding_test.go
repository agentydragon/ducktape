package migrations

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

func TestProcessTargetsBelongToTheSameConversation(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 110); err != nil {
		t.Fatal(err)
	}
	first, second := uuid.New(), uuid.New()
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES ($1,'responses'),($2,'responses')`, first, second)
	const fixed = `INSERT INTO sampler_process(id,conversation_id,generation,status,tty)
		VALUES ($1,$2,1,'running',false)`
	postgres.Exec(t, db, fixed, "retained", first)
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, fixed, "fixed", first)
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_process WHERE environment_uid IS NULL") != 2 {
		t.Fatal("existing handles and fixed-target writes must keep the Session target")
	}
	postgres.Exec(t, db, `INSERT INTO sampler_executor_binding(conversation_id, environment_uid, incarnation_uid, executor_session)
		VALUES ($1,'env-a','boot-a','native-a'), ($1,'env-b','boot-b','native-b'), ($2,'env-a','boot-a','native-c')`, first, second)
	const targeted = `INSERT INTO sampler_process(id,conversation_id,generation,status,tty,environment_uid)
		VALUES ($1,$2,1,'running',false,$3)`
	postgres.Exec(t, db, targeted, "first-b", first, "env-b")
	_, err = db.ExecContext(t.Context(), targeted, "second-b", second, "env-b")
	var violation *pq.Error
	if !errors.As(err, &violation) || violation.Code != "23503" {
		t.Fatalf("process referenced another conversation's binding: %v; want foreign key violation", err)
	}
}
