package sessionstore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestDropLegacyEffectColumnsKeepsRawEvidence(t *testing.T) {
	store, _, owner := claimedSession(t)
	db := store.DB()
	intentID, err := store.RecordNested(t.Context(), owner, IntentTool, map[string]any{"input": "with\x00nul"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishNested(t.Context(), owner, intentID, map[string]any{"output": "with\x00nul"}); err != nil {
		t.Fatal(err)
	}
	// Restore the legacy shape and replay the contraction against retained
	// opaque evidence. The legacy fixture has its compatibility marker but
	// the opaque payload can only be read from the surviving columns.
	restoreLegacyPayloadSchema(t, db)
	postgres.Exec(t, db, `DELETE FROM central_sampler_goose_version WHERE version_id>=30`)
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json=NULL WHERE id=$1`, intentID)
	if err := migrations.Up(t.Context(), db); err == nil {
		t.Fatal("drop allowed loss of a result with no raw copy")
	}
	if found := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_name='sampler_intent' AND column_name IN ('request','result')`); found != 2 {
		t.Fatal("migration dropped legacy columns despite the gap")
	}
	const result = `{"output":"with\u0000nul"}`
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json=$2::json WHERE id=$1`, intentID, result)
	if err := migrations.Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var rollbackReady bool
	if err := db.QueryRowContext(t.Context(), "SELECT sampler_effect_backfill_ready()").Scan(&rollbackReady); err != nil || !rollbackReady {
		t.Fatalf("rollback image readiness = %t, err = %v", rollbackReady, err)
	}
	if found := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_name IN ('sampler_intent','sampler_interrupt') AND column_name IN ('request','result')`); found != 0 {
		t.Fatalf("surviving legacy columns: %d", found)
	}
	if found := postgres.Count(t, db, `SELECT count(*) FROM sampler_intent
		WHERE id=$1 AND result_json::text=$2 AND request_json::text LIKE '%with%' AND effect_kind='tool'`, intentID, result); found != 1 {
		t.Fatal("raw request and result did not survive the cutover")
	}
}
