package sessionstore

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestEffectJSONBackfillPreservesRawEvidenceAndSkipsLockedRows(t *testing.T) {
	store, session, owner := claimedSession(t)
	db := store.DB()
	const (
		lockedID  = "00000000-0000-0000-0000-000000000001"
		settledID = "00000000-0000-0000-0000-000000000002"
		rawID     = "00000000-0000-0000-0000-000000000003"
		markerID  = "00000000-0000-0000-0000-000000000004"
		raw       = `{ "evidence" : ["a\u0000b","a\ud800b"] }`
	)
	postgres.Exec(t, db, `
		INSERT INTO sampler_intent(id,conversation_id,generation,request,result,request_json,result_json) VALUES
			($3,$1,$2,'{"kind":"tool"}',NULL,NULL,NULL),
			($4,$1,$2,'{"kind":"tool"}','null',NULL,NULL),
			($5,$1,$2,'{"kind":"tool","payload_in_json_column":true}','{"payload_in_json_column":true}',$7,$7),
			($6,$1,$2,'{"kind":"tool","payload_in_json_column":true}','{"payload_in_json_column":true}',NULL,NULL)
		`, session.ConversationID, owner.Generation, lockedID, settledID, rawID, markerID, raw)
	// Rows from before the control migration have no projection yet. The
	// compatibility trigger does not fire when only the new column is cleared.
	postgres.Exec(t, db, `UPDATE sampler_intent SET effect_kind=NULL WHERE id IN ($1,$2)`, lockedID, rawID)
	postgres.Exec(t, db, `
		INSERT INTO sampler_interrupt(id,conversation_id,generation,result,result_json) VALUES
			($3,$1,$2,NULL,NULL),
			($4,$1,$2,'{"status":"not_applied"}',NULL),
			($5,$1,$2,'{"payload_in_json_column":true}',$6)
		`, session.ConversationID, owner.Generation, lockedID, settledID, rawID, raw)

	if err := store.CheckEffectReadiness(t.Context()); err == nil {
		t.Fatal("raw readers accepted legacy rows with gaps")
	}
	before, err := store.InventoryEffectJSON(t.Context())
	if want := (EffectJSONInventory{MissingIntentControl: 2, IntentRequests: 3, IntentResults: 2, InterruptResults: 1, MissingEvidence: 2}); err != nil || before != want {
		t.Fatalf("inventory = %+v, %v; want %+v", before, err, want)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `SELECT id FROM sampler_intent WHERE id=$1 FOR UPDATE`, lockedID); err != nil {
		t.Fatal(err)
	}

	remaining, err := store.BackfillEffectJSON(t.Context(), 1)
	if want := (EffectJSONInventory{MissingIntentControl: 1, IntentRequests: 2, IntentResults: 1, MissingEvidence: 2}); err != nil || remaining != want {
		t.Fatalf("first pass = %+v, %v; want %+v", remaining, err, want)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	remaining, err = store.BackfillEffectJSON(t.Context(), 1)
	if want := (EffectJSONInventory{IntentRequests: 1, IntentResults: 1, MissingEvidence: 2}); err != nil || remaining != want {
		t.Fatalf("second pass = %+v, %v; want %+v", remaining, err, want)
	}
	for _, check := range []struct {
		query string
		args  []any
	}{
		{`SELECT count(*) FROM sampler_intent WHERE id=$1 AND request_json::text='{"kind": "tool"}' AND result_json IS NULL AND result IS NULL AND effect_kind='tool'`, []any{lockedID}},
		{`SELECT count(*) FROM sampler_intent WHERE id=$1 AND request_json::text='{"kind": "tool"}' AND result_json::text='null'`, []any{settledID}},
		{`SELECT count(*) FROM sampler_intent WHERE id=$1 AND request_json::text=$2 AND result_json::text=$2 AND effect_kind='tool'`, []any{rawID, raw}},
		{`SELECT count(*) FROM sampler_intent WHERE id=$1 AND request_json IS NULL AND result_json IS NULL`, []any{markerID}},
		{`SELECT count(*) FROM sampler_interrupt WHERE id=$1 AND result_json IS NULL AND result IS NULL`, []any{lockedID}},
		{`SELECT count(*) FROM sampler_interrupt WHERE id=$1 AND result_json::text='{"status": "not_applied"}'`, []any{settledID}},
		{`SELECT count(*) FROM sampler_interrupt WHERE id=$1 AND result_json::text=$2`, []any{rawID, raw}},
	} {
		if got := postgres.Count(t, db, check.query, check.args...); got != 1 {
			t.Errorf("backfill check returned %d rows: %s", got, check.query)
		}
	}

	// Simulate operator reconciliation after recovering the marker's raw evidence.
	postgres.Exec(t, db, `UPDATE sampler_intent SET request_json=$2::json,result_json=$2::json WHERE id=$1`, markerID, raw)
	if remaining, err := store.BackfillEffectJSON(t.Context(), 1); err != nil || !remaining.Empty() {
		t.Fatalf("after reconciliation inventory = %+v, %v; want no gaps", remaining, err)
	}
	if err := store.CheckEffectReadiness(t.Context()); err != nil {
		t.Fatalf("raw readers rejected complete backfill: %v", err)
	}
}

// Test the mixed-version write path: old samplers persist results and can
// subsequently change retry suppression without changing the raw evidence.
func TestLegacyProviderWritesProjectEffectControl(t *testing.T) {
	store, session, owner := claimedSession(t)
	db := store.DB()
	const (
		attemptID = "00000000-0000-0000-0000-000000000001"
		result    = `{ "status": "abandoned", "failure_class": "transient", "capacity_retry_until": "2026-12-11T01:02:03Z" }`
	)
	postgres.Exec(t, db, `INSERT INTO sampler_intent
		(id,conversation_id,generation,request,request_json,provider_step_id,provider_attempt_no,provider_attempt_budget,provider_attempt_lease_until)
		VALUES ($1,$2,$3,'{"kind":"sampling"}','{"kind":"sampling"}',$1,1,2,clock_timestamp())`, attemptID, session.ConversationID, owner.Generation)
	postgres.Exec(t, db, `UPDATE sampler_intent SET result=$2::json::jsonb,result_json=$2::json WHERE id=$1`, attemptID, result)
	postgres.Exec(t, db, `UPDATE sampler_intent SET result=jsonb_set(result,'{provider_retry_suppressed}','"host_loss"',TRUE) WHERE id=$1`, attemptID)
	// Simulate a settled row that predates the migration, then reconcile it.
	postgres.Exec(t, db, `UPDATE sampler_intent SET effect_kind=NULL,provider_retry_suppression=NULL,provider_has_retry_suppression=NULL,
		provider_result_status=NULL,provider_has_result_status=NULL,provider_failure_class=NULL,provider_capacity_retry_until=NULL WHERE id=$1`, attemptID)
	if gaps, err := store.BackfillEffectJSON(t.Context(), 1); err != nil || !gaps.Empty() {
		t.Fatalf("backfill = %+v, %v; want no gaps", gaps, err)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM sampler_intent
		WHERE id=$1 AND effect_kind='sampling' AND provider_result_status='abandoned' AND provider_has_result_status
			AND provider_failure_class='transient' AND provider_retry_suppression='host_loss' AND provider_has_retry_suppression
			AND provider_capacity_retry_until='2026-12-11T01:02:03Z'::timestamptz AND result_json::text=$2`, attemptID, result); got != 1 {
		t.Fatalf("control and immutable result did not survive the backfill")
	}
	postgres.Exec(t, db, `UPDATE sampler_intent SET result='["status"]'::jsonb,result_json='["status"]'::json WHERE id=$1`, attemptID)
	if got := postgres.Count(t, db, `SELECT count(*) FROM sampler_intent
		WHERE id=$1 AND provider_result_status IS NULL AND provider_has_result_status
			AND provider_retry_suppression IS NULL AND NOT provider_has_retry_suppression AND provider_capacity_retry_until IS NULL`, attemptID); got != 1 {
		t.Fatalf("status presence or cleared retry state was not projected")
	}
}
