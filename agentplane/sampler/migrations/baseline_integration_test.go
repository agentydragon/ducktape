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
	postgres.Exec(t, db, `INSERT INTO central_sampler_goose_version(version_id,is_applied) SELECT generate_series(15,70),true`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_goose_version WHERE version_id BETWEEN 15 AND 71 AND is_applied`) != 57 {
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

func TestRequireServiceOwner(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 83)
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,account_uid,configuration,model,effort,source_id,cursor)
	SELECT 'session',id,'old-account','','model','medium','source',0 FROM c`)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("accepted a Session without a service owner")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_session WHERE account_uid='old-account'") != 1 {
		t.Fatal("changed the retained account")
	}
	postgres.Exec(t, db, "UPDATE sampler_session SET account_uid='', service_spiffe_id='spiffe://agentplane/sessions'")
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_session WHERE service_spiffe_id='spiffe://agentplane/sessions'") != 1 {
		t.Fatal("lost the retained owner")
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE sampler_session SET service_spiffe_id=''"); err == nil {
		t.Fatal("accepted an empty service owner")
	}
}
