package migrations

import (
	"bytes"
	"database/sql"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const gooseTable = "runner_gateway_dispatcher_goose_version"

func TestDispatchVersionUpgradePreservesRows(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 23); err != nil {
		t.Fatal("create pre-version schema:", err)
	}
	insertRetainedEvidence(t, db)
	const uid = "00000000-0000-0000-0000-000000000001"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO dispatch
		(command_id,session_id,sandbox_name,sandbox_uid,operation,command,state,created_at,updated_at,
		 actor_account_namespace,actor_account_name,actor_account_uid,
		 effective_caller_account_namespace,effective_caller_account_name,effective_caller_account_uid)
		VALUES ('test-version-retained-second-command','retained-session','deleted-environment',$1,
		 'submit_input',$2,'QUEUED_IN_DISPATCHER',now(),now(),
		 'test','owner','old-service-account-uid','test','owner','old-service-account-uid')`, uid, []byte{0x08, 0x03}); err != nil {
		t.Fatal("insert second pre-version dispatch:", err)
	}
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal("apply dispatch version migration:", err)
	}
	assertRetainedEvidence(t, db)
	rows, err := db.QueryContext(t.Context(), `SELECT command_id,version FROM dispatch
		WHERE command_id IN ('uncertain-command','test-version-retained-second-command') ORDER BY command_id`)
	if err != nil {
		t.Fatal(err)
	}
	versions := map[string]int64{}
	for rows.Next() {
		var commandID string
		var version int64
		if err := rows.Scan(&commandID, &version); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		versions[commandID] = version
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions["uncertain-command"] <= 0 || versions["test-version-retained-second-command"] <= 0 || versions["uncertain-command"] == versions["test-version-retained-second-command"] {
		t.Fatalf("backfilled dispatch versions = %v, want two positive distinct values", versions)
	}
	var tombstones int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM dispatch_tombstone").Scan(&tombstones); err != nil {
		t.Fatal(err)
	}
	if tombstones != 0 {
		t.Fatalf("backfill made %d tombstones from retained rows", tombstones)
	}
}

func TestPreviousImageStartupAndSQLWritesRemainCompatible(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	legacySchema := schema
	legacySchema.Files = migrationFilesThrough(t, 23)
	legacyProvider, err := legacySchema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacyProvider.Up(t.Context()); err != nil {
		t.Fatalf("previous image migrations could not start against the version 33 schema: %v", err)
	}
	insertRetainedEvidence(t, db)
	var beforeUpdate int64
	if err := db.QueryRowContext(t.Context(), "SELECT version FROM dispatch WHERE command_id='uncertain-command'").Scan(&beforeUpdate); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE dispatch SET state='FAILED' WHERE command_id='uncertain-command'"); err != nil {
		t.Fatal("previous image update omitted version column:", err)
	}
	var afterUpdate int64
	if err := db.QueryRowContext(t.Context(), "SELECT version FROM dispatch WHERE command_id='uncertain-command'").Scan(&afterUpdate); err != nil {
		t.Fatal(err)
	}
	if afterUpdate <= beforeUpdate {
		t.Fatalf("previous image update version = %d, prior = %d", afterUpdate, beforeUpdate)
	}
	// The old cleanup issues this statement even after a new replica retained
	// the Session. Its update above is visible and its delete must keep the body.
	for range 2 {
		if _, err := db.ExecContext(t.Context(), "DELETE FROM dispatch WHERE sandbox_uid='00000000-0000-0000-0000-000000000001'"); err != nil {
			t.Fatal("previous image cleanup:", err)
		}
	}
	var retainedVersion int64
	var command, admission []byte
	var state string
	if err := db.QueryRowContext(t.Context(), `SELECT command,admission,state,version FROM dispatch
		WHERE command_id='uncertain-command'`).Scan(&command, &admission, &state, &retainedVersion); err != nil {
		t.Fatal("read command after previous image cleanup:", err)
	}
	if !bytes.Equal(command, []byte{0x08, 0x01}) || !bytes.Equal(admission, []byte{0x08, 0x02}) || state != "FAILED" || retainedVersion != afterUpdate {
		t.Fatalf("previous image cleanup changed evidence: command=%x admission=%x state=%q version=%d (was %d)", command, admission, state, retainedVersion, afterUpdate)
	}
}

func migrationFilesThrough(t *testing.T, version int) fstest.MapFS {
	t.Helper()
	entries, err := fs.ReadDir(scripts, "dispatcher")
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, entry := range entries {
		if entry.Name() >= fmt.Sprintf("%05d_", version+1) {
			continue
		}
		name := path.Join("dispatcher", entry.Name())
		content, err := fs.ReadFile(scripts, name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: content, Mode: 0o644}
	}
	return files
}

func TestSessionLeaseUpgradePreservesEvidence(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 21); err != nil {
		t.Fatal(err)
	}
	insertRetainedEvidence(t, db)
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	assertRetainedEvidence(t, db)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO session_delivery_lease
		(session_id,holder,expires_at) VALUES ('test-unbound-session','00000000-0000-4000-8000-000000000022',clock_timestamp())`); err != nil {
		t.Fatal(err)
	}
}

func TestSessionWatchUpgradeBackfillsAndVersionsOldWriters(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 24); err != nil {
		t.Fatal(err)
	}
	insertRetainedEvidence(t, db)
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	assertRetainedEvidence(t, db)
	var backfilled, updated int64
	if err := db.QueryRowContext(t.Context(), "SELECT version FROM session WHERE session_id='retained-session'").Scan(&backfilled); err != nil {
		t.Fatal(err)
	}
	if backfilled <= 0 {
		t.Fatalf("backfill version = %d", backfilled)
	}
	// An old binary does not supply version; the trigger must still advance the watch.
	if err := db.QueryRowContext(t.Context(), "UPDATE session SET reason='test-old-writer' WHERE session_id='retained-session' RETURNING version").Scan(&updated); err != nil {
		t.Fatal(err)
	}
	if updated <= backfilled {
		t.Fatalf("old writer version %d did not advance %d", updated, backfilled)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), "UPDATE session SET reason='test-rolled-back' WHERE session_id='retained-session'"); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var committed int64
	if err := db.QueryRowContext(t.Context(), "SELECT version FROM session_watch_version WHERE singleton").Scan(&committed); err != nil {
		t.Fatal(err)
	}
	if committed != updated {
		t.Fatalf("rolled-back writer advanced counter: got %d want %d", committed, updated)
	}
}

func TestBaselineCreatesSchemaThroughWriterOverlap(t *testing.T) {
	db := openMigrationDatabase(t)
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	insertRetainedEvidence(t, db)
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal("repeat baseline:", err)
	}
	assertRetainedEvidence(t, db)
}

func TestCutoverRemovesPreIdentityAndUnattributedRows(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 17); err != nil {
		t.Fatal("create pre-cutover schema:", err)
	}
	const sandboxUID = "00000000-0000-0000-0000-000000000018"
	const executionIdentityUID = "00000000-0000-4000-8000-000000000018"
	insertSession := func(sessionID string, identityName, identityUID any, actorKind string) {
		t.Helper()
		var creatorAccountNamespace, creatorAccountName, creatorAccountUID any
		var effectiveAccountNamespace, effectiveAccountName, effectiveAccountUID any
		var creatorIdentityName, creatorIdentityUID any
		switch actorKind {
		case "service_account":
			creatorAccountNamespace, creatorAccountName, creatorAccountUID = "test", "actor", "actor-uid"
			effectiveAccountNamespace, effectiveAccountName, effectiveAccountUID = "test", "actor", "actor-uid"
		case "identity":
			creatorIdentityName, creatorIdentityUID = "creator", "creator-uid"
		case "none":
		default:
			t.Fatalf("unknown actor kind %q", actorKind)
		}
		_, err := db.ExecContext(t.Context(), `INSERT INTO session
			(session_id,sandbox_name,sandbox_uid,spec,state,created_at,updated_at,
			 creator_account_namespace,creator_account_name,creator_account_uid,
			 effective_caller_account_namespace,effective_caller_account_name,effective_caller_account_uid,
			 creator_identity_name,creator_identity_uid,execution_identity_name,execution_identity_uid)
			VALUES ($1,'test-sandbox',$2,$3,'WAITING',now(),now(),$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
			sessionID, sandboxUID, []byte{0x08, 0x01}, creatorAccountNamespace, creatorAccountName, creatorAccountUID,
			effectiveAccountNamespace, effectiveAccountName, effectiveAccountUID, creatorIdentityName, creatorIdentityUID,
			identityName, identityUID)
		if err != nil {
			t.Fatalf("insert Session %q: %v", sessionID, err)
		}
	}
	insertDispatch := func(commandID, sessionID, actorKind string) {
		t.Helper()
		var actorNamespace, actorName, actorUID, actorPodName, actorPodUID any
		var actorIdentityName, actorIdentityUID, actorIdentityPodName, actorIdentityPodUID any
		var delegatedIdentityName, delegatedIdentityUID any
		var delegatorNamespace, delegatorName, delegatorUID, delegatorPodName, delegatorPodUID any
		var delegatedActionRequestID, delegatedActionExecutionID any
		var effectiveNamespace, effectiveName, effectiveUID any
		var actionRequestID, actionExecutionID any
		var wakeCallerNamespace, wakeCallerName any
		switch actorKind {
		case "service_account":
			actorNamespace, actorName, actorUID = "test", "actor", "actor-uid"
		case "identity":
			actorIdentityName, actorIdentityUID = "actor", "actor-uid"
		case "identity_pod":
			actorIdentityName, actorIdentityUID = "pod-identity", "pod-identity-uid"
			actorIdentityPodName, actorIdentityPodUID = "pod-identity-pod", "pod-identity-pod-uid"
		case "pod":
			actorNamespace, actorName, actorUID = "test", "pod-actor", "pod-actor-uid"
			actorPodName, actorPodUID = "pod-actor-pod", "pod-actor-pod-uid"
		case "delegation":
			delegatedIdentityName, delegatedIdentityUID = "delegated", "delegated-uid"
			delegatorNamespace, delegatorName, delegatorUID = "test", "delegator", "delegator-uid"
			delegatorPodName, delegatorPodUID = "delegator-pod", "delegator-pod-uid"
			delegatedActionRequestID, delegatedActionExecutionID = "00000000-0000-4000-8000-000000000118", "00000000-0000-4000-8000-000000000218"
		case "effective_caller":
			effectiveNamespace, effectiveName, effectiveUID = "test", "effective", "effective-uid"
		case "action":
			actionRequestID, actionExecutionID = "00000000-0000-4000-8000-000000000318", "00000000-0000-4000-8000-000000000418"
		case "wake_caller":
			wakeCallerNamespace, wakeCallerName = "test", "wake-caller"
		case "none":
		default:
			t.Fatalf("unknown actor kind %q", actorKind)
		}
		columns := `command_id,session_id,sandbox_name,sandbox_uid,operation,command,state,created_at,updated_at,
			actor_account_namespace,actor_account_name,actor_account_uid,actor_pod_name,actor_pod_uid,
			actor_identity_name,actor_identity_uid,actor_identity_pod_name,actor_identity_pod_uid,
			delegated_identity_name,delegated_identity_uid,
			delegator_account_namespace,delegator_account_name,delegator_account_uid,delegator_pod_name,delegator_pod_uid,
			delegated_action_request_id,delegated_action_execution_id,
			effective_caller_account_namespace,effective_caller_account_name,effective_caller_account_uid,
			action_request_id,action_execution_id,wake_caller_namespace,wake_caller_name`
		args := []any{
			commandID, sessionID, sandboxUID,
			[]byte{0x08, 0x01},
			actorNamespace, actorName, actorUID, actorPodName, actorPodUID,
			actorIdentityName, actorIdentityUID, actorIdentityPodName, actorIdentityPodUID,
			delegatedIdentityName, delegatedIdentityUID,
			delegatorNamespace, delegatorName, delegatorUID, delegatorPodName, delegatorPodUID,
			delegatedActionRequestID, delegatedActionExecutionID,
			effectiveNamespace, effectiveName, effectiveUID, actionRequestID, actionExecutionID,
			wakeCallerNamespace, wakeCallerName,
		}
		values := []string{"$1", "$2", "'test-sandbox'", "$3", "'submit_input'", "$4", "'QUEUED'", "now()", "now()"}
		for i := 4; i < len(args); i++ {
			values = append(values, fmt.Sprintf("$%d", i+1))
		}
		query := `INSERT INTO dispatch (` + columns + `)
			VALUES (` + strings.Join(values, ",") + `)`
		_, err := db.ExecContext(t.Context(), query, args...)
		if err != nil {
			t.Fatalf("insert dispatch %q: %v", commandID, err)
		}
	}

	insertSession("pre-identity-session", nil, nil, "service_account")
	insertDispatch("pre-identity-command", "pre-identity-session", "service_account")
	insertSession("unattributed-session", "execution", executionIdentityUID, "none")
	insertDispatch("unattributed-session-command", "unattributed-session", "service_account")
	insertSession("current-session", "execution", executionIdentityUID, "service_account")
	insertDispatch("current-command", "current-session", "service_account")
	insertDispatch("unattributed-command", "current-session", "none")
	insertSession("identity-attributed-session", "execution", executionIdentityUID, "identity")
	insertDispatch("identity-attributed-command", "identity-attributed-session", "identity")
	insertSession("effective-caller-session", "execution", executionIdentityUID, "none")
	_, err = db.ExecContext(t.Context(), `UPDATE session
		SET effective_caller_account_namespace='test',effective_caller_account_name='effective',effective_caller_account_uid='effective-uid'
		WHERE session_id='effective-caller-session'`)
	if err != nil {
		t.Fatal("attribute effective-caller Session:", err)
	}
	insertDispatch("effective-caller-command", "effective-caller-session", "effective_caller")
	insertDispatch("standalone-identity-command", "missing-session", "identity")
	insertDispatch("standalone-identity-pod-command", "missing-session", "identity_pod")
	insertDispatch("standalone-pod-command", "missing-session", "pod")
	insertDispatch("standalone-delegation-command", "missing-session", "delegation")
	insertDispatch("standalone-effective-caller-command", "missing-session", "effective_caller")
	insertDispatch("standalone-action-command", "missing-session", "action")
	insertDispatch("standalone-wake-caller-command", "missing-session", "wake_caller")

	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal("apply cutover migration:", err)
	}

	for _, query := range []string{
		`SELECT count(*) FROM session WHERE session_id IN ('pre-identity-session','unattributed-session')`,
		`SELECT count(*) FROM dispatch WHERE command_id IN ('pre-identity-command','unattributed-session-command','unattributed-command')`,
	} {
		var count int
		if err := db.QueryRowContext(t.Context(), query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("cutover retained %d rows for %s", count, query)
		}
	}
	for _, query := range []string{
		`SELECT count(*) FROM session WHERE session_id IN ('current-session','identity-attributed-session','effective-caller-session')`,
		`SELECT count(*) FROM dispatch WHERE command_id IN ('current-command','identity-attributed-command','effective-caller-command')`,
	} {
		var count int
		if err := db.QueryRowContext(t.Context(), query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 3 {
			t.Fatalf("cutover lost attributed evidence: count=%d for %s", count, query)
		}
	}
	var standaloneCount int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM dispatch WHERE command_id LIKE 'standalone-%-command'`).Scan(&standaloneCount); err != nil {
		t.Fatal(err)
	}
	if standaloneCount != 7 {
		t.Fatalf("cutover lost standalone attributed dispatch evidence: count=%d, want 7", standaloneCount)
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
	if err == nil || !strings.Contains(err.Error(), "previous image") {
		t.Fatalf("history-less schema error = %v", err)
	}
}

func insertRetainedEvidence(t *testing.T, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	const uid = "00000000-0000-0000-0000-000000000001"
	_, err := db.ExecContext(ctx, `INSERT INTO session
	    (session_id,sandbox_name,sandbox_uid,spec,state,reason,created_at,updated_at,
	     creator_account_namespace,creator_account_name,creator_account_uid,
	     effective_caller_account_namespace,effective_caller_account_name,effective_caller_account_uid,
	     execution_identity_name,execution_identity_uid,environment_deleted_at)
	    VALUES ('retained-session','deleted-environment',$1,$2,'UNKNOWN','effect_unconfirmed',now(),now(),
	     'test','owner','old-service-account-uid','test','owner','old-service-account-uid',
	     'retained-identity','00000000-0000-4000-8000-000000000001',now())`, uid, []byte{0x08, 0x01})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO dispatch
	    (command_id,session_id,sandbox_name,sandbox_uid,operation,command,state,reason,admission,delivery_attempted,created_at,updated_at,
	     actor_account_namespace,actor_account_name,actor_account_uid,
	     effective_caller_account_namespace,effective_caller_account_name,effective_caller_account_uid)
	    VALUES ('uncertain-command','retained-session','deleted-environment',$1,'submit_input',$2,'UNKNOWN','effect_unconfirmed',$3,true,now(),now(),
	     'test','owner','old-service-account-uid','test','owner','old-service-account-uid')`,
		uid, []byte{0x08, 0x01}, []byte{0x08, 0x02})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO deleted_sandbox (sandbox_uid) VALUES ($1)`, uid)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO wake_attempt
        (caller_namespace,caller_name,caller_uid,sandbox_uid,wake_generation,attempted_at)
        VALUES ('test','caller','caller-uid',$1,1,now())`, uid)
	if err != nil {
		t.Fatal(err)
	}
}

func assertRetainedEvidence(t *testing.T, db *sql.DB) {
	t.Helper()
	var spec, command, admission []byte
	var ownerUID, identityName, reason string
	var deletedAt sql.NullTime
	if err := db.QueryRowContext(t.Context(), `SELECT spec,creator_account_uid,execution_identity_name,environment_deleted_at FROM session WHERE session_id='retained-session'`).Scan(&spec, &ownerUID, &identityName, &deletedAt); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(spec, []byte{0x08, 0x01}) || ownerUID != "old-service-account-uid" || identityName != "retained-identity" || !deletedAt.Valid {
		t.Fatalf("Session evidence changed: spec=%x owner=%q identity=%q deletion=%v", spec, ownerUID, identityName, deletedAt)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT command,admission,reason FROM dispatch WHERE command_id='uncertain-command'`).Scan(&command, &admission, &reason); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(command, []byte{0x08, 0x01}) || !bytes.Equal(admission, []byte{0x08, 0x02}) || reason != "effect_unconfirmed" {
		t.Fatalf("receipt evidence changed: command=%x admission=%x reason=%q", command, admission, reason)
	}
	for _, query := range []string{
		`SELECT count(*) FROM deleted_sandbox WHERE sandbox_uid='00000000-0000-0000-0000-000000000001'`,
		`SELECT count(*) FROM wake_attempt WHERE caller_uid='caller-uid'`,
	} {
		var count int
		if err := db.QueryRowContext(t.Context(), query).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("retained UID fence count=%d for %s", count, query)
		}
	}
}

func openMigrationDatabase(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

func TestSessionActivityUpgradeDoesNotRewriteRows(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 25); err != nil {
		t.Fatal(err)
	}
	insertRetainedEvidence(t, db)
	var before, after int64
	if err := db.QueryRowContext(t.Context(), "SELECT version FROM session WHERE session_id='retained-session'").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	assertRetainedEvidence(t, db)
	var activity []byte
	var epoch sql.NullString
	if err := db.QueryRowContext(t.Context(), "SELECT version,activity,activity_epoch FROM session WHERE session_id='retained-session'").Scan(&after, &activity, &epoch); err != nil {
		t.Fatal(err)
	}
	if before != after || activity != nil || epoch.Valid {
		t.Fatalf("activity migration rewrote row: versions %d/%d, activity=%x, epoch=%v", before, after, activity, epoch)
	}
}

func TestSamplerActivityUpgradePreservesHostedLeaseAndOldWrites(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 27); err != nil {
		t.Fatal(err)
	}
	const uid = "00000000-0000-4000-8000-000000000028"
	const epoch = "00000000-0000-4000-8000-000000000029"
	if _, err := db.ExecContext(t.Context(), `INSERT INTO sandbox_activity_watch (sandbox_uid,stream_epoch) VALUES ($1,$2)`, uid, epoch); err != nil {
		t.Fatal(err)
	}
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	var retained string
	if err := db.QueryRowContext(t.Context(), `SELECT stream_epoch::text FROM sandbox_activity_watch WHERE sandbox_uid=$1`, uid).Scan(&retained); err != nil || retained != epoch {
		t.Fatalf("retained epoch=%q err=%v", retained, err)
	}
	// The previous image must still be able to insert/acquire hosted keys after the migration.
	if _, err := db.ExecContext(t.Context(), `INSERT INTO sandbox_activity_watch (sandbox_uid) VALUES ($1) ON CONFLICT DO NOTHING`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO sandbox_activity_watch (sandbox_uid) VALUES ('00000000-0000-4000-8000-000000000030') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO sandbox_activity_watch (central_sampler) VALUES (true) ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	var hosted, sampler int
	if err := db.QueryRowContext(t.Context(), `SELECT count(sandbox_uid), count(central_sampler) FROM sandbox_activity_watch`).Scan(&hosted, &sampler); err != nil || hosted != 2 || sampler != 1 {
		t.Fatalf("hosted=%d sampler=%d err=%v", hosted, sampler, err)
	}
	legacy := schema
	legacy.Files = migrationFilesThrough(t, 27)
	old, err := legacy.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Up(t.Context()); err != nil {
		t.Fatalf("previous image startup: %v", err)
	}
}

func TestInterruptedReceiptIndexBuildResumes(t *testing.T) {
	db := openMigrationDatabase(t)
	ctx := t.Context()
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 29); err != nil {
		t.Fatal(err)
	}
	insertRetainedEvidence(t, db)
	// A concurrent build creates its catalog entry before scanning the existing rows.
	// Force an error in its scan to leave the same invalid artifact as an interrupted build.
	if _, err := db.ExecContext(ctx, "CREATE INDEX CONCURRENTLY ix_dispatch_active_session_position ON dispatch ((1/(length(command_id)-length(command_id))))"); err == nil {
		t.Fatal("expected concurrent index build to fail")
	}
	var valid bool
	if err := db.QueryRowContext(ctx, "SELECT indisvalid FROM pg_index WHERE indexrelid='ix_dispatch_active_session_position'::regclass").Scan(&valid); err != nil || valid {
		t.Fatalf("interrupted index validity = %v, %v", valid, err)
	}
	// This build had already completed before the interruption.
	if _, err := db.ExecContext(ctx, "CREATE INDEX CONCURRENTLY ix_dispatch_session_position ON dispatch (session_id, position)"); err != nil {
		t.Fatal(err)
	}
	var previousOID, currentOID int64
	const completedOID = "SELECT 'ix_dispatch_session_position'::regclass::oid"
	if err := db.QueryRowContext(ctx, completedOID).Scan(&previousOID); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, completedOID).Scan(&currentOID); err != nil || currentOID != previousOID {
		t.Fatalf("completed index OID = %d, want %d: %v", currentOID, previousOID, err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_index WHERE indisvalid AND indexrelid IN (
		'ix_dispatch_session_position'::regclass, 'ix_dispatch_active_session_position'::regclass,
		'ix_dispatch_recent_session_state_version'::regclass, 'ix_dispatch_tombstone_session_state_version'::regclass)`).Scan(&count); err != nil || count != 4 {
		t.Fatalf("valid receipt indexes = %d, want 4: %v", count, err)
	}
	assertRetainedEvidence(t, db)
}

func TestSessionMailboxBackfillCoversEverySession(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 25); err != nil {
		t.Fatal(err)
	}
	insertRetainedEvidence(t, db)
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 36); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 38); err != nil {
		t.Fatal(err)
	}
	var missing int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM session s
		WHERE NOT EXISTS (SELECT 1 FROM session_mailbox m WHERE m.session_id=s.session_id)`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 0 {
		t.Fatalf("%d Sessions have no mailbox after backfill", missing)
	}
}

func TestSessionAdmissionUpgradeLeavesExistingSessionsOpen(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 25); err != nil {
		t.Fatal(err)
	}
	insertRetainedEvidence(t, db)
	if err := upWithEnumBackfill(t, db); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 39); err != nil {
		t.Fatal(err)
	}
	var closed int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM session WHERE closed_at IS NOT NULL").Scan(&closed); err != nil {
		t.Fatal(err)
	}
	if closed != 0 {
		t.Fatalf("%d Sessions were closed by the upgrade", closed)
	}
}

func TestHistoricalThreadMigrationReservesExistingSessionsAndFencesOldWriters(t *testing.T) {
	db := openMigrationDatabase(t)
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 40); err != nil {
		t.Fatal(err)
	}
	const retained = "00000000-0000-4000-8000-000000000001"
	const historical = "00000000-0000-4000-8000-000000000002"
	const insertSession = `INSERT INTO session
		(session_id,sandbox_name,sandbox_uid,spec,state_value,execution_identity_name,execution_identity_uid,created_at,updated_at)
		VALUES ($1,'test-sandbox','00000000-0000-4000-8000-000000000003', '',1,'test-identity','00000000-0000-4000-8000-000000000004',now(),now())`
	const insertHistorical = "INSERT INTO historical_thread (session_id, archived) VALUES ($1, true)"
	postgres.Exec(t, db, insertSession, retained)
	if _, err := provider.UpTo(t.Context(), 41); err != nil {
		t.Fatal(err)
	}
	postgres.RejectWrite(t, db, insertHistorical, retained)
	postgres.Exec(t, db, insertHistorical, historical)
	postgres.RejectWrite(t, db, insertSession, historical)
	postgres.Exec(t, db, "UPDATE historical_thread SET archived=false WHERE session_id=$1", historical)
	postgres.RejectWrite(t, db, insertSession, historical)
}
