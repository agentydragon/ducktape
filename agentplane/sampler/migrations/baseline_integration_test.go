package migrations

import (
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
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
	postgres.Exec(t, db, `INSERT INTO central_sampler_goose_version(version_id,is_applied) SELECT generate_series(15,46),true`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_goose_version WHERE version_id BETWEEN 15 AND 47 AND is_applied`) != 33 {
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
	) INSERT INTO sampler_session(id,conversation_id,account_uid,configuration,model,effort,source_id,cursor)
	SELECT 'session',id,'owner','','model','medium','source',10 FROM c`)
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

func TestRecoveryWaitAgeAcrossMigration(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 52)
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,account_uid,configuration,model,effort,source_id,awaiting_native_recovery_turn)
	SELECT 'session',id,'owner','','model','medium','source',true FROM c`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	waitSinceKnown := func() bool {
		t.Helper()
		return postgres.Count(t, db, `SELECT count(*) FROM sampler_session WHERE native_recovery_waiting_since IS NOT NULL`) == 1
	}
	// An old writer updates only the existing boolean marker.
	postgres.Exec(t, db, `UPDATE sampler_session SET awaiting_native_recovery_turn=true`)
	if waitSinceKnown() {
		t.Fatal("inferred an age for a preexisting wait")
	}
	postgres.Exec(t, db, `UPDATE sampler_session SET awaiting_native_recovery_turn=false`)
	postgres.Exec(t, db, `UPDATE sampler_session SET awaiting_native_recovery_turn=true`)
	if !waitSinceKnown() {
		t.Fatal("new wait has no timestamp")
	}
	postgres.Exec(t, db, `UPDATE sampler_session SET awaiting_native_recovery_turn=false`)
	if waitSinceKnown() {
		t.Fatal("closed wait retained its timestamp")
	}
}
