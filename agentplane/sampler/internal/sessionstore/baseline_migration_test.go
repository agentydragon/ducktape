package sessionstore

import (
	"strings"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestFreshSamplerBaseline(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=71 AND is_applied`); count != 1 {
		t.Fatal("baseline not recorded")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_conversation WHERE id=$1 AND api='responses'`, session.ConversationID); count != 1 {
		t.Fatal("current session was not created")
	}
}

func TestProviderCommandIndexSupportsRecovery(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitProviderCommand(t, store, owner, session.ID, "index-migration-command", false)
	request, prepare := providerAttemptTestPreparation(PendingIntentSampling)
	if _, _, err := store.Begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer()); err != nil {
		t.Fatal(err)
	}
	db := store.DB()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `SET LOCAL enable_seqscan=off`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(t.Context(), `EXPLAIN SELECT 1 FROM sampler_session s
		JOIN sampler_model_step step ON step.conversation_id=s.conversation_id AND step.command_id=s.active_command
		JOIN sampler_provider_attempt a ON a.step_id=step.step_id
		JOIN sampler_intent i ON i.id=a.intent_id
		WHERE s.conversation_id=$1 AND i.generation<$2
		AND a.failure_class='draining' AND NOT a.has_retry_suppression`, session.ConversationID, owner.Generation+1)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "sampler_model_step_command_idx") {
		t.Fatalf("recovery query cannot use provider command index: %s", plan.String())
	}
}

func TestSamplerBaselineConcurrentFreshCreation(t *testing.T) {
	store := newTestStore(t)
	postgres.Exec(t, store.DB(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	var workers sync.WaitGroup
	failures := make(chan error, 2)
	for range 2 {
		workers.Add(1)
		go func() { defer workers.Done(); failures <- migrations.Up(t.Context(), store.DB()) }()
	}
	workers.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=71 AND is_applied`); count != 1 {
		t.Fatal("baseline recorded more than once")
	}
}
