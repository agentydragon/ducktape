package migrations

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

const gooseTable = "runner_gateway_dispatcher_goose_version"

func TestStagingUpgrade(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 42)
	postgres.Exec(t, db, `ALTER TABLE mailbox_entry DROP COLUMN sender_sandbox_uid;
 UPDATE historical_thread_watch_version SET version=97;
 DELETE FROM runner_gateway_dispatcher_goose_version WHERE version_id=42;
 INSERT INTO runner_gateway_dispatcher_goose_version(version_id,is_applied) SELECT generate_series(14,41),true`)
	for range 2 {
		if err := Up(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM mailbox_entry WHERE sender_sandbox_uid IS NOT NULL`) != 0 {
		t.Fatal("unexpected senders")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM historical_thread_watch_version WHERE version=97`) != 1 {
		t.Fatal("watch watermark changed")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM runner_gateway_dispatcher_goose_version WHERE version_id>0 AND is_applied`) != 43 {
		t.Fatal("unexpected history")
	}
}

func TestBaselineRejectsUnknownObjectsInFreshDatabase(t *testing.T) {
	db := openMigrationDatabase(t)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE unrecognized_data (value text); INSERT INTO unrecognized_data VALUES ('keep')`); err != nil {
		t.Fatal(err)
	}
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("baseline accepted an unrecognized database")
	}
	var value string
	if err := db.QueryRowContext(t.Context(), `SELECT value FROM unrecognized_data`).Scan(&value); err != nil || value != "keep" {
		t.Fatalf("unrecognized data changed: %q, %v", value, err)
	}
}

func TestBaselineRejectsSchemaWithoutHistory(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "DELETE FROM "+gooseTable+" WHERE version_id>=14"); err != nil {
		t.Fatal(err)
	}
	err := Up(t.Context(), db)
	if err == nil || !strings.Contains(err.Error(), "empty database") {
		t.Fatalf("history-less schema error = %v", err)
	}
}

func openMigrationDatabase(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

// The previous store supplied only service_attribution for service callers.
const (
	legacyDispatch = `INSERT INTO dispatch
		(command_id, session_id, sandbox_name, sandbox_uid, command, created_at, updated_at, operation_value, state_value, service_attribution)
		SELECT 'command-' || n, 'target', 'sandbox', gen_random_uuid(), '', now(), now(), 1, 1, $1::jsonb
		FROM generate_series($2::int, $3::int) n`
	legacySession = `INSERT INTO session
		(session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value, service_attribution)
		SELECT 'session-' || n, 'sandbox', gen_random_uuid(), '', now(), now(), 1, $1::jsonb
		FROM generate_series($2::int, $3::int) n`
	delegatedProof = `{"actor_spiffe_id":"spiffe://agentplane/actions",
		"identity":{"name":"recorded","uid":"00000000-0000-4000-8000-000000000001"},
		"action":{"RequestID":"00000000-0000-4000-8000-000000000002","ExecutionID":"00000000-0000-4000-8000-000000000003"}}`
)

func TestServiceProofUpgradeAndRollback(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 42)
	for _, insert := range []string{legacyDispatch, legacySession} {
		postgres.Exec(t, db, insert, delegatedProof, 1, 501)
	}
	migratetest.UpTo(t, db, schema, 43)
	// The previous writer can update state while its proof awaits backfill.
	postgres.Exec(t, db, "UPDATE dispatch SET reason='delivery' WHERE command_id='command-1'")
	migratetest.UpTo(t, db, schema, 44)
	if err := migratetest.Through(t, schema, 44).Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if err := migratetest.Through(t, schema, 42).Up(t.Context(), db); err != nil {
		t.Fatalf("previous binary startup: %v", err)
	}
	if postgres.Count(t, db, "SELECT last_value FROM dispatch_version_seq") != 502 ||
		postgres.Count(t, db, "SELECT version FROM session_watch_version") != 501 {
		t.Fatal("backfill published spurious watch changes")
	}
	for _, table := range []string{"dispatch", "session"} {
		if n := postgres.Count(t, db, "SELECT count(*) FROM "+table+` WHERE service_attribution=$1::jsonb
			AND service_spiffe_id='spiffe://agentplane/actions' AND delegated_identity_name='recorded'
			AND delegated_identity_uid='00000000-0000-4000-8000-000000000001'
			AND action_request_id='00000000-0000-4000-8000-000000000002'
			AND action_execution_id='00000000-0000-4000-8000-000000000003'`, delegatedProof); n != 501 {
			t.Fatalf("%s: %d complete proofs after upgrade", table, n)
		}
	}
	// Exercise rollback writers after the upgrade, with the watch triggers back on.
	for _, insert := range []string{legacyDispatch, legacySession} {
		postgres.Exec(t, db, insert, `{"actor_spiffe_id":"spiffe://agentplane/app"}`, 502, 502)
	}
	for _, table := range []string{"dispatch", "session"} {
		if n := postgres.Count(t, db, "SELECT count(*) FROM "+table+` WHERE service_spiffe_id='spiffe://agentplane/app'
			AND delegated_identity_name IS NULL AND version > 501`); n != 1 {
			t.Fatalf("%s: missing direct proof or watch version from previous writer", table)
		}
	}
}

func TestInvalidHistoricalServiceProofRollsBackSchema(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 42)
	postgres.Exec(t, db, legacyDispatch, strings.Replace(delegatedProof, "00000000-0000-4000-8000-000000000001", "bad-uid", 1), 1, 1)
	postgres.Exec(t, db, legacySession, `{"actor_spiffe_id":"spiffe://agentplane/actions","identity":{"name":"partial"}}`, 1, 2)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "dispatch=1, session=2") || strings.Contains(err.Error(), "bad-uid") {
		t.Fatalf("expected counts without proof contents, got %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name IN ('dispatch','session') AND column_name='service_spiffe_id'`) != 0 {
		t.Fatal("failed upgrade changed the old schema")
	}
}

func TestServiceProofConstraints(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 44)
	postgres.Exec(t, db, legacyDispatch, nil, 1, 1)
	postgres.Exec(t, db, legacySession, nil, 1, 1)
	for table, workload := range map[string]string{"dispatch": "actor", "session": "creator"} {
		for _, fields := range []string{
			"service_spiffe_id=''",
			"service_spiffe_id='spiffe://agentplane/actions', delegated_identity_name='caller'",
			"delegated_identity_name='caller', delegated_identity_uid=gen_random_uuid(), action_request_id=gen_random_uuid(), action_execution_id=gen_random_uuid()",
			"service_spiffe_id='spiffe://agentplane/actions', delegated_identity_name='', delegated_identity_uid=gen_random_uuid(), action_request_id=gen_random_uuid(), action_execution_id=gen_random_uuid()",
			"service_spiffe_id='spiffe://agentplane/app', " + workload + "_identity_name='caller', " + workload + "_identity_uid='uid'",
			"service_spiffe_id='spiffe://agentplane/app', " + workload + "_identity_pod_name='pod', " + workload + "_identity_pod_uid='uid'",
			`service_spiffe_id='spiffe://agentplane/app', service_attribution='{"actor_spiffe_id":"spiffe://agentplane/actions"}'`,
			`service_attribution='{"actor_spiffe_id":"spiffe://agentplane/actions","action":{}}'`,
		} {
			postgres.RejectWrite(t, db, "UPDATE "+table+" SET "+fields)
		}
	}
}

func TestDropServiceAttributionUpgradePreservesTypedProofsAndWatchVersions(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 44)
	postgres.Exec(t, db, legacyDispatch, delegatedProof, 1, 1)
	postgres.Exec(t, db, legacySession, delegatedProof, 1, 1)
	sessionUID := "00000000-0000-4000-8000-000000000005"
	specBytes, err := proto.Marshal(&sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{
		Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{
			Environment: &sessionpb.ExactEnvironment{Name: "sandbox", Uid: sessionUID},
			Harness:     sessionpb.Harness_HARNESS_CODEX,
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `UPDATE session SET sandbox_uid=$1,spec=$2,execution_identity_name='execution',
		execution_identity_uid='00000000-0000-4000-8000-000000000004' WHERE session_id='session-1'`, sessionUID, specBytes)

	// Version 44's startup migrations and typed readers still work before the drop.
	if err := migratetest.Through(t, schema, 44).Up(t.Context(), db); err != nil {
		t.Fatalf("version 44 startup before upgrade: %v", err)
	}
	readProofs := func(stage string) {
		t.Helper()
		dispatch, err := store.NewStore(db, 3).GetDispatch(t.Context(), "command-1")
		if err != nil {
			t.Fatalf("%s dispatch read: %v", stage, err)
		}
		session, err := store.NewStore(db, 3).GetSession(t.Context(), "session-1")
		if err != nil {
			t.Fatalf("%s Session read: %v", stage, err)
		}
		for name, attribution := range map[string]store.Attribution{
			"dispatch": dispatch.Attribution,
			"session":  session.Attribution,
		} {
			proof, ok := attribution.(*store.ServiceAttribution)
			if !ok || proof.ActorSPIFFEID != "spiffe://agentplane/actions" ||
				proof.Identity == nil || proof.Identity.GetName() != "recorded" ||
				proof.Identity.GetUid() != "00000000-0000-4000-8000-000000000001" ||
				proof.Action == nil || proof.Action.RequestID != "00000000-0000-4000-8000-000000000002" ||
				proof.Action.ExecutionID != "00000000-0000-4000-8000-000000000003" {
				t.Fatalf("%s %s typed proof = %#v", stage, name, attribution)
			}
		}
	}
	// Today's Session reader also needs the placement table introduced after v44.
	if postgres.Count(t, db, `SELECT count(*) FROM session WHERE service_spiffe_id='spiffe://agentplane/actions'
		AND delegated_identity_name='recorded' AND delegated_identity_uid='00000000-0000-4000-8000-000000000001'
		AND action_request_id='00000000-0000-4000-8000-000000000002' AND action_execution_id='00000000-0000-4000-8000-000000000003'`) != 1 {
		t.Fatal("version 44 lost the typed Session proof")
	}
	dispatchVersion := postgres.Count(t, db, "SELECT last_value FROM dispatch_version_seq")
	sessionVersion := postgres.Count(t, db, "SELECT version FROM session_watch_version")

	if err := Up(t.Context(), db); err != nil {
		t.Fatalf("upgrade to version 45: %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name IN ('dispatch','session')
		AND column_name='service_attribution'`) != 0 {
		t.Fatal("version 45 retained a legacy proof column")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_constraint
		WHERE conrelid IN ('dispatch'::regclass,'session'::regclass)
		AND conname IN ('ck_dispatch_service_proof','ck_session_service_proof')
		AND contype='c' AND convalidated`) != 2 {
		t.Fatal("version 45 did not retain validated typed proof constraints")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_trigger
		WHERE tgname IN ('dispatch_service_proof','session_service_proof') AND NOT tgisinternal`) != 0 {
		t.Fatal("version 45 retained a compatibility trigger")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM pg_proc
		WHERE proname IN ('dispatcher_sync_service_proof','dispatcher_legacy_proof')`) != 0 {
		t.Fatal("version 45 retained a compatibility function")
	}
	if got := postgres.Count(t, db, "SELECT last_value FROM dispatch_version_seq"); got != dispatchVersion {
		t.Fatalf("dispatch watch sequence advanced during schema-only migration: %d -> %d", dispatchVersion, got)
	}
	if got := postgres.Count(t, db, "SELECT version FROM session_watch_version"); got != sessionVersion {
		t.Fatalf("Session watch version changed during schema-only migration: %d -> %d", sessionVersion, got)
	}

	// The last supported rollback image knows only migrations through 44. It must
	// start on the version 45 schema and read the typed proof without JSON columns.
	if err := migratetest.Through(t, schema, 44).Up(t.Context(), db); err != nil {
		t.Fatalf("version 44 startup after upgrade: %v", err)
	}
	readProofs("current schema")
}

func TestDropServiceAttributionPreflightRejectsDivergentProof(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 44)
	postgres.Exec(t, db, legacyDispatch, delegatedProof, 1, 1)
	postgres.Exec(t, db, `ALTER TABLE dispatch DROP CONSTRAINT ck_dispatch_legacy_proof;
		UPDATE dispatch SET service_attribution='{"actor_spiffe_id":"spiffe://agentplane/app"}'
		WHERE command_id='command-1'`)

	err := Up(t.Context(), db)
	if err == nil || !strings.Contains(err.Error(), "dispatch missing=0, divergent=1; session missing=0, divergent=0") {
		t.Fatalf("expected a count-only preflight rejection, got %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema=current_schema() AND table_name='dispatch' AND column_name='service_attribution'`) != 1 {
		t.Fatal("failed preflight dropped the legacy column")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM "+gooseTable+" WHERE version_id=45 AND is_applied") != 0 {
		t.Fatal("failed preflight recorded migration 45")
	}
}

func TestMailboxContentUpgrade(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 45)
	postgres.Exec(t, db, `
		INSERT INTO session (session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value)
		VALUES ('recipient', 'sandbox', gen_random_uuid(), '', now(), now(), 1);
		INSERT INTO session_mailbox (session_id, last_cursor, covered, acknowledged) VALUES ('recipient', 2, 2, 1);
		INSERT INTO mailbox_entry (session_id, cursor, kind, provider, source_event_key, subscription_ids, payload)
		VALUES ('recipient', 1, 1, 'github', 'key', '{a}', decode('00ff', 'hex'));
		INSERT INTO mailbox_entry (session_id, cursor, kind, message_id, sender_identity_name,
			sender_identity_uid, sender_sandbox, sender_sandbox_uid, idempotency_key, body, from_session)
		VALUES ('recipient', 2, 2, gen_random_uuid(), 'name', 'uid', 'box', 'box-uid', 'token', 'hello', 'source');
		CREATE TABLE original_entries AS SELECT * FROM mailbox_entry`)
	migratetest.UpTo(t, db, schema, 46)
	if err := migratetest.Through(t, schema, 45).Up(t.Context(), db); err != nil {
		t.Fatalf("previous binary startup: %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM (SELECT * FROM original_entries EXCEPT SELECT * FROM mailbox_entry) lost`) != 0 ||
		postgres.Count(t, db, "SELECT count(*) FROM mailbox_content") != 2 ||
		postgres.Count(t, db, "SELECT count(*) FROM session_mailbox WHERE last_cursor=2 AND covered=2 AND acknowledged=1") != 1 {
		t.Fatal("mailbox entries or progress changed during migration")
	}
	postgres.Exec(t, db, `UPDATE mailbox_entry SET subscription_ids='{a,b}' WHERE session_id='recipient' AND cursor=1;
		INSERT INTO mailbox_entry (session_id, cursor, kind, provider, source_event_key, subscription_ids, payload)
		VALUES ('recipient', 3, 1, 'github', 'next', '{}', '')`)
	if postgres.Count(t, db, "SELECT count(*) FROM mailbox_entry WHERE subscription_ids='{a,b}' OR payload=''") != 2 {
		t.Fatal("previous writer could not merge subscriptions or append an empty payload")
	}
	postgres.Exec(t, db, "DELETE FROM session WHERE session_id='recipient'")
	if postgres.Count(t, db, "SELECT count(*) FROM mailbox_content") != 0 {
		t.Fatal("session deletion left mailbox content behind")
	}
}

// The first recipient disappears while a new delivery is still uncommitted.
// Cleanup must wait and then see the new reference in a fresh snapshot.
func TestMailboxRetentionDuringAppend(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `
		INSERT INTO session (session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value)
		SELECT id, 'sandbox', gen_random_uuid(), '', now(), now(), 1 FROM (VALUES ('old'), ('new')) s(id);
		INSERT INTO session_mailbox (session_id) SELECT session_id FROM session`)
	const appendEvent = `INSERT INTO mailbox_entry (session_id, cursor, kind, provider, source_event_key, subscription_ids, payload)
		VALUES ($1, 1, 1, 'github', 'shared', '{}', 'original')`
	postgres.Exec(t, db, appendEvent, "old")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	writer, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(ctx, appendEvent, "new"); err != nil {
		t.Fatal(err)
	}
	cleaner, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cleaner.Close()
	blocker := postgres.BackendPID(t, ctx, writer)
	waiter := postgres.BackendPID(t, ctx, cleaner)
	done := make(chan error, 1)
	go func() {
		_, err := cleaner.ExecContext(ctx, "DELETE FROM session WHERE session_id='old'")
		done <- err
	}()
	postgres.WaitForBlocker(t, ctx, db, waiter, blocker)
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM mailbox_entry WHERE session_id='new' AND payload='original'") != 1 {
		t.Fatal("retention lost the concurrent delivery")
	}
}

func TestPlacementUpgradePreservesExactHosts(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 49)
	const insert = `INSERT INTO session(session_id,sandbox_name,sandbox_uid,spec,state_value,created_at,updated_at)
		VALUES ($1,'reused',$2,'',1,now(),now())`
	postgres.Exec(t, db, insert, "before", "00000000-0000-4000-8000-000000000001")
	postgres.Exec(t, db, "UPDATE session SET environment_deleted_at=now() WHERE session_id='before'")
	version := postgres.Count(t, db, "SELECT version FROM session_watch_version")
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT version FROM session_watch_version") != version {
		t.Fatal("backfill changed Session watch watermark")
	}
	postgres.Exec(t, db, insert, "after", "00000000-0000-4000-8000-000000000002")
	if postgres.Count(t, db, `SELECT count(*) FROM session JOIN session_placement USING (session_id)
		WHERE environment_uid=sandbox_uid AND environment_name=sandbox_name AND generation=1`) != 2 {
		t.Fatal("missing or redirected placement")
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE session_placement SET environment_uid=NULL"); err == nil {
		t.Fatal("accepted partial attachment")
	}
	postgres.Exec(t, db, "DELETE FROM session WHERE session_id='before'")
	if postgres.Count(t, db, "SELECT count(*) FROM session_placement") != 1 {
		t.Fatal("unexpected placement lifetime")
	}
}

func TestActionAssignmentHandoff(t *testing.T) {
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 55)
	postgres.Exec(t, db, `INSERT INTO session(session_id,sandbox_name,sandbox_uid,spec,state_value,created_at,updated_at)
 VALUES ('handoff','env','00000000-0000-4000-8000-000000000001','',1,now(),now());
 INSERT INTO session_mailbox(session_id) VALUES ('handoff');
 INSERT INTO mailbox_subscription(subscription_id,session_id,provider,provider_spiffe_id,source_spec,expires_at)
 VALUES ('00000000-0000-4000-8000-000000000002','handoff','actions','spiffe://agentplane/notifications','spec',now()+interval '1 hour'),
 ('00000000-0000-4000-8000-000000000003','handoff','github','spiffe://agentplane/notifications','spec',now()+interval '1 hour')`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM mailbox_subscription WHERE
 (subscription_id='00000000-0000-4000-8000-000000000002' AND provider='actions' AND provider_spiffe_id='spiffe://agentplane/actions') OR
 (subscription_id='00000000-0000-4000-8000-000000000003' AND provider='github' AND provider_spiffe_id='spiffe://agentplane/notifications')`) != 2 {
		t.Fatal("handoff lost or misrouted a subscription")
	}
}
