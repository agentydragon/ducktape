package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// beforeSpecs is the last version before migration 40 needs each Environment's template, which legacy rows here lack.
const beforeSpecs = 39

// defaultTemplateName is Goose 41, which today's writer needs. These rows can't reach it: migration 40 refuses them.
func defaultTemplateName(t *testing.T, db *sql.DB) {
	t.Helper()
	postgres.Exec(t, db, "ALTER TABLE environment_spec ALTER COLUMN template_name SET DEFAULT ''")
}

// Legacy fixtures stop at 39. Expose the current writer's names after backend_proto exists.
func exposeEnvironmentRecord(t *testing.T, db *sql.DB) {
	t.Helper()
	postgres.Exec(t, db, "CREATE VIEW environment_record AS SELECT * FROM sandbox_record")
	postgres.Exec(t, db, "CREATE FUNCTION next_environment_version() RETURNS bigint LANGUAGE sql VOLATILE RETURN nextval('sandbox_record_version'::regclass)")
}

func legacyJSON(s *environmentapi.Environment) ([]byte, error) {
	return json.Marshal(struct {
		Metadata metav1.ObjectMeta                `json:"metadata"`
		Spec     environmentapi.EnvironmentSpec   `json:"spec"`
		Status   environmentapi.EnvironmentStatus `json:"status"`
	}{
		Metadata: metav1.ObjectMeta{
			Namespace: s.Namespace, Name: s.Name, UID: s.UID,
			Labels: s.Labels, Annotations: s.Annotations, Generation: s.Generation, ResourceVersion: s.Revision,
			CreationTimestamp: s.CreationTimestamp, DeletionTimestamp: s.DeletionTimestamp,
		},
		Spec: s.Spec, Status: s.Status,
	})
}

func TestLegacyEnvironmentMetadataAndDeepCopy(t *testing.T) {
	raw := []byte(`{"apiVersion":"agentplane.allegedly.works/v1alpha1","kind":"Sandbox",
 "metadata":{"namespace":"placement","name":"worker","uid":"first","resourceVersion":"13","generation":7,
 "creationTimestamp":"2026-01-01T00:00:00Z","deletionTimestamp":"2026-01-02T00:00:00Z",
 "labels":{"agentplane.allegedly.works/preset":"legacy","other":"test"},"annotations":{"note":"keep"}},
 "spec":{"template":"pod","inboxTags":["first"]},"status":{"incarnation":{"name":"runner","uid":"pod-uid"}}}`)
	var environment environmentapi.Environment
	if err := decodeLegacyEnvironment(raw, &environment); err != nil {
		t.Fatal(err)
	}
	if environment.Namespace != "placement" || environment.Name != "worker" || environment.UID != "first" || environment.Revision != "13" || environment.Generation != 7 || environment.CreationTimestamp.IsZero() || environment.DeletionTimestamp.IsZero() || environment.Status.Incarnation == nil || len(environment.Spec.InboxTags) != 1 {
		t.Fatalf("decoded %+v", environment)
	}
	clone := environment.DeepCopy()
	if environment.Preset == nil || *environment.Preset != "legacy" || len(environment.Labels) != 1 {
		t.Fatalf("legacy preset: %+v", environment)
	}
	*clone.Preset = "other"
	clone.Labels["other"] = "other"
	clone.Annotations["note"] = "other"
	clone.DeletionTimestamp.Time = time.Time{}
	clone.Spec.InboxTags[0] = "other"
	clone.Status.Incarnation.Name = "other"
	if *environment.Preset != "legacy" || environment.Labels["other"] != "test" || environment.Annotations["note"] != "keep" || environment.DeletionTimestamp.IsZero() || environment.Spec.InboxTags[0] != "first" || environment.Status.Incarnation.Name != "runner" {
		t.Fatalf("copy mutated original %+v", environment)
	}
}

func TestChildReservationAcrossControllerUpgrade(t *testing.T) {
	ctx := t.Context()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	migratetest.UpTo(t, db, schema, 42)
	store := &Store{db: db, queries: sqlcdb.New(db), databaseURL: url}
	environment := testEnvironment("worker", firstUID, "1")
	postgres.Exec(t, db, "INSERT INTO sandbox_record (uid, namespace, name, resource_version) VALUES ($1, $2, $3, $4)",
		environment.UID, environment.Namespace, environment.Name, environment.Revision)
	old := ChildCreate{Attempt: uuid.New(), Kind: "Pod", Name: "worker"}
	const reserve = `INSERT INTO sandbox_child_create (sandbox_uid, attempt, kind, name)
		VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING RETURNING sandbox_uid`
	postgres.Exec(t, db, reserve, firstUID, old.Attempt, old.Kind, old.Name)
	migratetest.UpTo(t, db, schema, 45)
	if got, err := store.PendingChildCreate(ctx, firstUID); err != nil || got == nil || *got != old {
		t.Fatalf("pending reservation after migration: %+v, %v; want %+v", got, err, old)
	}
	if err := store.FinishChildCreate(ctx, firstUID, old.Attempt); err != nil {
		t.Fatal(err)
	}
	next := ChildCreate{Attempt: uuid.New(), Kind: "Pod", Name: "replacement"}
	if err := store.BeginChildCreate(ctx, environment, next); err != nil {
		t.Fatal(err)
	}
	var uid string
	if err := db.QueryRowContext(ctx, reserve, firstUID, old.Attempt, old.Kind, old.Name).Scan(&uid); err != sql.ErrNoRows {
		t.Fatalf("old writer competing with new reservation: %v, want no rows", err)
	}
	postgres.Exec(t, db, "DELETE FROM sandbox_child_create WHERE sandbox_uid=$1 AND attempt=$2", firstUID, next.Attempt)
	if got, err := store.PendingChildCreate(ctx, firstUID); err != nil || got != nil {
		t.Fatalf("pending reservation after old controller finished: %+v, %v", got, err)
	}
	postgres.Exec(t, db, reserve, firstUID, old.Attempt, old.Kind, old.Name)
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if got, err := store.PendingChildCreate(ctx, firstUID); err != nil || got == nil || *got != old {
		t.Fatalf("reservation after retiring the view: %+v, %v; want %+v", got, err, old)
	}
}

func TestEnvironmentFieldsUpgrade(t *testing.T) {
	ctx := t.Context()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	migratetest.UpTo(t, db, schema, 19)
	first := seedLegacyInventory(t, db, 400)
	start := time.Now()
	migratetest.UpTo(t, db, schema, beforeSpecs)
	exposeEnvironmentRecord(t, db)
	t.Logf("400 environments: %v", time.Since(start))
	if got := postgres.Count(t, db, `SELECT count(*) FROM environment_spec e JOIN environment_lifecycle l USING(environment_uid)
 JOIN environment_create_receipt r USING(environment_uid)`); got != 400 {
		t.Fatalf("projected %d rows", got)
	}
	var data []byte
	if err := db.QueryRowContext(ctx, "SELECT request_proto FROM environment_create_receipt WHERE environment_uid=$1", first.UID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var req environmentpb.CreateEnvironmentRequest
	if err := proto.Unmarshal(data, &req); err != nil || req.GetName() != first.Name || !req.GetWakeOnSend() || string(req.ProtoReflect().GetUnknown()) != "\x3a\x01:" {
		t.Fatalf("receipt: %v %v", &req, err)
	}
	store := &Store{db: db, queries: sqlcdb.New(db)}
	defaultTemplateName(t, db)
	next := get(t, store, first)
	next.Spec.Running = false
	next.Spec.InboxTags = nil
	next.Spec.WakeGeneration++
	if err := store.WriteSpec(ctx, next); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_inbox_tag"); got != 798 {
		t.Fatalf("typed update left %d tags", got)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_spec WHERE NOT desired_running AND wake_generation=1"); got != 1 {
		t.Fatalf("updated %d", got)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_create_receipt"); got != 400 {
		t.Fatalf("receipts after update: %d", got)
	}
	postgres.Exec(t, db, "DELETE FROM sandbox_record WHERE uid=$1", first.UID)
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_create_receipt"); got != 399 {
		t.Fatalf("receipts after delete: %d", got)
	}
}

func TestEnvironmentSpecWriterCutover(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 19)
	first := seedLegacyInventory(t, db, 1)
	migratetest.UpTo(t, db, schema, 34)
	// An older writer may have stored arbitrary bytes. Setting the default
	// must leave existing rows intact until the ordinary projection replaces them.
	postgres.Exec(t, db, "UPDATE environment_spec SET bootstrap_utf8=decode('610062','hex')")
	migratetest.UpTo(t, db, schema, 36)
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "still contains launch scripts") {
		t.Fatalf("expected refusal to drop nonempty scripts, got %v", err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM environment_spec WHERE bootstrap_utf8=decode('610062','hex')") != 1 {
		t.Fatal("migration lost the old script")
	}
	defaultTemplateName(t, db)
	// The store's own reads need columns this schema lacks.
	s := first.DeepCopy()
	s.Spec.Running = false
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := ReplaceFields(ctx, tx, s); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM environment_spec WHERE NOT desired_running AND bootstrap_utf8=''::bytea") != 1 {
		t.Fatal("current writer did not use the empty default")
	}
	migratetest.UpTo(t, db, schema, beforeSpecs)
	exposeEnvironmentRecord(t, db)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_attribute WHERE attrelid='environment_spec'::regclass AND attname='bootstrap_utf8' AND NOT attisdropped`) != 0 {
		t.Fatal("retired script column still present")
	}
	store := &Store{db: db, queries: sqlcdb.New(db)}
	s = get(t, store, first)
	if s.Spec.Running {
		t.Fatalf("column drop changed the record: %+v", s)
	}
	s.Spec.Running = true
	if err := store.WriteSpec(ctx, s); err != nil {
		t.Fatalf("writer after column drop: %v", err)
	}
}

func TestEnvironmentCatchUp(t *testing.T) {
	ctx := t.Context()
	url := integrationDatabase.Clone(t)
	db := postgres.Open(t, url)
	migratetest.UpTo(t, db, schema, 21)
	// Open would migrate to the latest schema before the mixed-version writes.
	store := &Store{db: db, queries: sqlcdb.New(db)}
	legacyCreate := func(name, receipt string) *environmentapi.Environment {
		t.Helper()
		s := testEnvironment(name, types.UID(uuid.NewString()), "")
		s.Annotations = map[string]string{environmentapi.CreateIntentAnnotation: receipt}
		raw, err := legacyJSON(s)
		if err != nil {
			t.Fatal(err)
		}
		postgres.Exec(t, db, "INSERT INTO sandbox_record(uid,namespace,name,object,resource_version) VALUES ($1,$2,$3,$4,nextval('sandbox_record_version'))", s.UID, s.Namespace, s.Name, raw)
		return s
	}
	receipt := fmt.Sprintf(`{"actor":{"kind":"service","service_spiffe_id":"spiffe://example.org/service"},"identity_uid":"%s","request":{"name":"mixed"}}`, secondUID)
	mixed := legacyCreate("mixed", receipt)
	// Simulate a Goose 21 writer without relying on the current reader's schema.
	if err := projectEnvironment(ctx, store.queries, mixed); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_spec LEFT JOIN environment_create_receipt USING(environment_uid) WHERE request_proto IS NULL"); got != 1 {
		t.Fatalf("expected a projected spec without a receipt, got %d", got)
	}
	unknown := legacyCreate("unknown", "not a receipt")
	postgres.Exec(t, db, "INSERT INTO environment_create_receipt VALUES ($1,$2,$3,$4)", mixed.UID, "spiffe://example.org/service", secondUID, []byte{})
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "conflicting create receipt") {
		t.Fatalf("expected conflicting request, got %v", err)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_spec"); got != 1 {
		t.Fatalf("failed migration left %d specs", got)
	}
	postgres.Exec(t, db, "DELETE FROM environment_create_receipt WHERE environment_uid=$1", mixed.UID)
	migratetest.UpTo(t, db, schema, 22)
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_lifecycle"); got != 2 {
		t.Fatalf("caught up %d lifecycle rows", got)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_create_receipt"); got != 1 {
		t.Fatalf("caught up %d receipts", got)
	}
	var data []byte
	if err := db.QueryRowContext(ctx, "SELECT request_proto FROM environment_create_receipt WHERE environment_uid=$1", mixed.UID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	var req environmentpb.CreateEnvironmentRequest
	if err := proto.Unmarshal(data, &req); err != nil || req.GetName() != mixed.Name {
		t.Fatalf("receipt: %v %v", &req, err)
	}
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "cannot retire create annotation") {
		t.Fatalf("unexpected result with missing receipt: %v", err)
	}
	if got := recorded(t, db, unknown.UID).Annotations[environmentapi.CreateIntentAnnotation]; got != "not a receipt" {
		t.Fatalf("lost unmatched annotation: %q", got)
	}
	postgres.Exec(t, db, "DELETE FROM sandbox_record WHERE uid=$1", unknown.UID)
	postgres.Exec(t, db, "UPDATE environment_create_receipt SET creator_spiffe_id='wrong'")
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "conflicting create receipt") {
		t.Fatalf("unexpected result with wrong caller: %v", err)
	}
	postgres.Exec(t, db, "UPDATE environment_create_receipt SET creator_spiffe_id='spiffe://example.org/service'")
	var before string
	if err := db.QueryRowContext(ctx, "SELECT resource_version::text FROM sandbox_record WHERE uid=$1", mixed.UID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	migratetest.UpTo(t, db, schema, beforeSpecs)
	exposeEnvironmentRecord(t, db)
	after := get(t, store, mixed)
	if _, ok := after.Annotations[environmentapi.CreateIntentAnnotation]; ok || before == after.Revision {
		t.Fatal("annotation retirement did not advance the record")
	}
	req.ActingIdentityUid = string(secondUID)
	if ok, err := (Records{Store: store}).MatchesCreation(ctx, string(mixed.UID), "spiffe://example.org/service", &req); err != nil || !ok {
		t.Fatalf("retry after cleanup: %v, %v", ok, err)
	}
}

func seedLegacyInventory(t *testing.T, db *sql.DB, count int) *environmentapi.Environment {
	t.Helper()
	var first *environmentapi.Environment
	for i := range count {
		s := testEnvironment(fmt.Sprintf("env-%d", i), types.UID(uuid.NewString()), "")
		s.Spec.InboxTags = []string{"one", "two"}
		s.Annotations = map[string]string{environmentapi.CreateIntentAnnotation: fmt.Sprintf(`{"actor":{"kind":"service","service_spiffe_id":"spiffe://example.org/service"},"identity_uid":"%s","request":{"name":"%s","identity":"old","wake_on_send":true,"bootstrap":":"}}`, secondUID, s.Name)}
		raw, err := legacyJSON(s)
		if err != nil {
			t.Fatal(err)
		}
		postgres.Exec(t, db, `INSERT INTO sandbox_record(uid,namespace,name,object,resource_version) VALUES ($1,$2,$3,$4,nextval('sandbox_record_version'))`, s.UID, s.Namespace, s.Name, raw)
		if i == 0 {
			first = s
		}
	}
	return first
}

func TestCatchUpWriterWait(t *testing.T) {
	for _, count := range []int{3, 400} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			db := postgres.Open(t, integrationDatabase.Clone(t))
			migratetest.UpTo(t, db, schema, 19)
			first := seedLegacyInventory(t, db, count)
			migratetest.UpTo(t, db, schema, 21)

			// Queue a writer on a parent before timing the migration so even
			// a small inventory exercises the entire wait through commit.
			writer, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer writer.Close()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err := tx.ExecContext(ctx, "SELECT FROM sandbox_record WHERE uid=$1 FOR UPDATE", first.UID); err != nil {
				t.Fatal(err)
			}
			pid := postgres.BackendPID(t, ctx, writer)
			done := make(chan error, 1)
			go func() {
				_, err := writer.ExecContext(ctx, "UPDATE sandbox_record SET resource_version=resource_version+1 WHERE uid=$1", first.UID)
				done <- err
			}()
			postgres.WaitForBlocker(t, ctx, db, pid, postgres.BackendPID(t, ctx, tx))
			start := time.Now()
			if err := catchUpEnvironments(ctx, tx); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			t.Logf("%d environments: catch-up through queued writer completion %v", count, time.Since(start))
		})
	}
}

func TestRecordDetailsRejectDivergentProjection(t *testing.T) {
	ctx := t.Context()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 19)
	first := seedLegacyInventory(t, db, 2)
	migratetest.UpTo(t, db, schema, 24)
	postgres.Exec(t, db, "UPDATE environment_spec SET desired_running=NOT desired_running WHERE environment_uid=$1", first.UID)
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "typed record differs") {
		t.Fatalf("mismatch: %v", err)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM environment_record_details"); got != 0 {
		t.Fatalf("partially migrated %d records", got)
	}
}

func TestTypedWriteUpgradeRejectsDrift(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 19)
	first := seedLegacyInventory(t, db, 2)
	migratetest.UpTo(t, db, schema, 25)
	postgres.Exec(t, db, "UPDATE environment_spec SET desired_running=NOT desired_running WHERE environment_uid=$1", first.UID)
	if err := Up(t.Context(), db); err == nil || !strings.Contains(err.Error(), "typed record differs") {
		t.Fatalf("mismatch: %v", err)
	}
}

func TestTypedReadsAfterObjectRemoval(t *testing.T) {
	ctx := t.Context()
	store := openMigrated(t)
	s := launchable(t, store, "typed")
	s.Preset = proto.String("preset")
	s.Labels = map[string]string{"other": "keep"}
	s.Spec.Identity = &environmentapi.IdentityRef{Name: "agent", UID: uuid.NewString(), ClaimID: "claim"}
	s.Spec.InboxTags = []string{"z", "a"}
	s.Spec.ResumePolicy = &environmentapi.ResumePolicy{}
	if err := store.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Fixture", Message: "ok\x00", LastTransitionTime: metav1.Now().Rfc3339Copy()}}
	s.Status.Incarnation = &environmentapi.Incarnation{Name: "runtime", UID: "incarnation"}
	if err := store.WriteStatus(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.db, `SELECT count(*) FROM pg_attribute WHERE attrelid='environment_record'::regclass AND attname='object' AND NOT attisdropped`); got != 0 {
		t.Fatal("legacy object column still present")
	}
	check := func(got *environmentapi.Environment) {
		t.Helper()
		if got.Preset == nil || *got.Preset != "preset" || len(got.Labels) != 1 || got.Labels["other"] != "keep" {
			t.Fatalf("preset and labels: %+v", got)
		}
		if ok, err := sameRecord(s, got); err != nil || !ok || got.UID != s.UID || got.Revision != s.Revision {
			t.Fatalf("typed read: %v, %v", got, err)
		}
	}
	check(get(t, store, s))
	page, _, err := store.ListPage(ctx, s.Namespace, "", 1)
	if err != nil || len(page) != 1 {
		t.Fatalf("page: %v %v", page, err)
	}
	check(&page[0])
	if err := store.RequestDeletion(ctx, s); err != nil {
		t.Fatal(err)
	}
	if get(t, store, s).DeletionTimestamp == nil {
		t.Fatal("lost deletion on locked update")
	}
}

func TestEnvironmentRecordMixedWriters(t *testing.T) {
	db := postgres.Open(t, integrationDatabase.Clone(t))
	migratetest.UpTo(t, db, schema, 45)
	ctx := t.Context()
	const oldInsert = `INSERT INTO sandbox_record (uid, namespace, name, resource_version)
		VALUES ($1, 'ns', 'env', nextval('sandbox_record_version')) ON CONFLICT DO NOTHING RETURNING resource_version`
	var old, next, seen int64
	if err := db.QueryRowContext(ctx, oldInsert, firstUID).Scan(&old); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `UPDATE environment_record SET resource_version=next_environment_version()
		WHERE uid=$1 RETURNING resource_version`, firstUID).Scan(&next); err != nil || next <= old {
		t.Fatalf("revision after legacy insert: %d -> %d, %v", old, next, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT resource_version FROM sandbox_record WHERE uid=$1`, firstUID).Scan(&seen); err != nil || seen != next {
		t.Fatalf("old reader saw %d, want %d: %v", seen, next, err)
	}
	postgres.Exec(t, db, `INSERT INTO environment_volume (uid, purpose, storage_class, capacity_bytes, layout, filesystem)
		VALUES ($1, 'Workspace', 'test', 1024, 'DirectoryTree', '')`, secondUID)
	postgres.Exec(t, db, "UPDATE environment_volume_attachment SET environment_uid=$1 WHERE uid=$2", firstUID, secondUID)
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM environment_volume
		WHERE uid=$1 AND environment_uid=$2 AND to_regclass('environment_volume_attachment') IS NULL`, secondUID, firstUID); n != 1 {
		t.Fatal("expected retired attachment view and preserved Volume owner")
	}
	if err := db.QueryRowContext(ctx, "SELECT resource_version FROM environment_record WHERE uid=$1 AND to_regclass('sandbox_record') IS NULL", firstUID).Scan(&seen); err != nil || seen != next {
		t.Fatalf("revision after view removal: got %d, want %d: %v", seen, next, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT next_environment_version()").Scan(&seen); err != nil || seen <= next {
		t.Fatalf("revision after sequence rename: %d -> %d, %v", next, seen, err)
	}
}
