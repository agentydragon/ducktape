package migrations

import (
	"os"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func TestBaselinePreservesDeployedHistory(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO central_sampler_goose_version(version_id,is_applied) SELECT generate_series(15,84),true`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_goose_version WHERE version_id BETWEEN 15 AND 85 AND is_applied`) != 71 {
		t.Fatal("changed deployed history")
	}
}

func TestJournalProtectionBounds(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id,cursor)
	SELECT 'session',id,'spiffe://agentplane/sessions','','model','medium','source',10 FROM c`)
	postgres.Exec(t, db, `INSERT INTO sampler_journal_protection
		(session_id,destination,store_id,verified_through,writer_service_uri,binding)
		VALUES ('session','history',gen_random_uuid(),5,'spiffe://agentplane/central-sampler','binding')`)
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_journal_protection WHERE reclaimed_through=0") != 1 {
		t.Fatal("verification alone must leave the entire journal local")
	}
	for _, floor := range []int{-1, 6} {
		if _, err := db.ExecContext(t.Context(), "UPDATE sampler_journal_protection SET reclaimed_through=$1", floor); err == nil {
			t.Fatalf("accepted invalid reclaimed cursor %d", floor)
		}
	}
	postgres.Exec(t, db, "UPDATE sampler_journal_protection SET reclaimed_through=verified_through")
}

func TestSamplerUpgradeRequiresUIDRewriteBeforeRetiringProgress(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 105); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT 'fixture-retained-session',id,'spiffe://agentplane/fixture-sessions',$1,'fixture-model','medium','fixture-source' FROM c`, []byte("fixture config"))
	postgres.Exec(t, db, `INSERT INTO central_sampler_background_migration(name)
		VALUES ('session_identity_uids')`)
	if _, err := provider.Up(t.Context()); err == nil || !strings.Contains(err.Error(), "session_identity_uids is not finished") {
		t.Fatalf("upgrade error = %v, want the UID rewrite gate", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_goose_version WHERE version_id >=106 AND is_applied`) != 0 {
		t.Fatal("unfinished UID rewrite crossed the contract")
	}

	// Model the former deployed writer's completion records and migration ledger.
	postgres.Exec(t, db, `UPDATE central_sampler_background_migration SET finished_at=now() WHERE name='session_identity_uids'`)
	postgres.Exec(t, db, `INSERT INTO central_sampler_background_migration(name,finished_at)
		VALUES ('recipe_protos',now()), ('intent_protos',now()), ('interrupt_protos',now()), ('fixture-unrelated-job',now())`)
	postgres.Exec(t, db, `INSERT INTO central_sampler_goose_version(version_id,is_applied) VALUES (95,true),(96,true),(97,true),(98,true)`)
	if _, err := provider.UpTo(t.Context(), 107); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_background_migration`) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM central_sampler_background_migration WHERE name='fixture-unrelated-job'`) != 1 {
		t.Fatal("retirement must remove only its four completed jobs")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_session WHERE id='fixture-retained-session' AND configuration=$1`, []byte("fixture config")) != 1 {
		t.Fatal("retirement changed the stored Session")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_goose_version WHERE version_id IN (95,96,97,98,106,107,108) AND is_applied`) != 7 {
		t.Fatal("retirement changed the previously applied migration history")
	}
}
