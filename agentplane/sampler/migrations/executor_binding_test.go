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
	if _, err := provider.UpTo(t.Context(), 111); err != nil {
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

func TestRemoveUnusedExecutorBindings(t *testing.T) {
	for _, targeted := range []bool{false, true} {
		name := "fixed handles survive"
		if targeted {
			name = "refuse stored bindings"
		}
		t.Run(name, func(t *testing.T) {
			db := postgres.Open(t, integrationDatabase.Clone(t))
			provider, err := Provider(db)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := provider.UpTo(t.Context(), 111); err != nil {
				t.Fatal(err)
			}
			conversation := uuid.New()
			postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES ($1,'responses')`, conversation)
			postgres.Exec(t, db, `INSERT INTO sampler_process(id,conversation_id,generation,status,tty)
				VALUES ('test-fixed',$1,1,'running',false)`, conversation)
			if targeted {
				postgres.Exec(t, db, `INSERT INTO sampler_executor_binding(conversation_id,environment_uid,incarnation_uid)
					VALUES ($1,'test-env','test-boot')`, conversation)
			}

			_, err = provider.UpTo(t.Context(), 113)
			if targeted {
				var refusal *pq.Error
				if !errors.As(err, &refusal) || refusal.Code != "55000" {
					t.Fatalf("migration error = %v, want object not in prerequisite state", err)
				}
				if got := postgres.Count(t, db, "SELECT count(*) FROM sampler_executor_binding"); got != 1 {
					t.Fatalf("binding count after refused migration = %d, want 1", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := postgres.Count(t, db, "SELECT count(*) FROM sampler_process WHERE id = 'test-fixed' AND status = 'running'"); got != 1 {
				t.Fatalf("retained fixed process count = %d, want 1", got)
			}
			if got := postgres.Count(t, db, "SELECT count(*) FROM information_schema.columns WHERE table_name = 'sampler_process' AND column_name = 'environment_uid'"); got != 0 {
				t.Fatalf("retired target columns = %d, want 0", got)
			}
			if got := postgres.Count(t, db, "SELECT count(*) FROM information_schema.tables WHERE table_name = 'sampler_executor_binding'"); got != 0 {
				t.Fatalf("retired binding tables = %d, want 0", got)
			}
		})
	}
}
