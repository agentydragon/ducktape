package migrations

import (
	"database/sql"
	"strings"
	"testing"
	"testing/fstest"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

const gooseTable = "runner_gateway_dispatcher_goose_version"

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
	if err == nil || !strings.Contains(err.Error(), "unrecognized objects") {
		t.Fatalf("history-less schema error = %v", err)
	}
}

func openMigrationDatabase(t *testing.T) *sql.DB {
	t.Helper()
	return postgres.Open(t, integrationDatabase.Clone(t))
}

func TestIndexRetainedContinuations(t *testing.T) {
	ctx := t.Context()
	db := openMigrationDatabase(t)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE public.session(session_id text PRIMARY KEY,native_continuation bytea)`); err != nil {
		t.Fatal(err)
	}
	const id = "00000000-0000-4000-8000-000000000123"
	raw, err := proto.Marshal(&harnesshostpb.NativeContinuation{HarnessStoreUid: id, NativeSessionId: "private"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.session SELECT n::text,$1 FROM generate_series(1,257) n`, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO public.session VALUES ('central',NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := indexHarnessStores(ctx, tx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM public.session WHERE (harness_store_uid=$1 AND native_continuation=$2) OR (session_id='central' AND harness_store_uid IS NULL)`, id, raw).Scan(&n); err != nil || n != 258 {
		t.Fatalf("rows=%d: %v", n, err)
	}
}

func TestRequireIndexedContinuations(t *testing.T) {
	ctx := t.Context()
	db := openMigrationDatabase(t)
	beforeRetirement := schema
	beforeRetirement.GoMigrations = beforeRetirement.GoMigrations[:3] // Through 63.
	previous := schema
	previous.GoMigrations = previous.GoMigrations[:1] // Dispatcher migrations through 57.
	// Limit the SQL migrations too: later files would skip the Go migration
	// under test and make the synthetic previous version newer than 58.
	const baseline = "00056_baseline.sql"
	data, err := scripts.ReadFile(baseline)
	if err != nil {
		t.Fatal(err)
	}
	previous.Files = fstest.MapFS{baseline: &fstest.MapFile{Data: data}}
	if err := previous.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO public.session
 (session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value)
 SELECT id, 'sandbox', gen_random_uuid(), '', now(), now(), 1
 FROM unnest(ARRAY['legacy', 'candidate', 'unpinned']) id`); err != nil {
		t.Fatal(err)
	}
	const uid = "00000000-0000-4000-8000-000000000123"
	raw, err := proto.Marshal(&harnesshostpb.NativeContinuation{HarnessStoreUid: uid})
	if err != nil {
		t.Fatal(err)
	}
	legacyWrite := `UPDATE public.session SET native_continuation=$1 WHERE session_id='legacy'`
	if _, err := db.ExecContext(ctx, legacyWrite, raw); err != nil {
		t.Fatal(err)
	}
	write := `UPDATE public.session SET native_continuation=$1, harness_store_uid=$2 WHERE session_id='candidate'`
	for _, candidate := range []struct {
		raw  any
		uid  any
		want string
	}{
		{[]byte{0xff}, nil, "decode continuation for Session candidate"},
		{nil, uid, "session_continuation_is_indexed"},
		{raw, "00000000-0000-0000-0000-000000000000", "session_continuation_is_indexed"},
	} {
		if _, err := db.ExecContext(ctx, write, candidate.raw, candidate.uid); err != nil {
			t.Fatal(err)
		}
		if err := beforeRetirement.Up(ctx, db); err == nil || !strings.Contains(err.Error(), candidate.want) {
			t.Fatalf("invalid pin migration error = %v, want %q", err, candidate.want)
		}
		if n := postgres.Count(t, db, `SELECT count(*) FROM public.session WHERE session_id='legacy' AND harness_store_uid IS NULL`); n != 1 {
			t.Fatal("failed migration committed a repair")
		}
	}
	if _, err := db.ExecContext(ctx, write, raw, uid); err != nil {
		t.Fatal(err)
	}
	if err := beforeRetirement.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM public.session WHERE (session_id='legacy' AND native_continuation=$1 AND harness_store_uid=$2)
 OR (session_id='unpinned' AND native_continuation IS NULL AND harness_store_uid IS NULL)`, raw, uid); n != 2 {
		t.Fatal("migration failed to index the legacy pin or changed the unpinned Session")
	}
	if _, err := db.ExecContext(ctx, `UPDATE public.session SET native_continuation=$1 WHERE session_id='unpinned'`, raw); err == nil || !strings.Contains(err.Error(), "session_continuation_is_indexed") {
		t.Fatalf("legacy write error = %v", err)
	}
	if err := previous.Up(ctx, db); err != nil {
		t.Fatalf("Dispatcher 57 Goose startup after applying 58: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE public.session SET native_continuation=$1, harness_store_uid=$2 WHERE session_id='unpinned'`, raw, uid); err != nil {
		t.Fatalf("indexed write with the previous writer shape: %v", err)
	}
}

func TestRetireDispatchTombstones(t *testing.T) {
	ctx := t.Context()
	db := openMigrationDatabase(t)
	beforeRetirement := schema
	beforeRetirement.GoMigrations = beforeRetirement.GoMigrations[:3] // Through 63.
	previous := schema
	previous.GoMigrations = previous.GoMigrations[:2] // Through 58, before the background runner.
	files := fstest.MapFS{}
	for _, name := range []string{"00056_baseline.sql", "00059_local_handoff.sql", "00060_subscription_writers.sql"} {
		data, err := scripts.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	previous.Files = files
	if err := previous.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO public.session (session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value)
VALUES ('s', 'sandbox', gen_random_uuid(), '', now(), now(), 1);
INSERT INTO public.dispatch (command_id, session_id, sandbox_name, sandbox_uid, command, created_at, updated_at, operation_value, state_value)
SELECT id, session_id, sandbox_name, sandbox_uid, 'payload', now(), now(), 1, 3
FROM public.session CROSS JOIN unnest(ARRAY['retained', 'old']) id;
DELETE FROM public.dispatch WHERE command_id = 'old';`); err != nil {
		t.Fatal(err)
	}
	if err := beforeRetirement.Up(ctx, db); err == nil || !strings.Contains(err.Error(), "dispatch_tombstone still contains receipts") {
		t.Fatalf("nonempty table migration error = %v", err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM public.dispatch_tombstone WHERE command_id='old'`); n != 1 {
		t.Fatal("failed migration lost the tombstone")
	}
	var floor int64
	if err := db.QueryRowContext(ctx, `WITH pruned AS (DELETE FROM public.dispatch_tombstone RETURNING version)
UPDATE public.dispatch_watch_retention SET pruned_through=(SELECT version FROM pruned) RETURNING pruned_through`).Scan(&floor); err != nil {
		t.Fatal(err)
	}
	if err := beforeRetirement.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := previous.Up(ctx, db); err != nil {
		t.Fatalf("previous reader startup after migration: %v", err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM public.dispatch_watch_retention
WHERE singleton AND pruned_through=$1 AND to_regclass('public.dispatch_tombstone') IS NULL
AND to_regprocedure('public.dispatch_retain_deletion()') IS NULL
AND to_regprocedure('public.keep_session_command_on_environment_deletion()') IS NULL`, floor); n != 1 {
		t.Fatal("retirement lost the cursor floor or left deletion machinery installed")
	}
	var version int64
	if err := db.QueryRowContext(ctx, `UPDATE public.dispatch SET reason='settled'
WHERE command_id='retained' AND command='payload' RETURNING version`).Scan(&version); err != nil || version <= floor {
		t.Fatalf("retained command version %d after floor %d: %v", version, floor, err)
	}
}

func TestHistoricalSessionRollout(t *testing.T) {
	db := openMigrationDatabase(t)
	ctx := t.Context()
	if err := schema.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	const id = "00000000-0000-4000-8000-000000000001"
	var version int64
	if err := db.QueryRowContext(ctx, `INSERT INTO historical_thread (session_id, archived) VALUES ($1,true) RETURNING version`, id).Scan(&version); err != nil {
		t.Fatal(err)
	}
	var current int64
	if err := db.QueryRowContext(ctx, `UPDATE historical_session SET archived=false WHERE session_id=$1 RETURNING version`, id).Scan(&current); err != nil {
		t.Fatal(err)
	}
	var archived bool
	var observed int64
	if err := db.QueryRowContext(ctx, `SELECT archived, w.version FROM historical_thread, historical_thread_watch_version w WHERE session_id=$1`, id).Scan(&archived, &observed); err != nil {
		t.Fatal(err)
	}
	if archived || current != version+1 || observed != current {
		t.Fatalf("legacy reader saw archived=%v, watch=%d after versions %d and %d", archived, observed, version, current)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO dispatcher_session_id (session_id) VALUES ($1)`, id); err == nil {
		t.Fatal("legacy import did not reserve its Session ID")
	}
}

func TestRetireExecutionAccounts(t *testing.T) {
	ctx := t.Context()
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 68)
	postgres.Exec(t, db, `INSERT INTO public.session (session_id, sandbox_name, sandbox_uid, spec, created_at, updated_at, state_value,
		execution_account_namespace, execution_account_name)
		VALUES ('s', 'env', gen_random_uuid(), '', now(), now(), 1, 'ns', 'account')`)
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "Session execution account data remains") {
		t.Fatalf("nonempty execution account migration error = %v", err)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM public.session WHERE execution_account_name='account'"); n != 1 {
		t.Fatal("failed migration changed the account")
	}
	postgres.Exec(t, db, "UPDATE public.session SET execution_account_namespace=NULL, execution_account_name=NULL")
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM public.session WHERE session_id='s'"); n != 1 {
		t.Fatal("lost the Session")
	}
}

func TestDeletedEnvironmentRollout(t *testing.T) {
	db := openMigrationDatabase(t)
	ctx := t.Context()
	// A database at version 67 already requires wake caller UIDs but still
	// uses the old deletion table. The rename must run on upgrade from there.
	provider, err := Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 67); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM pg_constraint
		WHERE conrelid = 'public.wake_attempt'::regclass AND conname = 'wake_attempt_caller_uid_required'
		AND to_regclass('public.deleted_environment') IS NULL`); n != 1 {
		t.Fatal("version 67 must apply only the wake caller UID migration after version 66")
	}
	if err := schema.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	const legacy = "INSERT INTO deleted_sandbox (sandbox_uid) VALUES ($1) ON CONFLICT DO NOTHING"
	const current = "INSERT INTO deleted_environment (environment_uid) VALUES ($1) ON CONFLICT DO NOTHING"
	const first = "00000000-0000-4000-8000-000000000001"
	const second = "00000000-0000-4000-8000-000000000002"
	for _, write := range []struct {
		query, uid string
		want       int64
	}{{legacy, first, 1}, {current, first, 0}, {current, second, 1}, {legacy, second, 0}} {
		result, err := db.ExecContext(ctx, write.query, write.uid)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != write.want {
			t.Fatalf("%s for %s affected %d rows, want %d: %v", write.query, write.uid, n, write.want, err)
		}
	}
}

func TestSessionActivityLeaseRollout(t *testing.T) {
	db := openMigrationDatabase(t)
	ctx := t.Context()
	if err := schema.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	const uid = "00000000-0000-4000-8000-000000000001"
	const owner = "00000000-0000-4000-8000-000000000002"
	if _, err := db.ExecContext(ctx, "INSERT INTO sandbox_activity_watch (sandbox_uid, holder, expires_at) VALUES ($1, $2, 'infinity')", uid, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO session_activity_watch (environment_uid) VALUES ($1) ON CONFLICT DO NOTHING", uid); err != nil {
		t.Fatal(err)
	}
	var active bool
	if err := db.QueryRowContext(ctx, "SELECT holder=$2 AND expires_at>now() FROM session_activity_watch WHERE environment_uid=$1", uid, owner).Scan(&active); err != nil || !active {
		t.Fatalf("new replica lost the old replica's unexpired lease: %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE session_activity_watch SET expires_at='-infinity' WHERE environment_uid=$1", uid); err != nil {
		t.Fatal(err)
	}
	var expired bool
	if err := db.QueryRowContext(ctx, "SELECT expires_at<now() FROM sandbox_activity_watch WHERE sandbox_uid=$1", uid).Scan(&expired); err != nil || !expired {
		t.Fatalf("old replica did not observe lease expiration: %v", err)
	}
}

func TestWakeReservationRollout(t *testing.T) {
	db := openMigrationDatabase(t)
	ctx := t.Context()
	migratetest.UpTo(t, db, schema, 71)
	const uid = "00000000-0000-4000-8000-000000000001"
	exec := func(query string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, uid); err != nil {
			t.Fatal(err)
		}
	}
	const identity = "INSERT INTO wake_attempt VALUES ('ns', 'caller', $1, 1, now(), 'uid')"
	exec(identity)
	exec("INSERT INTO service_wake_attempt VALUES ('service', $1, 1, now())")
	if err := schema.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"identity_wake_reservation", "service_wake_reservation"} {
		var generation int
		if err := db.QueryRowContext(ctx, "SELECT wake_generation FROM "+table+" WHERE environment_uid=$1", uid).Scan(&generation); err != nil || generation != 1 {
			t.Fatalf("%s lost reservation: generation %d, err %v", table, generation, err)
		}
	}
	exec("DELETE FROM wake_attempt WHERE sandbox_uid=$1")
	exec(identity)
	exec("INSERT INTO service_wake_reservation VALUES ('service', $1, 2, now())")
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM service_wake_attempt WHERE sandbox_uid=$1", uid).Scan(&count); err != nil || count != 2 {
		t.Fatalf("old Dispatcher sees %d service reservations: %v", count, err)
	}
}
