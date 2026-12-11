package sessionstore

import (
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestFreshSamplerBaseline(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=15 AND is_applied`); count != 1 {
		t.Fatal("baseline not recorded")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=16 AND is_applied`); count != 1 {
		t.Fatal("provider attempt migration not recorded")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=24 AND is_applied`); count != 1 {
		t.Fatal("command admission metadata migration not recorded")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_conversation WHERE id=$1 AND api='responses'`, session.ConversationID); count != 1 {
		t.Fatal("current session was not created")
	}
}

func TestDropLegacyEnvironmentContextKeepsRawJSON(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	db := store.DB()
	restoreLegacyPendingSchema(t, db)
	postgres.Exec(t, db, `ALTER TABLE sampler_conversation ADD COLUMN environment_context_jsonb jsonb;
		CREATE FUNCTION sampler_environment_context_mirror() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END; $$;
		DELETE FROM central_sampler_goose_version WHERE version_id>=40`)
	raw := `{"cwd":"/new\u0000path"}`
	postgres.Exec(t, db, `UPDATE sampler_conversation
		SET environment_context=$2::json, environment_context_jsonb='{"cwd":"/old"}'
		WHERE id=$1`, session.ConversationID, raw)
	if err := migrations.Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='sampler_conversation' AND column_name='environment_context_jsonb'`); count != 0 {
		t.Fatal("legacy environment context column remains")
	}
	var got string
	if err := db.QueryRowContext(t.Context(), `SELECT environment_context::text
		FROM sampler_conversation WHERE id=$1`, session.ConversationID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != raw {
		t.Fatalf("environment context = %q, want %q", got, raw)
	}
}

func TestPendingIntentMigrationSupportsOverlappingWriters(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	db := store.DB()
	id := session.ConversationID
	first, second := uuid.NewString(), uuid.NewString()
	restoreLegacyPendingSchema(t, db)
	postgres.Exec(t, db, `DELETE FROM central_sampler_goose_version WHERE version_id>=41`)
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
	if err := migrations.Up(t.Context(), db); err != nil {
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

func TestContextControlJSONMigrationPreservesExistingCheckpoints(t *testing.T) {
	store := newTestStore(t)
	db := store.DB()
	first := openSessionForStore(t, store, "").ConversationID
	second := openSessionForStore(t, store, "").ConversationID
	restoreLegacyContextControlSchema(t, db)
	postgres.Exec(t, db, `DELETE FROM central_sampler_goose_version WHERE version_id>=43`)
	postgres.Exec(t, db, `UPDATE sampler_conversation SET transcript_control='{"pending_effort":"high"}',
		active_control='{"execution_snapshot":{"cells":[],"processes":[]}}' WHERE id=$1`, first)
	postgres.Exec(t, db, `UPDATE sampler_conversation SET transcript_control=NULL, active_control='null' WHERE id=$1`, second)

	if err := migrations.Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='sampler_conversation'
		AND column_name IN ('transcript_control','active_control') AND data_type='json'`); count != 2 {
		t.Fatal("context control columns did not switch to json")
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM sampler_conversation WHERE id=$1
		AND transcript_control::jsonb='{"pending_effort":"high"}'::jsonb
		AND active_control::jsonb='{"execution_snapshot":{"cells":[],"processes":[]}}'::jsonb`, first); count != 1 {
		t.Fatal("existing context checkpoints changed")
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM sampler_conversation WHERE id=$1
		AND transcript_control IS NULL AND active_control::text='null'`, second); count != 1 {
		t.Fatal("the migration changed the distinction between SQL NULL and JSON null")
	}
}

func TestProviderCommandIndexMigrationResumesInterruptedBuild(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitProviderCommand(t, store, owner, session.ID, "index-migration-command", false)
	request, prepare := providerAttemptTestRequest(PendingIntentSampling)
	if _, _, err := store.begin(t.Context(), owner, request, prepare, providerAttemptTestPolicyPointer()); err != nil {
		t.Fatal(err)
	}
	db := store.DB()
	restoreLegacyPayloadSchema(t, db)
	postgres.Exec(t, db, `DROP INDEX sampler_intent_provider_command_idx`)
	// Replay version 28 and later migrations with a contiguous history.
	postgres.Exec(t, db, `DELETE FROM central_sampler_goose_version WHERE version_id>=28`)
	// A failed concurrent scan leaves an invalid catalog entry, as an interrupted build can.
	if _, err := db.ExecContext(t.Context(), `CREATE INDEX CONCURRENTLY sampler_intent_provider_command_idx ON sampler_intent ((1/(generation-generation)))`); err == nil {
		t.Fatal("expected index build to fail")
	}
	if err := migrations.Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, db, `SELECT count(*) FROM pg_index WHERE indexrelid='sampler_intent_provider_command_idx'::regclass AND indisvalid`); count != 1 {
		t.Fatal("migration did not rebuild the invalid index")
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `SET LOCAL enable_seqscan=off`); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(t.Context(), `EXPLAIN SELECT 1 FROM sampler_intent i JOIN sampler_session s ON s.conversation_id=i.conversation_id
		WHERE i.conversation_id=$1 AND i.generation<$2 AND i.provider_command_id=s.active_command
		AND i.provider_failure_class='draining' AND NOT i.provider_has_retry_suppression`, session.ConversationID, owner.Generation+1)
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
	if !strings.Contains(plan.String(), "sampler_intent_provider_command_idx") {
		t.Fatalf("recovery query cannot use provider command index: %s", plan.String())
	}
}

func TestMigrationDeletesRetainedPreIdentitySamplerSessions(t *testing.T) {
	store := newTestStore(t)
	retained := openSessionForStore(t, store, "")
	missingIdentity := openSessionForStore(t, store, "")
	retiredPrincipal := openSessionForStore(t, store, "")
	for _, session := range []*Session{retained, missingIdentity, retiredPrincipal} {
		admitInput(t, store, session.ID, uuid.NewString(), "fixture input")
		if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sampler_export_checkpoint(session_id,destination,cursor)
			VALUES($1,'fixture-history',1)`, session.ID); err != nil {
			t.Fatal(err)
		}
	}
	setConfiguration := func(session *Session, clearIdentity, addRetiredPrincipal bool) {
		t.Helper()
		request := &sessionconfig.Configuration{}
		if err := proto.Unmarshal(session.Configuration, request); err != nil {
			t.Fatal(err)
		}
		if clearIdentity {
			request.ExecutionIdentity = nil
		}
		if addRetiredPrincipal {
			request.ProtoReflect().SetUnknown(retiredExecutionPrincipalWire())
		}
		configuration, err := proto.MarshalOptions{Deterministic: true}.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB().ExecContext(t.Context(), "UPDATE sampler_session SET configuration=$2 WHERE id=$1", session.ID, configuration); err != nil {
			t.Fatal(err)
		}
	}
	setConfiguration(missingIdentity, true, false)
	setConfiguration(retiredPrincipal, false, true)

	removePostV17SamplerMigrations(t, store.DB())
	postgres.Exec(t, store.DB(), "DELETE FROM central_sampler_goose_version WHERE version_id=17 AND is_applied")
	if err := migrations.Up(t.Context(), store.DB()); err != nil {
		t.Fatal(err)
	}
	for _, deleted := range []*Session{missingIdentity, retiredPrincipal} {
		for table, column := range map[string]string{
			"sampler_session":           "id",
			"sampler_command":           "session_id",
			"sampler_event":             "session_id",
			"sampler_export_checkpoint": "session_id",
		} {
			if count := postgres.Count(t, store.DB(), "SELECT count(*) FROM "+table+" WHERE "+column+"=$1", deleted.ID); count != 0 {
				t.Fatalf("pre-Identity Session %s retained %d rows in %s", deleted.ID, count, table)
			}
		}
		if count := postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_conversation WHERE id=$1", deleted.ConversationID); count != 0 {
			t.Fatalf("pre-Identity conversation %s remains", deleted.ConversationID)
		}
	}
	if count := postgres.Count(t, store.DB(), "SELECT count(*) FROM sampler_session WHERE id=$1", retained.ID); count != 1 {
		t.Fatalf("current Session count=%d, want 1", count)
	}
}

func TestSamplerBaselineAdoptsCompletedRewriteWithoutTouchingData(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_export_checkpoint(session_id,destination,cursor) VALUES($1,'fixture-history',73)`, session.ID)
	removePostV17SamplerMigrations(t, store.DB())
	// Model a database that has the completed v14 rewrite and the v15 schema, but
	// lost the v15 Goose marker before v16 existed. Re-run both adoption and the
	// new provider-attempt migration from that state.
	postgres.Exec(t, store.DB(), `DROP INDEX sampler_intent_provider_retry_due_idx`)
	postgres.Exec(t, store.DB(), `DROP INDEX sampler_intent_provider_predecessor_idx`)
	postgres.Exec(t, store.DB(), `DROP INDEX sampler_intent_provider_attempt_step_idx`)
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_intent DROP CONSTRAINT sampler_intent_provider_attempt_fields_check`)
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_intent DROP CONSTRAINT sampler_intent_provider_previous_fk`)
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_intent DROP CONSTRAINT sampler_intent_provider_step_fk`)
	postgres.Exec(t, store.DB(), `ALTER TABLE sampler_intent
		DROP COLUMN provider_step_id, DROP COLUMN provider_attempt_no, DROP COLUMN provider_attempt_budget,
		DROP COLUMN provider_attempt_lease_until, DROP COLUMN provider_retry_not_before,
		DROP COLUMN previous_provider_intent_id, DROP COLUMN provider_command_id`)
	postgres.Exec(t, store.DB(), `DELETE FROM central_sampler_goose_version WHERE version_id>=15`)
	postgres.Exec(t, store.DB(), `INSERT INTO central_sampler_goose_version(version_id,is_applied) SELECT generate_series(1,14),true`)
	var relation uint64
	if err := store.DB().QueryRowContext(t.Context(), `SELECT 'sampler_event'::regclass::oid`).Scan(&relation); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrations.Up(t.Context(), store.DB()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.ConversationID != session.ConversationID || got.SourceID != session.SourceID || got.Cursor != session.Cursor {
		t.Fatal("adoption changed session identity")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id BETWEEN 1 AND 16 AND is_applied`); count != 16 {
		t.Fatal("adoption rewrote Goose history")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM pg_class WHERE oid=$1 AND relname='sampler_event'`, relation); count != 1 {
		t.Fatal("adoption recreated event table")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_export_checkpoint WHERE session_id=$1 AND destination='fixture-history' AND cursor=73`, session.ID); count != 1 {
		t.Fatal("adoption changed export checkpoint")
	}
}

func TestSamplerBaselineRejectsIncompletePredecessors(t *testing.T) {
	for _, mode := range []string{"unmarked", "before_rewrite", "partial_schema"} {
		t.Run(mode, func(t *testing.T) {
			store := newTestStore(t)
			postgres.Exec(t, store.DB(), `DELETE FROM central_sampler_goose_version WHERE version_id>0`)
			if mode != "unmarked" {
				version := 14
				if mode == "before_rewrite" {
					version = 13
				}
				postgres.Exec(t, store.DB(), `INSERT INTO central_sampler_goose_version(version_id,is_applied) VALUES($1,true)`, version)
			}
			if mode == "partial_schema" {
				postgres.Exec(t, store.DB(), `ALTER TABLE sampler_model_request DROP COLUMN source_context_id`)
			}
			if err := migrations.Up(t.Context(), store.DB()); err == nil {
				t.Fatal("accepted incomplete predecessor")
			}
		})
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
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=15 AND is_applied`); count != 1 {
		t.Fatal("baseline recorded more than once")
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM central_sampler_goose_version WHERE version_id=16 AND is_applied`); count != 1 {
		t.Fatal("provider attempt migration recorded more than once")
	}
}

func removePostV17SamplerMigrations(t *testing.T, db *sql.DB) {
	t.Helper()
	// Fixtures replay from before version 18. Undo later schema changes as well
	// so Goose sees a contiguous predecessor history.
	restoreLegacyPayloadSchema(t, db)
	postgres.Exec(t, db, `DROP INDEX sampler_intent_provider_command_idx`)
	postgres.Exec(t, db, `DROP INDEX sampler_process_blocking_cause_idx`)
	postgres.Exec(t, db, `DROP INDEX sampler_cell_live_conversation_idx`)
	removeBlockMetadata(t, db)
	removeSamplingRecoveryProjection(t, db)
	postgres.Exec(t, db, `ALTER TABLE sampler_command
		DROP CONSTRAINT sampler_command_admission_metadata_check,
		DROP COLUMN admission_origin_source_id,
		DROP COLUMN admission_event_at_seconds,
		DROP COLUMN admission_event_at_nanos`)
	postgres.Exec(t, db, `DROP TABLE sampler_event_block`)
	postgres.Exec(t, db, `DROP FUNCTION notify_sampler_turn() CASCADE`)
	postgres.Exec(t, db, `ALTER TABLE sampler_conversation DROP CONSTRAINT sampler_conversation_api_check,
		ADD CONSTRAINT sampler_conversation_api_check CHECK (api IN ('responses', 'anthropic_messages'));
		ALTER TABLE sampler_context DROP CONSTRAINT sampler_context_api_check,
		ADD CONSTRAINT sampler_context_api_check CHECK (api IN ('responses', 'anthropic_messages'))`)
	postgres.Exec(t, db, `ALTER TABLE sampler_session DROP CONSTRAINT sampler_session_owner_kind`)
	postgres.Exec(t, db, `ALTER TABLE sampler_session DROP COLUMN service_spiffe_id`)
	postgres.Exec(t, db, `DELETE FROM central_sampler_goose_version WHERE version_id>=18`)
}

// Restore the schema needed to replay migrations from before the raw payload cutovers.
func restoreLegacyPayloadSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	restoreLegacyPendingSchema(t, db)
	postgres.Exec(t, db, `
		ALTER TABLE sampler_conversation RENAME COLUMN environment_context TO environment_context_json;
		ALTER TABLE sampler_conversation ADD COLUMN environment_context jsonb;
		ALTER TABLE sampler_intent DROP CONSTRAINT sampler_intent_effect_input_check,
			ADD COLUMN request jsonb, ADD COLUMN result jsonb;
		ALTER TABLE sampler_interrupt ADD COLUMN result jsonb;
		UPDATE sampler_intent SET request=jsonb_build_object('kind',effect_kind),
			result=CASE WHEN result_json IS NOT NULL THEN '{"payload_in_json_column":true}'::jsonb END;
		UPDATE sampler_interrupt SET result=CASE WHEN result_json IS NOT NULL THEN '{"payload_in_json_column":true}'::jsonb END;
		ALTER TABLE sampler_intent ALTER COLUMN request SET NOT NULL
	`)
}

func restoreLegacyPendingSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	restoreLegacyContextControlSchema(t, db)
	postgres.Exec(t, db, `DROP TRIGGER sampler_mirror_pending_from_legacy ON sampler_conversation;
		DROP TRIGGER sampler_mirror_pending_to_legacy ON sampler_conversation;
		DROP FUNCTION sampler_mirror_pending_from_legacy();
		DROP FUNCTION sampler_mirror_pending_to_legacy();
		ALTER TABLE sampler_conversation DROP COLUMN pending_intent_id, DROP COLUMN pending_intent_kind`)
}

func restoreLegacyContextControlSchema(t *testing.T, db *sql.DB) {
	t.Helper()
	postgres.Exec(t, db, `ALTER TABLE sampler_conversation
		ALTER COLUMN transcript_control TYPE jsonb USING transcript_control::jsonb,
		ALTER COLUMN active_control TYPE jsonb USING active_control::jsonb`)
}

func removeBlockMetadata(t *testing.T, db *sql.DB) {
	t.Helper()
	postgres.Exec(t, db, `DROP TRIGGER set_block_metadata ON sampler_event_block`)
	postgres.Exec(t, db, `DROP FUNCTION sampler_event_block_set_metadata()`)
	postgres.Exec(t, db, `ALTER TABLE sampler_event_block DROP COLUMN block_format, DROP COLUMN uncompressed_bytes`)
}

func removeSamplingRecoveryProjection(t *testing.T, db *sql.DB) {
	t.Helper()
	postgres.Exec(t, db, `DROP TRIGGER sampler_event_invalidates_sampling_recovery_projection ON sampler_event`)
	postgres.Exec(t, db, `DROP FUNCTION sampler_invalidate_sampling_recovery_projection()`)
	postgres.Exec(t, db, `DROP TABLE sampler_intent_started_item, sampler_intent_source`)
	postgres.Exec(t, db, `ALTER TABLE sampler_intent
		DROP CONSTRAINT sampler_intent_dispatch_projection_check,
		DROP COLUMN dispatch_turn_id, DROP COLUMN dispatch_sequence`)
}
