package migrations

import (
	"database/sql"
	"os"
	"strings"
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

func TestRetireHTTPBodyPreservesSamplerJournal(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 68)
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,account_uid,configuration,model,effort,source_id,cursor)
	SELECT 'session',id,'owner','','model','medium','source',3 FROM c`)
	postgres.Exec(t, db, `INSERT INTO sampler_event_block(session_id,first_sequence,last_sequence,payload)
		VALUES('session',1,2,'packed')`)
	postgres.Exec(t, db, `INSERT INTO sampler_event(session_id,sequence,entry) VALUES('session',3,'loose')`)
	postgres.Exec(t, db, `INSERT INTO sampler_export_checkpoint(session_id,destination,cursor) VALUES('session','history',2)`)
	postgres.Exec(t, db, `INSERT INTO sampler_http_body(session_id,sequence,destination,payload)
		VALUES('session',3,'history','pending')`)
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "sampler_http_body still contains") {
		t.Fatalf("expected nonempty table to block retirement, got %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_http_body WHERE payload='pending'`) != 1 {
		t.Fatal("failed retirement lost a body")
	}
	postgres.Exec(t, db, `DELETE FROM sampler_http_body WHERE session_id='session'`)
	migratetest.UpTo(t, db, schema, 69)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE oid=to_regclass('sampler_http_body')`) != 0 {
		t.Fatal("empty detached table survived retirement")
	}
	if err := migratetest.Through(t, schema, 68).Up(ctx, db); err != nil {
		t.Fatalf("capture-free rollback failed: %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_event e
		JOIN sampler_event_block b USING (session_id)
		JOIN sampler_export_checkpoint c USING (session_id)
		JOIN sampler_session s ON s.id=e.session_id
		WHERE s.cursor=3 AND e.sequence=3 AND e.entry='loose' AND b.first_sequence=1
			AND b.last_sequence=2 AND b.payload='packed' AND c.destination='history' AND c.cursor=2`) != 1 {
		t.Fatal("retirement changed the journal or export checkpoint")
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

func TestTranscriptUpgradeAndOldWriter(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 54)
	postgres.Exec(t, db, `INSERT INTO sampler_content VALUES ('same','fixture','opaque');
		INSERT INTO sampler_context VALUES
			('first','responses',NULL,'same',1), ('second','responses','first','same',2),
			('other','responses','first','same',2), ('third','responses','second','same',3);
		INSERT INTO sampler_conversation(id,api,transcript_context_id,active_context_id)
		VALUES (gen_random_uuid(),'responses','second','other'), (gen_random_uuid(),'responses','first',NULL);
		INSERT INTO sampler_archived_call SELECT id,decode('6100','hex'),'json',2
		FROM sampler_conversation WHERE transcript_context_id='second'`)
	migratetest.UpTo(t, db, schema, 58)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_transcript_record WHERE
		(sequence=1 AND context_id='first') OR (sequence=2 AND context_id='second')`) != 3 ||
		postgres.Count(t, db, "SELECT count(*) FROM sampler_compaction_adoption") != 0 {
		t.Fatal("upgrade lost a shared occurrence or invented compaction provenance")
	}
	old := migratetest.Through(t, schema, 54)
	old.GoMigrations = nil // The pre-upgrade binary only registered SQL.
	if err := old.Up(t.Context(), db); err != nil {
		t.Fatalf("pre-upgrade binary restarting against upgraded schema: %v", err)
	}
	postgres.Exec(t, db, `INSERT INTO sampler_archived_call SELECT id,decode('6200','hex'),'freeform',1
		FROM sampler_conversation WHERE transcript_context_id='first'`)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_archived_call JOIN sampler_tool_call
		USING (conversation_id,call_id,encoding,source_record)`) != 2 {
		t.Fatal("lost a backfilled or newly archived call from the old writer")
	}
	// Old code only publishes a head. A divergent branch must leave it untouched.
	if _, err := db.ExecContext(t.Context(), `UPDATE sampler_conversation SET transcript_context_id='other'
		WHERE transcript_context_id='second'`); err == nil {
		t.Fatal("rewrote a transcript occurrence")
	}
	postgres.Exec(t, db, `UPDATE sampler_conversation SET transcript_context_id='third' WHERE transcript_context_id='second';
		UPDATE sampler_conversation SET transcript_context_id='third' WHERE transcript_context_id='first'`)
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_transcript_record") != 6 ||
		postgres.Count(t, db, "SELECT count(*) FROM sampler_transcript_record WHERE sequence=3 AND context_id='third'") != 2 {
		t.Fatal("old writer did not index exactly the appended suffixes")
	}
}

func TestProviderRecipeBackfillAndLegacyWrites(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 54)
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES('00000000-0000-4000-8000-000000000001','responses');
		INSERT INTO sampler_content(id,kind,payload) VALUES('profile','profile','{}');`)
	const (
		first    = "00000000-0000-4000-8000-000000000010"
		second   = "00000000-0000-4000-8000-000000000011"
		third    = "00000000-0000-4000-8000-000000000012"
		fourth   = "00000000-0000-4000-8000-000000000013"
		fifth    = "00000000-0000-4000-8000-000000000014"
		sixth    = "00000000-0000-4000-8000-000000000015"
		raw      = "00000000-0000-4000-8000-000000000016"
		seventh  = "00000000-0000-4000-8000-000000000017"
		eighth   = "00000000-0000-4000-8000-000000000018"
		ninth    = "00000000-0000-4000-8000-000000000019"
		original = `{"kind":"sampling","api":"responses","connection":"retired","provider_model":"original","url":"https://old.example/v1/responses","profile_id":"profile","source_control":{"opaque":"\u0000\ud800"}}`
		changed  = `{"kind":"sampling","api":"responses","connection":"current","provider_model":"replacement","url":"https://new.example/v1/responses","profile_id":"profile","source_control":{"opaque":"\u0000\ud800"}}`
	)
	// Issue the two writes from the pre-0057 application in the same transaction.
	writeAttempt := func(id, step string, number, budget int, predecessor *string, wire string, frozen bool) {
		t.Helper()
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO sampler_intent (
			id,conversation_id,generation,effect_kind,request_json,provider_step_id,provider_attempt_no,provider_attempt_budget,
			provider_attempt_lease_until,previous_provider_intent_id,provider_command_id)
			VALUES ($1,'00000000-0000-4000-8000-000000000001',1,'sampling',$2::json,$3,$4,$5,clock_timestamp(),$6,'command')`,
			id, wire, step, number, budget, predecessor); err != nil {
			t.Fatal(err)
		}
		if frozen {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO sampler_model_request (id,conversation_id,profile_id,projection_key)
				VALUES ($1,'00000000-0000-4000-8000-000000000001','profile','projection-v1')`, id); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(id, suppression string, budget int) {
		t.Helper()
		postgres.Exec(t, db, `UPDATE sampler_intent SET result_json='{"status":"abandoned","failure_reason":"\u0000\ud800"}'::json,
			provider_result_status='abandoned',provider_has_result_status=TRUE,
			provider_failure_class='transient',provider_retry_suppression=NULLIF($2,''),
			provider_retry_not_before=CASE WHEN $2='' THEN clock_timestamp() END,
			provider_attempt_budget=$3 WHERE id=$1`, id, suppression, budget)
	}
	firstID, secondID, thirdID, fourthID, fifthID := first, second, third, fourth, fifth
	writeAttempt(first, first, 1, 3, nil, original, true)
	finish(first, "", 3)
	writeAttempt(second, first, 2, 3, &firstID, original, true)
	// Host loss clears the old due flags even on a superseded attempt.
	finish(first, "host_loss", 3)
	finish(second, "host_loss", 4)
	writeAttempt(third, first, 3, 4, &secondID, changed, true)
	finish(third, "", 4)
	writeAttempt(raw, raw, 1, 1, nil, `{"kind":"sampling"}`, false)
	migratetest.UpTo(t, db, schema, 57)

	check := func(id, recipe, wire string) {
		t.Helper()
		var gotRecipe, gotWire, legacyWire, projection string
		if err := db.QueryRowContext(t.Context(), `SELECT a.recipe_id::text,r.request_json,i.request_json,r.projection_key
			FROM sampler_provider_attempt a JOIN sampler_request_recipe r USING (step_id,recipe_id)
			JOIN sampler_intent i ON i.id=a.intent_id WHERE a.intent_id=$1`, id).
			Scan(&gotRecipe, &gotWire, &legacyWire, &projection); err != nil {
			t.Fatal(err)
		}
		if gotRecipe != recipe || gotWire != wire || legacyWire != wire || projection != "projection-v1" {
			t.Fatalf("attempt %s resolved to recipe %s, normalized wire %q, legacy wire %q, projection %q", id, gotRecipe, gotWire, legacyWire, projection)
		}
	}
	check(first, first, original)
	check(second, first, original)
	check(third, third, changed)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_provider_attempt WHERE intent_id=$1 AND recipe_id IS NULL`, raw) != 1 {
		t.Fatal("lost the raw provider recovery intent")
	}

	writeBridgeAttempt := func(id, step string, number, generation int, predecessor *string, wire string, profile any) {
		t.Helper()
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(t.Context(), `SELECT pg_advisory_xact_lock_shared(7241822)`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(t.Context(), `SELECT sampler_begin_provider_attempt(
			$1,'00000000-0000-4000-8000-000000000001',$2,'sampling',$3,$4,$5,$5,
			60,$6,'command',NULL,$7,NULL,'projection-v1','{}','{}')`,
			id, generation, wire, step, number, predecessor, profile); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	migratetest.UpTo(t, db, schema, 59)
	// A bridge replica retries a migrated frontier, then an old replica prepares a fresh
	// host-loss request. Its recipe is distinct even if the wire happens to match.
	writeBridgeAttempt(fourth, first, 4, 1, &thirdID, changed, "profile")
	check(fourth, third, changed)
	finish(fourth, "host_loss", 5)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_model_step WHERE step_id=$1 AND budget=5`, first) != 1 {
		t.Fatal("legacy writer's budget update did not reach the step")
	}
	writeAttempt(fifth, first, 5, 5, &fourthID, changed, true)
	check(fifth, fifth, changed)
	finish(fifth, "", 6)
	writeAttempt(sixth, first, 6, 6, &fifthID, changed, true)
	check(sixth, fifth, changed)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_request_recipe WHERE step_id=$1`, first) != 3 {
		t.Fatal("expected one recipe per distinct preparation, including host loss")
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET recipe_id=$1,request_position=999 WHERE intent_id=$2`, first, raw); err == nil {
		t.Fatal("accepted recipe from another step")
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET predecessor_id=$1 WHERE intent_id=$2`, third, sixth); err == nil {
		t.Fatal("accepted a second successor")
	}

	// Refuse to discard old metadata if the matching recipe lost any of it.
	postgres.Exec(t, db, `UPDATE sampler_model_request SET projection_key='mismatched' WHERE id=$1`, fifth)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("recipe cutover accepted mismatched metadata")
	}
	postgres.Exec(t, db, `UPDATE sampler_model_request SET projection_key='projection-v1' WHERE id=$1`, fifth)
	var lastPosition int64
	if err := db.QueryRowContext(t.Context(), `SELECT position FROM sampler_model_request WHERE id=$1`, sixth).Scan(&lastPosition); err != nil {
		t.Fatal(err)
	}
	migratetest.UpTo(t, db, schema, 60)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE oid=to_regclass('sampler_archived_call')`) != 0 {
		t.Fatal("old tool call view survived the writer cutover")
	}
	bridge := migratetest.Through(t, schema, 59)
	bridge.GoMigrations = bridge.GoMigrations[:1] // 0059 embeds only the 0057 Go migration.
	if err := bridge.Up(t.Context(), db); err != nil {
		t.Fatalf("bridge binary could not start after the cutover: %v", err)
	}

	finish(sixth, "", 7)
	sixthID, seventhID := sixth, seventh
	writeBridgeAttempt(seventh, first, 7, 1, &sixthID, changed, "profile")
	finish(seventh, "host_loss", 8)
	writeBridgeAttempt(eighth, first, 8, 2, &seventhID, changed, "profile")
	writeBridgeAttempt(ninth, ninth, 1, 2, nil, original, nil)
	for _, want := range []struct {
		attempt, recipe string
		position        int64
	}{{seventh, fifth, lastPosition + 1}, {eighth, eighth, lastPosition + 2}} {
		if postgres.Count(t, db, `SELECT count(*) FROM sampler_provider_attempt a
			JOIN sampler_request_recipe r USING (step_id,recipe_id)
			JOIN sampler_intent i ON i.id=a.intent_id
			WHERE a.intent_id=$1 AND a.recipe_id=$2 AND a.request_position=$3 AND r.request_json::text=$4
				AND i.request_json IS NULL`,
			want.attempt, want.recipe, want.position, changed) != 1 {
			t.Fatalf("attempt %s did not retain its canonical recipe and order", want.attempt)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_intent i JOIN sampler_provider_attempt a ON a.intent_id=i.id
		WHERE i.id=$1 AND a.recipe_id IS NULL AND a.request_position IS NULL AND i.request_json::text=$2`, ninth, original) != 1 {
		t.Fatal("attempt without a recipe lost its input")
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE sampler_intent SET request_json=NULL WHERE id=$1`, ninth); err == nil {
		t.Fatal("unfrozen attempt accepted a null input")
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET recipe_id=NULL,request_position=NULL WHERE intent_id=$1`, eighth); err == nil {
		t.Fatal("attempt with a null input lost its recipe")
	}
}

func TestRetireRecipeInputsResumesAndPreservesDifferentEvidence(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 59)
	const conversation = "3d4a866a-c6eb-4d42-88f0-dfb5a160b4a2"
	const request = `{"kind":"sampling","profile_id":"profile","source_control":{"opaque":"\u0000\ud800"}}`
	const distinctRequest = `{"kind":"sampling","profile_id":"profile","source_control":{"opaque":"\u0000\ud801"}}`
	ctx := t.Context()
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES($1,'responses')`, conversation)
	postgres.Exec(t, db, `INSERT INTO sampler_content(id,kind,payload) VALUES('profile','profile','{}')`)
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
		id,$1,1,'sampling',$2,id,1::smallint,1::smallint,60,NULL,'command',NULL,profile,NULL,'projection-v1','{}','{}')
		FROM (
			SELECT lpad(to_hex(n),32,'0')::uuid AS id, CASE WHEN n<514 THEN 'profile' END AS profile
			FROM generate_series(1,514) n
		) fixtures ORDER BY id`, conversation, request)
	postgres.Exec(t, db, `UPDATE sampler_intent SET request_json=$1::json
		WHERE id='00000000-0000-0000-0000-000000000201'`, distinctRequest)
	migratetest.UpTo(t, db, schema, 60)
	// The position and ID form the cursor. Split two attempts at the same
	// position across the batch boundary.
	postgres.Exec(t, db, `UPDATE sampler_provider_attempt SET request_position=(
		SELECT request_position FROM sampler_provider_attempt WHERE intent_id='00000000-0000-0000-0000-000000000001'
	) WHERE intent_id='00000000-0000-0000-0000-000000000002'`)

	if _, err := recipeTransaction(ctx, db, initRecipeInputRetirement); err != nil {
		t.Fatal(err)
	}
	if done, err := recipeTransaction(ctx, db, retireRecipeInputBatch); err != nil || done {
		t.Fatalf("first batch = %v, %v", done, err)
	}
	cleared := func() int {
		return postgres.Count(t, db, `SELECT count(*) FROM sampler_intent
			WHERE request_json IS NULL`)
	}
	if got := cleared(); got != 511 {
		t.Fatalf("first batch retired %d inputs, want 511", got)
	}
	owner, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Rollback()
	if _, err := owner.ExecContext(ctx, `SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE`, conversation); err != nil {
		t.Fatal(err)
	}
	batch, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer batch.Rollback()
	if _, err := batch.ExecContext(ctx, `SET LOCAL lock_timeout='20ms'`); err != nil {
		t.Fatal(err)
	}
	if _, err := retireRecipeInputBatch(ctx, batch); err == nil {
		t.Fatal("input retirement did not wait for the conversation owner")
	}
	if err := batch.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := owner.Rollback(); err != nil {
		t.Fatal(err)
	}

	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE oid=to_regclass('sampler_recipe_input_retirement')`) != 0 {
		t.Fatal("completed backfill left a progress table")
	}
	if got := cleared(); got != 512 {
		t.Fatalf("resumed retirement cleared %d inputs, want 512", got)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_request_recipe WHERE request_json::text=$1`, request) != 513 ||
		postgres.Count(t, db, `SELECT count(*) FROM sampler_intent WHERE
			(id='00000000-0000-0000-0000-000000000202' AND request_json::text=$1)
			OR (id='00000000-0000-0000-0000-000000000201' AND request_json::text=$2)`, request, distinctRequest) != 2 {
		t.Fatal("retirement changed the frozen recipes, unfrozen input, or distinct legacy input")
	}
}

func TestTranscriptBackfillRollsBackBrokenChain(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 54)
	postgres.Exec(t, db, `INSERT INTO sampler_content VALUES ('input','fixture','original');
		INSERT INTO sampler_context VALUES ('head','responses',NULL,'input',2);
		INSERT INTO sampler_conversation(id,api,transcript_context_id) VALUES(gen_random_uuid(),'responses','head')`)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("indexed an incomplete transcript")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM central_sampler_goose_version WHERE version_id>=55") != 0 ||
		postgres.Count(t, db, `SELECT count(*) FROM sampler_conversation c JOIN sampler_context n ON n.id=c.transcript_context_id
			JOIN sampler_content p ON p.id=n.content_id WHERE p.payload='original' AND to_regclass('sampler_transcript_record') IS NULL`) != 1 {
		t.Fatal("failed upgrade changed the original transcript or retained partial migration state")
	}
	postgres.Exec(t, db, "UPDATE sampler_context SET item_count=1 WHERE id='head'")
	if err := Up(t.Context(), db); err != nil {
		t.Fatalf("resume after repairing the fixture: %v", err)
	}
}

func TestOnlineRecipeCaptureAndRestart(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 56)
	ctx := t.Context()
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES(md5('conversation')::uuid,'responses');
 INSERT INTO sampler_content(id,kind,payload) VALUES('profile','profile','{}');
 INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json,
 provider_step_id,provider_attempt_no,provider_attempt_budget,provider_attempt_lease_until)
 SELECT id,md5('conversation')::uuid,1,'sampling','{}',id,1,1,now()
 FROM (SELECT md5(n::text)::uuid AS id FROM generate_series(1,300) n) steps`)
	advance := func() bool {
		t.Helper()
		done, err := recipeTransaction(ctx, db, advanceRecipes)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	if advance() || advance() {
		t.Fatal("cut over before scanning the second page")
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM sampler_model_step"); n != 256 {
		t.Fatalf("first batch = %d", n)
	}
	// A writer that reserved a lower queue sequence commits after another
	// writer and the next batch. A sequence watermark would lose its update.
	writer, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err = writer.ExecContext(ctx, `UPDATE sampler_intent SET provider_attempt_budget=4
 WHERE id=(SELECT step_id FROM sampler_model_step ORDER BY step_id LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO sampler_model_request(id,conversation_id,profile_id,projection_key)
 SELECT step_id,conversation_id,'profile','late' FROM sampler_model_step ORDER BY step_id DESC LIMIT 1`)
	if advance() {
		t.Fatal("missed second batch")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_request_recipe WHERE projection_key='late'") != 1 {
		t.Fatal("a lower uncommitted queue sequence stalled the later request")
	}
	if err = writer.Commit(); err != nil {
		t.Fatal(err)
	}
	// Abort a transaction after it claimed the change. A new Goose invocation
	// must resume from the last committed cursor and reprocess this queue row.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = advanceRecipes(ctx, tx); err != nil {
		t.Fatal(err)
	}
	// The migration is still inside its batch transaction. A live writer
	// must be able to lock the conversation and its intent while the copy is uncommitted.
	postgres.Exec(t, db, `BEGIN;
		SET LOCAL lock_timeout='500ms';
		SELECT id FROM sampler_conversation FOR UPDATE;
		SELECT id FROM sampler_intent ORDER BY id LIMIT 1 FOR UPDATE;
		UPDATE sampler_intent SET provider_attempt_budget=5
		WHERE id=(SELECT step_id FROM sampler_model_step ORDER BY step_id DESC LIMIT 1);
		COMMIT`)
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err = Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_provider_attempt") != 300 ||
		postgres.Count(t, db, "SELECT count(*) FROM sampler_model_step WHERE budget=4") != 1 ||
		postgres.Count(t, db, "SELECT count(*) FROM sampler_model_step WHERE budget=5") != 1 ||
		postgres.Count(t, db, "SELECT count(*) FROM sampler_request_recipe WHERE projection_key='late'") != 1 {
		t.Fatal("lost in-flight changes on resume")
	}
}

func TestRecipeCutoverRechecksQueue(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 56)
	ctx := t.Context()
	for {
		done, err := recipeTransaction(ctx, db, advanceRecipes)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			break
		}
	}
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES(md5('conversation')::uuid,'responses');
 INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json,
 provider_step_id,provider_attempt_no,provider_attempt_budget,provider_attempt_lease_until)
 VALUES(md5('late')::uuid,md5('conversation')::uuid,1,'sampling','{}',md5('late')::uuid,1,1,now())`)
	if done, err := recipeTransaction(ctx, db, cutoverRecipes); err != nil || done {
		t.Fatalf("missed a writer before cutover: %v %v", done, err)
	}
	// Simulate a process dying after the switch but before Goose records 57.
	if err := migrateRecipes(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_provider_attempt WHERE intent_id=md5('late')::uuid`) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=57 AND is_applied`) != 1 {
		t.Fatal("cutover did not survive restart")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_constraint WHERE convalidated AND conname IN
		('sampler_model_step_step_id_fkey','sampler_model_step_conversation_id_fkey','sampler_provider_attempt_intent_id_fkey')`) != 3 {
		t.Fatal("missing or unvalidated recipe references")
	}
}

func TestAlreadyAppliedOfflineRecipes(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	original := schema
	original.ExcludeNames = nil
	original.GoMigrations = nil
	migratetest.UpTo(t, db, original, 57)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=57 AND is_applied`) != 1 {
		t.Fatal("repeated an applied migration")
	}
}

func TestCanonicalCallsPreserveLegacyConflictHandling(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 57)
	postgres.Exec(t, db, `INSERT INTO sampler_content VALUES ('same','fixture','opaque');
		INSERT INTO sampler_context VALUES ('first','responses',NULL,'same',1);
		INSERT INTO sampler_conversation(id,api,transcript_context_id)
		VALUES (gen_random_uuid(),'responses','first');
		INSERT INTO sampler_archived_call SELECT id,decode('6100','hex'),'json',1 FROM sampler_conversation;
		UPDATE sampler_tool_call SET encoding='freeform'`)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("retired conflicting archived calls")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_archived_call WHERE encoding='json'`) != 1 {
		t.Fatal("failed migration changed the original archive")
	}
	postgres.Exec(t, db, `UPDATE sampler_tool_call SET encoding='json'`)
	migratetest.UpTo(t, db, schema, 58)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE oid='sampler_archived_call'::regclass AND relkind='v'`) != 1 {
		t.Fatal("archive still has independent storage")
	}
	// Exercise the insert form from 0057, including a collision with a direct write.
	postgres.Exec(t, db, `INSERT INTO sampler_tool_call SELECT id,decode('6200','hex'),'json',1 FROM sampler_conversation`)
	result, err := db.ExecContext(t.Context(), `INSERT INTO sampler_archived_call(conversation_id,call_id,encoding,source_record)
		SELECT id,call_id,'json',1 FROM sampler_conversation CROSS JOIN
		unnest(ARRAY[decode('6100','hex'),decode('6200','hex'),decode('6300','hex')]) AS calls(call_id)
		ON CONFLICT (conversation_id,call_id) DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("legacy inserted %d calls, want 1: %v", n, err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM sampler_tool_call") != 3 {
		t.Fatal("canonical calls lost a legacy or current write")
	}
}

func TestProviderControlWriterOverlap(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 61)
	const (
		conversation = "00000000-0000-4000-8000-000000000001"
		step         = "00000000-0000-4000-8000-000000000002"
		retry        = "00000000-0000-4000-8000-000000000003"
	)
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES($1,'responses')`, conversation)
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
		$1,$2,1,'sampling','{}',$1,1::smallint,2::smallint,60,NULL,'command',NULL,NULL,NULL,NULL,NULL,NULL)`, step, conversation)
	migratetest.UpTo(t, db, schema, 62)
	// A previous release can settle the first attempt and start a retry.
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json='{}',provider_failure_class='transient',
		provider_retry_not_before=clock_timestamp() WHERE id=$1`, step)
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
		$1,$2,1,'sampling','{}',$3,2::smallint,2::smallint,60,$3,'command',NULL,NULL,NULL,NULL,NULL,NULL)`, retry, conversation, step)
	postgres.Exec(t, db, `UPDATE sampler_budget_writer SET budget=3 WHERE step_id=$1`, step)
	postgres.Exec(t, db, `UPDATE sampler_attempt_writer SET retry_not_before=NULL,retry_suppression='host_loss',
		has_retry_suppression=TRUE WHERE intent_id=$1`, step)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_provider_attempt a
		JOIN sampler_model_step s USING (step_id) JOIN sampler_intent i ON i.id=a.intent_id
		WHERE a.intent_id=$1 AND s.budget=3 AND a.budget_at_retry=2 AND i.provider_attempt_budget=2
			AND a.failure_class='transient' AND a.retry_suppression='host_loss'
			AND i.provider_has_retry_suppression AND a.retry_not_before IS NULL`, step) != 1 ||
		postgres.Count(t, db, `SELECT count(*) FROM sampler_intent WHERE id=$1 AND provider_attempt_budget=3`, retry) != 1 {
		t.Fatal("mixed-version retry changed historical state or lost the budget grant")
	}
}

func TestCanonicalProviderControlsRejectDriftAndKeepRollbackWrites(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 61)
	const (
		conversation = "00000000-0000-4000-8000-000000000001"
		step         = "00000000-0000-4000-8000-000000000002"
		retry        = "00000000-0000-4000-8000-000000000003"
		last         = "00000000-0000-4000-8000-000000000004"
	)
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES($1,'responses')`, conversation)
	begin := func(id string, predecessor any, number, budget int) {
		t.Helper()
		postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
			$1,$2,1,'sampling','{}',$3,$4,$5,60,$6,'command',NULL,NULL,NULL,NULL,NULL,NULL)`,
			id, conversation, step, number, budget, predecessor)
	}
	begin(step, nil, 1, 2)
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json='null',provider_has_result_status=FALSE WHERE id=$1`, step)
	begin(retry, step, 2, 2)
	migratetest.UpTo(t, db, schema, 62)
	postgres.Exec(t, db, `UPDATE sampler_budget_writer SET budget=3 WHERE step_id=$1`, step)
	postgres.Exec(t, db, `UPDATE sampler_provider_attempt SET retry_suppression='unexpected' WHERE intent_id=$1`, retry)
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("retired controls despite a difference in retry suppression")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_intent WHERE provider_step_id=$1`, step) != 2 {
		t.Fatal("failed parity check dropped the old controls")
	}
	postgres.Exec(t, db, `UPDATE sampler_provider_attempt SET retry_suppression=NULL WHERE intent_id=$1`, retry)
	migratetest.UpTo(t, db, schema, 63)
	if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns WHERE table_name='sampler_intent'
		AND (column_name LIKE 'provider_%' OR column_name='previous_provider_intent_id')`) != 0 {
		t.Fatal("legacy provider columns survived cutover")
	}
	// Exercise the rollback binary's admission, settlement and budget interfaces.
	postgres.Exec(t, db, `UPDATE sampler_intent SET result_json='{}' WHERE id=$1`, retry)
	postgres.Exec(t, db, `UPDATE sampler_attempt_writer SET failure_class='transient',
		retry_not_before=clock_timestamp() WHERE intent_id=$1`, retry)
	begin(last, retry, 3, 3)
	postgres.Exec(t, db, `UPDATE sampler_budget_writer SET budget=4 WHERE step_id=$1`, step)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_provider_attempt a JOIN sampler_intent i ON i.id=a.intent_id
		JOIN sampler_model_step s USING (step_id) WHERE s.budget=4 AND (
			(a.attempt_no=1 AND a.budget_at_retry=2 AND i.result_json::text='null' AND NOT a.has_result_status)
			OR (a.attempt_no=2 AND a.budget_at_retry=3 AND a.failure_class='transient' AND a.retry_not_before IS NOT NULL)
			OR (a.attempt_no=3 AND a.budget_at_retry IS NULL AND i.result_json IS NULL))`) != 3 {
		t.Fatal("historical or rollback writer evidence lost")
	}
	migratetest.UpTo(t, db, schema, 64)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE oid IN
		(to_regclass('sampler_attempt_writer'), to_regclass('sampler_budget_writer'))`) != 0 {
		t.Fatal("obsolete provider write views survived retirement")
	}
	postgres.Exec(t, db, `UPDATE sampler_provider_attempt SET failure_class='transient' WHERE intent_id=$1`, last)
	postgres.Exec(t, db, `UPDATE sampler_model_step SET budget=5 WHERE step_id=$1`, step)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
		WHERE a.step_id=$1 AND s.budget=5 AND (
			(a.attempt_no=1 AND a.budget_at_retry=2)
			OR (a.attempt_no=2 AND a.budget_at_retry=3)
			OR (a.attempt_no=3 AND a.budget_at_retry IS NULL AND a.failure_class='transient'))`, step) != 3 {
		t.Fatal("direct writes or historical budgets lost after view retirement")
	}
	for _, query := range []string{
		`UPDATE sampler_model_step SET budget=2`,
		`DELETE FROM sampler_provider_attempt WHERE attempt_no=3`,
		`INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json)
		  SELECT gen_random_uuid(),id,1,'compaction','{}' FROM sampler_conversation`,
	} {
		if _, err := db.ExecContext(t.Context(), query); err == nil {
			t.Fatalf("accepted invalid controls: %s", query)
		}
	}
}

func TestProviderRecipeRoutesAcrossWriterRoll(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 65)
	const (
		conversation = "00000000-0000-4000-8000-000000000001"
		previous     = "00000000-0000-4000-8000-000000000002"
		current      = "00000000-0000-4000-8000-000000000003"
	)
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES($1,'responses')`, conversation)
	postgres.Exec(t, db, `INSERT INTO sampler_content(id,kind,payload) VALUES('profile','profile','{}')`)
	// A 0064 replica serving during the roll keeps its entry point and records no route.
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
		$1,$2,1,'sampling','{}',$1,1::smallint,1::smallint,60,NULL,'command',NULL,'profile',NULL,'projection-v1','{}','{}')`,
		previous, conversation)
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
		$1,$2,1,'sampling','{}',$1,1::smallint,1::smallint,60,NULL,'command',NULL,'profile',NULL,'projection-v1','{}','{}',
		'responses','fixture-connection','fixture-model','https://provider.example/v1/responses')`, current, conversation)
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_request_recipe WHERE
		(recipe_id=$1 AND num_nulls(api,connection,provider_model,url)=4) OR
		(recipe_id=$2 AND (api,connection,provider_model,url)=
			('responses','fixture-connection','fixture-model','https://provider.example/v1/responses'))`,
		previous, current) != 2 {
		t.Fatal("writer entry points did not record their routes")
	}
}

func TestRecipeRouteBackfillDecodesOpaqueRequests(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 65)
	const (
		conversation = "00000000-0000-4000-8000-000000000001"
		current      = "00000000-0000-4000-8000-00000000ffff"
		// PostgreSQL JSON field extraction rejects the escapes in source_control.
		request = `{"kind":"sampling","api":"responses","connection":"fixture-retired","provider_model":"fixture-original","url":"https://old.example/v1/responses","profile_id":"profile","source_control":{"opaque":"\u0000\ud800"}}`
	)
	postgres.Exec(t, db, `INSERT INTO sampler_conversation(id,api) VALUES($1,'responses')`, conversation)
	postgres.Exec(t, db, `INSERT INTO sampler_content(id,kind,payload) VALUES('profile','profile','{}')`)
	// One more than a batch from 0064 replicas, then one from a 0065 replica.
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
		id,$1,1,'sampling',$2,id,1::smallint,1::smallint,60,NULL,'command',NULL,'profile',NULL,'projection-v1','{}','{}')
		FROM (SELECT lpad(to_hex(n),32,'0')::uuid AS id FROM generate_series(1,513) n) fixtures ORDER BY id`,
		conversation, request)
	postgres.Exec(t, db, `SELECT sampler_begin_provider_attempt(
		$1,$2,1,'sampling','{}',$1,1::smallint,1::smallint,60,NULL,'command',NULL,'profile',NULL,'projection-v1','{}','{}',
		'responses','fixture-current','fixture-model','https://provider.example/v1/responses')`, current, conversation)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	// A restart after the last commit, before Goose records 0067, repeats it.
	if err := fillRecipeRoutes(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM sampler_request_recipe WHERE (api,connection,provider_model,url)=
			('responses','fixture-retired','fixture-original','https://old.example/v1/responses')`) != 513 ||
		postgres.Count(t, db, `SELECT count(*) FROM sampler_request_recipe WHERE recipe_id=$1 AND (api,connection,provider_model,url)=
			('responses','fixture-current','fixture-model','https://provider.example/v1/responses')`, current) != 1 {
		t.Fatal("backfill lost or changed a recorded route")
	}
	for _, query := range []string{
		`SELECT sampler_begin_provider_attempt(id,conversation_id,1,'sampling','{}',id,1::smallint,1::smallint,60,NULL,
			'command',NULL,'profile',NULL,'projection-v1','{}','{}') FROM (
				SELECT gen_random_uuid() AS id, id AS conversation_id FROM sampler_conversation) fixtures`,
		`UPDATE sampler_request_recipe SET url=NULL`,
	} {
		if _, err := db.ExecContext(t.Context(), query); err == nil {
			t.Fatalf("accepted a recipe without a route: %s", query)
		}
	}
}
