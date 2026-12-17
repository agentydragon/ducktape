package recordstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	testNamespace = "test-sandboxes"
	firstUID      = types.UID("00000000-0000-0000-0000-000000000001")
	secondUID     = types.UID("00000000-0000-0000-0000-000000000002")
	thirdUID      = types.UID("00000000-0000-0000-0000-000000000003")
)

func openMigrated(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.Context(), integrationDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func testSandbox(name string, uid types.UID, template, resourceVersion string) *sandboxapi.Sandbox {
	return &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name, UID: uid, ResourceVersion: resourceVersion},
		Spec:       sandboxapi.SandboxSpec{Template: template, Running: true},
	}
}

// recorded is the Sandbox stored under uid, or nil without a row.
func recorded(t *testing.T, db *sql.DB, uid types.UID) *sandboxapi.Sandbox {
	t.Helper()
	var object []byte
	err := db.QueryRowContext(t.Context(), `SELECT object FROM sandbox_record WHERE uid = $1`, uid).Scan(&object)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var sandbox sandboxapi.Sandbox
	if err := json.Unmarshal(object, &sandbox); err != nil {
		t.Fatal(err)
	}
	return &sandbox
}

// put inserts sandbox's row with the Sandbox's own UID and resource version, as the record mirror wrote rows before
// the rows became the records.
func put(t *testing.T, store *Store, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	object, err := json.Marshal(sandbox)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `INSERT INTO sandbox_record (uid, namespace, name, object, resource_version)
		VALUES ($1, $2, $3, $4, $5)`, sandbox.UID, sandbox.Namespace, sandbox.Name, object, sandbox.ResourceVersion); err != nil {
		t.Fatal(err)
	}
}

func beforeTemplatePins(t *testing.T) *Store {
	t.Helper()
	store := &Store{db: postgres.Open(t, integrationDatabase.Clone(t))}
	migratetest.UpTo(t, store.db, schema, 8)
	postgres.Exec(t, store.db, `DROP FUNCTION pin_sandbox_template() CASCADE`)
	postgres.Exec(t, store.db, `ALTER TABLE sandbox_record DROP COLUMN template_uid`)
	postgres.Exec(t, store.db, `UPDATE environments_goose_version SET version_id = 7 WHERE version_id = 8`)
	return store
}

func TestTemplatePinMigrationPreservesLegacyRowsAndFencesReuse(t *testing.T) {
	ctx := t.Context()
	store := beforeTemplatePins(t)
	db := store.db
	original, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil)
	if err != nil {
		t.Fatal(err)
	}
	existing := testSandbox("test-existing", firstUID, testTemplate, "1")
	existing.Spec.Bootstrap = "before\x00after"
	put(t, store, existing)
	missing := testSandbox("test-missing", secondUID, "test-absent", "2")
	put(t, store, missing)
	// Exercise the transitional trigger left by migration 8 before migration 10 removes it.
	migratetest.UpTo(t, db, schema, 9)
	if got := get(t, store, existing); got.Spec.TemplateUID != original.UID.String() || got.Spec.Bootstrap != existing.Spec.Bootstrap || got.ResourceVersion != "1" {
		t.Fatalf("migrated Sandbox = %+v", got)
	}
	if err := store.DeleteTemplate(ctx, original.Name, original.UID); err != nil {
		t.Fatal(err)
	}
	successor, err := store.CreateTemplate(ctx, original.Name, templateSpec("test-next-state"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateTemplate(ctx, missing.Spec.Template, templateSpec("test-state"), nil); err != nil {
		t.Fatal(err)
	}

	// An overlapping replica creates without supplying the typed UID and updates the whole document.
	overlap := testSandbox("test-overlap", thirdUID, successor.Name, "3")
	put(t, store, overlap)
	postgres.Exec(t, db, `UPDATE sandbox_record SET object=$2
		WHERE uid=$1`, existing.UID, `{"spec":{"template":"test-template","running":false}}`)
	for _, want := range []struct {
		sandbox *sandboxapi.Sandbox
		uid     string
	}{{existing, original.UID.String()}, {missing, ""}, {overlap, successor.UID.String()}} {
		if got := get(t, store, want.sandbox).Spec.TemplateUID; got != want.uid {
			t.Errorf("template pin for %s = %q, want %q", want.sandbox.Name, got, want.uid)
		}
	}
}

func TestTemplatePinTriggerRemovalKeepsUnresolvedReferencesUnbound(t *testing.T) {
	ctx := t.Context()
	store := beforeTemplatePins(t)
	db := store.db
	migratetest.UpTo(t, db, schema, 9)

	// A new authoring write with no matching template remains unresolved when that name appears later.
	unresolved := testSandbox("test-unresolved", firstUID, "test-later-template", "")
	if err := store.Create(ctx, unresolved); err != nil {
		t.Fatal(err)
	}
	if unresolved.Spec.TemplateUID != "" {
		t.Fatalf("created unresolved Sandbox has template UID %q", unresolved.Spec.TemplateUID)
	}
	if _, err := store.CreateTemplate(ctx, unresolved.Spec.Template, templateSpec("test-state"), nil); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, unresolved).Spec.TemplateUID; got != "" {
		t.Fatalf("later template creation rebound the unresolved Sandbox to %q", got)
	}

	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM pg_trigger WHERE tgname = 'pin_sandbox_template' AND NOT tgisinternal`); got != 0 {
		t.Fatalf("template pin trigger count = %d, want 0", got)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM pg_proc WHERE proname = 'pin_sandbox_template'`); got != 0 {
		t.Fatalf("template pin function count = %d, want 0", got)
	}

	// A row inserted without the typed pin after migration 10 remains unresolved even when the
	// catalog contains its name. Current Environments creates write the pin explicitly.
	oldWriter := testSandbox("test-old-writer", secondUID, unresolved.Spec.Template, "1")
	object, err := record(oldWriter)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO sandbox_record (uid, namespace, name, object, resource_version)
		VALUES ($1, $2, $3, $4, $5)`, oldWriter.UID, oldWriter.Namespace, oldWriter.Name, object, 1); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, oldWriter).Spec.TemplateUID; got != "" {
		t.Fatalf("row without a typed pin was rebound to %q", got)
	}
}

func TestBaselinePreservesStagingRecordsAndKeys(t *testing.T) {
	store := beforeTemplatePins(t)
	db := store.db
	// Restore the deployed v5 shape and seed each table before upgrading.
	postgres.Exec(t, db, `ALTER TABLE sandbox_record ALTER COLUMN object TYPE jsonb USING object::jsonb`)
	postgres.Exec(t, db, `ALTER TABLE environment_template ALTER COLUMN spec TYPE jsonb USING spec::jsonb`)
	postgres.Exec(t, db, `ALTER TABLE environment_template_create_key DROP COLUMN key_bytes`)
	postgres.Exec(t, db, `ALTER TABLE environment_template_create_key ADD PRIMARY KEY (name, caller, key)`)
	postgres.Exec(t, db, `UPDATE environments_goose_version SET version_id = 5 WHERE version_id = 7`)
	put(t, store, testSandbox("sandbox", firstUID, "base", "42"))
	postgres.Exec(t, db, `INSERT INTO environment_template (name, uid, spec) VALUES ('base', $1, '{"image":"test"}')`, secondUID)
	postgres.Exec(t, db, `INSERT INTO environment_template_create_key (name, caller, key, digest, template_uid)
		VALUES ('base', 'agent', 'key', 'digest', $1)`, secondUID)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if got := recorded(t, db, firstUID); got == nil || got.Name != "sandbox" {
		t.Fatalf("upgraded sandbox = %+v", got)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM sandbox_record
		WHERE resource_version = 42 AND pg_typeof(object) = 'json'::regtype`); n != 1 {
		t.Fatalf("converted records with original resource version = %d, want 1", n)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM environment_template t
		JOIN environment_template_create_key k ON k.template_uid = t.uid
		WHERE t.spec->>'image' = 'test' AND pg_typeof(t.spec) = 'json'::regtype
		AND k.key = 'key' AND k.key_bytes IS NULL AND k.digest = 'digest'`); n != 1 {
		t.Fatalf("preserved templates with matching create key = %d, want 1", n)
	}
}

func TestRuntimeAssignmentMigrationBackfillsAssignmentsAndWithdrawals(t *testing.T) {
	store := &Store{db: postgres.Open(t, integrationDatabase.Clone(t))}
	db := store.db
	migratetest.UpTo(t, db, schema, 14)

	active := testSandbox("test-assignment-active", firstUID, "", "1")
	active.Spec.Bootstrap = "before\x00after"
	active.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 11, IncarnationUID: "pod-11", Host: "10.0.0.11", ExpectedPeerURI: "spiffe://runner/11",
		Admission: sandboxapi.RuntimeServing, AcceptedBootID: "boot-11",
	}
	put(t, store, active)
	withdrawn := testSandbox("test-assignment-withdrawn", secondUID, "", "2")
	withdrawn.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 12, Host: "stale-host", Port: 4321, ExpectedPeerURI: "stale-peer",
		Admission: sandboxapi.RuntimeDraining, AcceptedBootID: "stale-boot",
	}
	put(t, store, withdrawn)
	put(t, store, testSandbox("test-assignment-never", thirdUID, "", "3"))

	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	store.typedAssignments = true
	if got := get(t, store, active); got.Spec.Bootstrap != active.Spec.Bootstrap || got.ResourceVersion != "1" {
		t.Fatal("migration changed bootstrap or resource version")
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM sandbox_record WHERE replace(object::text, '\u0000', '\u0001')::json #> '{status,runtimeAssignment}' IS NOT NULL`); n != 0 {
		t.Fatalf("JSON copies remaining: %d", n)
	}

	var generation int64
	var incarnation, host, peer, admission, boot sql.NullString
	var port sql.NullInt64
	if err := db.QueryRowContext(t.Context(), `SELECT generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id
		FROM runtime_assignment WHERE environment_uid = $1`, active.UID).Scan(
		&generation, &incarnation, &host, &port, &peer, &admission, &boot); err != nil {
		t.Fatal(err)
	}
	if generation != 11 || incarnation.String != "pod-11" || host.String != "10.0.0.11" || port.Int64 != sandboxapi.EnvironmentRuntimeServicePort ||
		peer.String != "spiffe://runner/11" || admission.String != "SERVING" || boot.String != "boot-11" {
		t.Fatalf("backfilled active assignment = %d, %v, %v, %v, %v, %v, %v", generation, incarnation, host, port, peer, admission, boot)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM runtime_assignment WHERE environment_uid = $1`, thirdUID); got != 0 {
		t.Fatalf("never-assigned Environment acquired %d typed rows", got)
	}
	if err := db.QueryRowContext(t.Context(), `SELECT generation, incarnation_uid, host, port, expected_peer_uri, admission, accepted_boot_id
		FROM runtime_assignment WHERE environment_uid = $1`, withdrawn.UID).Scan(
		&generation, &incarnation, &host, &port, &peer, &admission, &boot); err != nil {
		t.Fatal(err)
	}
	if generation != 12 || incarnation.Valid || host.Valid || port.Valid || peer.Valid || boot.Valid || admission.String != "DRAINING" {
		t.Fatalf("backfilled withdrawal = %d, %v, %v, %v, %v, %v, %v", generation, incarnation, host, port, peer, admission, boot)
	}

	if got := get(t, store, active).Status.RuntimeAssignment; got == nil || got.Generation != 11 || got.Port != sandboxapi.EnvironmentRuntimeServicePort {
		t.Fatalf("typed legacy active assignment = %+v", got)
	}
	items, _, err := store.List(t.Context(), testNamespace, "", 10)
	if err != nil || len(items) != 3 || items[2].Status.RuntimeAssignment == nil || items[2].Status.RuntimeAssignment.Generation != 12 ||
		items[2].Status.RuntimeAssignment.Host != "" || items[2].Status.RuntimeAssignment.AcceptedBootID != "" {
		t.Fatalf("assignment discovery list = %+v, %v", items, err)
	}
}

func TestGatewayReportsWakeOtherReplicas(t *testing.T) {
	writer := openMigrated(t)
	ctx := t.Context()
	reader, err := Open(ctx, writer.databaseURL, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := reader.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	changed, stop, err := reader.SubscribeReports()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	check := func(stale bool) {
		t.Helper()
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
			t.Fatal("missing report wakeup")
		}
		reports, err := reader.RuntimeReports(ctx, DefaultReportTiming())
		if err != nil || len(reports) != 1 || reports[0].Stale != stale || string(reports[0].Snapshot) != "snapshot" {
			t.Fatalf("report: %v, %v", reports, err)
		}
	}
	if ok, err := writer.WriteReport(ctx, "proxy", 1, true, []byte("snapshot"), DefaultReportTiming()); err != nil || !ok {
		t.Fatalf("register: %v, %v", ok, err)
	}
	check(false)
	if err := writer.DisconnectReport(ctx, "proxy", 1); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestAssignmentContractRefusesDriftAndLegacyWrites(t *testing.T) {
	store := &Store{db: postgres.Open(t, integrationDatabase.Clone(t))}
	db := store.db
	migratetest.UpTo(t, db, schema, 14)
	sb := testSandbox("contract", firstUID, "", "1")
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 3, IncarnationUID: "pod", Admission: sandboxapi.RuntimeServing}
	put(t, store, sb)
	migratetest.UpTo(t, db, schema, 15)
	postgres.Exec(t, db, `UPDATE runtime_assignment SET generation=4`)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "JSON and columns disagree") {
		t.Fatalf("drift: %v", err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM sandbox_record WHERE replace(object::text, '\u0000', '\u0001')::json #> '{status,runtimeAssignment}' IS NOT NULL`); n != 1 {
		t.Fatalf("lost JSON after rollback: %d", n)
	}
	postgres.Exec(t, db, `UPDATE runtime_assignment SET generation=3`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(sb)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE sandbox_record SET object=$1`, legacy); err == nil {
		t.Fatal("old writer restored JSON assignment")
	}
}
