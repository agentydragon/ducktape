package migrations

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func migrationDB(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

func TestPendingIntentMigrationSupportsOverlappingWriters(t *testing.T) {
	db := migrationDB(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 40); err != nil {
		t.Fatal(err)
	}
	const id = "10000000-0000-4000-8000-000000000001"
	const first = "10000000-0000-4000-8000-000000000002"
	const second = "10000000-0000-4000-8000-000000000003"
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES($1,'responses')`, id)
	writeLegacy := func(intentID, kind string) {
		t.Helper()
		postgres.Exec(t, db, `UPDATE sampler_conversation SET pending=jsonb_build_object('id',$2::text,'kind',$3::text)
			WHERE id=$1`, id, intentID, kind)
	}
	check := func(intentID, kind string) {
		t.Helper()
		if count := postgres.Count(t, db, `SELECT count(*) FROM sampler_conversation
			WHERE id=$1 AND pending_intent_id=$2::uuid AND pending_intent_kind=$3::text
				AND pending->>'id'=$2::text AND pending->>'kind'=$3::text`, id, intentID, kind); count != 1 {
			t.Fatalf("legacy and typed pending intent do not both contain %s (%s)", intentID, kind)
		}
	}
	checkCleared := func() {
		t.Helper()
		if count := postgres.Count(t, db, `SELECT count(*) FROM sampler_conversation
			WHERE id=$1 AND pending IS NULL AND pending_intent_id IS NULL AND pending_intent_kind IS NULL`, id); count != 1 {
			t.Fatal("pending intent was not cleared on both sides")
		}
	}

	writeLegacy(first, "sampling")
	if _, err := provider.UpTo(t.Context(), 45); err != nil {
		t.Fatal(err)
	}
	check(first, "sampling")
	writeLegacy(second, "compaction")
	check(second, "compaction")
	postgres.Exec(t, db, `UPDATE sampler_conversation SET pending_intent_id=NULL,pending_intent_kind=NULL WHERE id=$1`, id)
	checkCleared()
	postgres.Exec(t, db, `UPDATE sampler_conversation SET pending_intent_id=$2,pending_intent_kind='interrupt' WHERE id=$1`, id, first)
	check(first, "interrupt")
	postgres.Exec(t, db, `UPDATE sampler_conversation SET pending=NULL WHERE id=$1`, id)
	checkCleared()
	if _, err := db.ExecContext(t.Context(), `UPDATE sampler_conversation SET pending_intent_id=$2 WHERE id=$1`, id, first); err == nil {
		t.Fatal("accepted a pending intent ID without a kind")
	}
}

func TestDropLegacyPendingRequiresParity(t *testing.T) {
	db := migrationDB(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 45); err != nil {
		t.Fatal(err)
	}
	const id = "10000000-0000-4000-8000-000000000011"
	const intentID = "10000000-0000-4000-8000-000000000012"
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api,pending)
		VALUES($1,'responses',jsonb_build_object('id',$2::text,'kind','sampling'))`, id, intentID)
	postgres.Exec(t, db, `ALTER TABLE sampler_conversation DISABLE TRIGGER sampler_mirror_pending_to_legacy`)
	postgres.Exec(t, db, `UPDATE sampler_conversation SET pending_intent_id=NULL,pending_intent_kind=NULL WHERE id=$1`, id)
	postgres.Exec(t, db, `ALTER TABLE sampler_conversation ENABLE TRIGGER sampler_mirror_pending_to_legacy`)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "legacy and typed pending intents disagree") {
		t.Fatalf("migration must refuse to drop the only pending intent copy: %v", err)
	}

	postgres.Exec(t, db, `UPDATE sampler_conversation SET pending=pending WHERE id=$1`, id)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM sampler_conversation
		WHERE id=$1 AND pending_intent_id=$2 AND pending_intent_kind='sampling'`, id, intentID); count != 1 {
		t.Fatal("the typed pending intent did not survive contraction")
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name LIKE 'sampler_%' AND data_type='jsonb'`); count != 0 {
		t.Fatalf("the sampler schema retained %d JSONB columns", count)
	}
}
