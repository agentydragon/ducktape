package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"
	"time"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func create(t *testing.T, store *Store, name string) *sandboxapi.Sandbox {
	t.Helper()
	sandbox := testSandbox(name, "", "test-template", "")
	if err := store.Create(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	return sandbox
}

func get(t *testing.T, store *Store, sandbox *sandboxapi.Sandbox) *sandboxapi.Sandbox {
	t.Helper()
	current, err := store.Get(t.Context(), client.ObjectKeyFromObject(sandbox))
	if err != nil {
		t.Fatal(err)
	}
	return current
}

func version(t *testing.T, sandbox *sandboxapi.Sandbox) uint64 {
	t.Helper()
	parsed, err := strconv.ParseUint(sandbox.ResourceVersion, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestCreateRecordsANewSandboxUnderANewUID(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sandbox := testSandbox("test-box", firstUID, "test-template", "7")
	sandbox.Generation = 5
	sandbox.Labels = map[string]string{"test.example/label": "x"}
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	deleted := metav1.Now()
	sandbox.DeletionTimestamp = &deleted
	if err := store.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if _, err := uuid.Parse(string(sandbox.UID)); err != nil || sandbox.UID == firstUID {
		t.Fatalf("created UID %q, want a new UUID", sandbox.UID)
	}
	if sandbox.Generation != 1 || sandbox.CreationTimestamp.IsZero() || sandbox.DeletionTimestamp != nil ||
		sandbox.Status.OperatingMode != "" || sandbox.ResourceVersion == "7" || sandbox.Labels["test.example/label"] != "x" {
		t.Fatalf("created %+v, want generation 1, a creation time, a new version, the label and no status or deletion", sandbox)
	}
	if got := get(t, store, sandbox); got.ResourceVersion != sandbox.ResourceVersion || got.UID != sandbox.UID ||
		!got.CreationTimestamp.Equal(&sandbox.CreationTimestamp) {
		t.Fatalf("read %+v after creating %+v", got, sandbox)
	}
	if err := store.Create(ctx, testSandbox("test-box", "", "test-template", "")); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("creating a taken name returned %v", err)
	}
}

func TestCreatePinsTheTemplateAtAuthoringAndKeepsThatPin(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	original, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil)
	if err != nil {
		t.Fatal(err)
	}

	sandbox := create(t, store, "test-box")
	if sandbox.Spec.TemplateUID != original.UID.String() {
		t.Fatalf("created Sandbox template UID = %q, want %s", sandbox.Spec.TemplateUID, original.UID)
	}
	if err := store.DeleteTemplate(ctx, original.Name, original.UID); err != nil {
		t.Fatal(err)
	}
	successor, err := store.CreateTemplate(ctx, original.Name, templateSpec("test-next-state"), nil)
	if err != nil {
		t.Fatal(err)
	}

	sandbox.Spec.Running = false
	if err := store.WriteSpec(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, sandbox).Spec.TemplateUID; got != original.UID.String() || got == successor.UID.String() {
		t.Fatalf("spec write rebound the Sandbox to template UID %q, original %s, successor %s", got, original.UID, successor.UID)
	}
}

func TestSpecWriteCannotChangeThePersistedTemplateReference(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	if _, err := store.CreateTemplate(ctx, testTemplate, templateSpec("test-state"), nil); err != nil {
		t.Fatal(err)
	}
	sandbox := create(t, store, "test-box")

	for _, mutate := range []struct {
		name  string
		apply func(*sandboxapi.SandboxSpec)
	}{
		{name: "name", apply: func(spec *sandboxapi.SandboxSpec) { spec.Template = "test-template-other" }},
		{name: "UID", apply: func(spec *sandboxapi.SandboxSpec) { spec.TemplateUID = uuid.NewString() }},
	} {
		candidate := sandbox.DeepCopy()
		mutate.apply(&candidate.Spec)
		if err := store.WriteSpec(ctx, candidate); !errors.Is(err, ErrTemplateReferenceChanged) {
			t.Errorf("write changing template %s returned %v, want ErrTemplateReferenceChanged", mutate.name, err)
		}
		if got := get(t, store, sandbox); got.Spec.Template != testTemplate || got.Spec.TemplateUID != sandbox.Spec.TemplateUID {
			t.Errorf("write changing template %s changed persisted reference to (%q, %q)", mutate.name, got.Spec.Template, got.Spec.TemplateUID)
		}
	}
}

func TestUnresolvedTemplateReferenceNeverBindsWhenTheNameAppears(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sandbox := testSandbox("test-unresolved", "", "test-later-template", "")
	if err := store.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if sandbox.Spec.TemplateUID != "" {
		t.Fatalf("created unresolved Sandbox has template UID %q", sandbox.Spec.TemplateUID)
	}
	if _, err := store.CreateTemplate(ctx, sandbox.Spec.Template, templateSpec("test-state"), nil); err != nil {
		t.Fatal(err)
	}

	sandbox.Spec.Running = false
	if err := store.WriteSpec(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, sandbox).Spec.TemplateUID; got != "" {
		t.Fatalf("later template creation or spec write rebound the unresolved Sandbox to %q", got)
	}
}

func TestActingIdentityPinSurvivesAnOlderWriterOnlyForTheSameName(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sandbox := testSandbox("test-box", "", "test-template", "")
	sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: "agent", UID: uuid.NewString()}
	sandbox.Spec.Bootstrap = "opaque text with a NUL\x00"
	if err := store.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	oldWrite := func(desired *sandboxapi.Sandbox) {
		t.Helper()
		object, err := record(desired)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.db.ExecContext(ctx, `UPDATE sandbox_record SET object = $2,
			resource_version = nextval('sandbox_record_version') WHERE uid = $1`, desired.UID, object); err != nil {
			t.Fatal(err)
		}
	}
	old := get(t, store, sandbox)
	old.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	oldWrite(old)
	got := get(t, store, sandbox)
	if !got.Spec.Identity.Matches("agent", sandbox.Spec.Identity.UID) || got.Spec.Bootstrap != sandbox.Spec.Bootstrap {
		t.Fatalf("old status write changed the binding or bootstrap: %+v", got.Spec)
	}
	got.Spec.Identity = &sandboxapi.IdentityRef{Name: "other-agent"}
	oldWrite(got)
	if ref := get(t, store, sandbox).Spec.Identity; ref == nil || ref.Name != "other-agent" || ref.UID != "" {
		t.Fatalf("old rebind retained the original UID: %+v", ref)
	}
	got.Spec.Identity = nil
	oldWrite(got)
	if ref := get(t, store, sandbox).Spec.Identity; ref != nil {
		t.Fatalf("old clear retained a binding: %+v", ref)
	}
}

func TestWritesApplyOnlyToTheRecordTheCallerRead(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sandbox := create(t, store, "test-box")
	stale := sandbox.DeepCopy()
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.WriteStatus(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	otherUID := sandbox.DeepCopy()
	otherUID.UID = secondUID
	missing := testSandbox("test-box-missing", thirdUID, "test-template", "1")
	for _, write := range []struct {
		name  string
		write func(context.Context, *sandboxapi.Sandbox) error
	}{
		{"spec", store.WriteSpec}, {"status", store.WriteStatus}, {"deletion request", store.RequestDeletion}, {"removal", store.Remove},
	} {
		if err := write.write(ctx, stale.DeepCopy()); !errors.Is(err, ErrChanged) {
			t.Errorf("%s write at a stale version returned %v", write.name, err)
		}
		if err := write.write(ctx, otherUID.DeepCopy()); !errors.Is(err, ErrChanged) {
			t.Errorf("%s write of another incarnation returned %v", write.name, err)
		}
		if err := write.write(ctx, missing.DeepCopy()); !apierrors.IsNotFound(err) {
			t.Errorf("%s write without a record returned %v", write.name, err)
		}
	}
	if got := get(t, store, sandbox); got.ResourceVersion != sandbox.ResourceVersion {
		t.Fatalf("refused writes moved the version from %s to %s", sandbox.ResourceVersion, got.ResourceVersion)
	}
}

func TestWriteSpecKeepsTheRestOfTheRecord(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sandbox := create(t, store, "test-box")
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.WriteStatus(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	before := version(t, sandbox)
	stopped := sandbox.DeepCopy()
	stopped.Spec.Running = false
	stopped.Labels = map[string]string{"test.example/label": "x"}
	stopped.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	if err := store.WriteSpec(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, sandbox)
	if got.Spec.Running || got.Generation != 2 || len(got.Labels) != 0 || got.Status.OperatingMode != sandboxapi.OperatingModeRunning ||
		version(t, got) <= before || got.ResourceVersion != stopped.ResourceVersion {
		t.Fatalf("after a spec change read %+v, want the spec, generation 2, the stored status and a newer version", got)
	}

	unchanged := got.DeepCopy()
	if err := store.WriteSpec(ctx, unchanged); err != nil {
		t.Fatal(err)
	}
	if unchanged.ResourceVersion != got.ResourceVersion || unchanged.Generation != 2 {
		t.Fatalf("a spec write that changed nothing made version %s, generation %d", unchanged.ResourceVersion, unchanged.Generation)
	}
}

func TestWriteStatusChangesOnlyTheStatus(t *testing.T) {
	store := openMigrated(t)
	sandbox := create(t, store, "test-box")
	changed := sandbox.DeepCopy()
	changed.Spec.Template = "test-template-other"
	changed.Labels = map[string]string{"test.example/label": "x"}
	changed.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.WriteStatus(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, sandbox)
	if got.Spec.Template != "test-template" || len(got.Labels) != 0 || got.Generation != 1 ||
		got.Status.OperatingMode != sandboxapi.OperatingModeRunning {
		t.Fatalf("after a status write read %+v, want only the status changed", got)
	}
}

func TestADeletionRequestKeepsTheRecordUntilRemove(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sandbox := create(t, store, "test-box")
	if err := store.Remove(ctx, sandbox.DeepCopy()); !errors.Is(err, ErrNotDeleting) {
		t.Fatalf("removing a Sandbox nobody deleted returned %v", err)
	}
	if err := store.RequestDeletion(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	marked := get(t, store, sandbox)
	if marked.DeletionTimestamp == nil || marked.Generation != 2 {
		t.Fatalf("a Sandbox whose deletion was requested read %+v, want it marked with the next generation", marked)
	}
	again := marked.DeepCopy()
	if err := store.RequestDeletion(ctx, again); err != nil {
		t.Fatal(err)
	}
	if again.ResourceVersion != marked.ResourceVersion {
		t.Fatal("requesting the deletion again changed the record")
	}
	if err := store.Create(ctx, testSandbox("test-box", "", "test-template", "")); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("creating the name of a deleting Sandbox returned %v", err)
	}

	if err := store.Remove(ctx, marked); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, client.ObjectKeyFromObject(sandbox)); !apierrors.IsNotFound(err) {
		t.Fatalf("a removed Sandbox read %v", err)
	}
	if recreated := create(t, store, "test-box"); recreated.UID == sandbox.UID {
		t.Fatal("a Sandbox created under a removed one's name took its UID")
	}
}

func TestWritesMoveAVersionPastTheMirroredOne(t *testing.T) {
	store := openMigrated(t)
	put(t, store, testSandbox("test-box", firstUID, "test-template", "900000"))
	sandbox := get(t, store, testSandbox("test-box", firstUID, "", ""))
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.WriteStatus(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	if version(t, sandbox) <= 900000 {
		t.Fatalf("version %s does not follow the mirrored 900000", sandbox.ResourceVersion)
	}
}

func TestWritesNotifyTheirName(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	store := openMigrated(t)
	if err := store.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	names := make(chan types.NamespacedName, 8)
	_, stop, err := store.SubscribeNames(func(name types.NamespacedName) { names <- name })
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	sandbox := create(t, store, "test-box")
	if got := received(t, ctx, names, "create"); got.Name != "test-box" {
		t.Fatalf("create named %v", got)
	}
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	if err := store.WriteStatus(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if got := received(t, ctx, names, "status write"); got.Name != "test-box" {
		t.Fatalf("status write named %v", got)
	}
	// A write that changes nothing writes nothing, so the next name is the next write's.
	if err := store.WriteSpec(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	create(t, store, "test-box-other")
	if got := received(t, ctx, names, "second create"); got.Name != "test-box-other" {
		t.Fatalf("after a write that changed nothing, the next change named %v", got)
	}
	if err := store.RequestDeletion(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if got := received(t, ctx, names, "deletion request"); got.Name != "test-box" {
		t.Fatalf("deletion request named %v", got)
	}
	if err := store.Remove(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if got := received(t, ctx, names, "removal"); got.Name != "test-box" {
		t.Fatalf("removal named %v", got)
	}
}

func TestSpecWritesRequireExactActingIdentity(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sandbox := testSandbox("test-box", "", "test-template", "")
	if err := store.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []sandboxapi.IdentityRef{
		{Name: "agent"},
		{UID: uuid.NewString()},
		{Name: "agent", UID: uuid.Nil.String()},
		{Name: "agent", UID: "invalid"},
		{Name: "agent", UID: "{" + uuid.NewString() + "}"},
	} {
		candidate := testSandbox("other-box", "", "test-template", "")
		candidate.Spec.Identity = &ref
		if err := store.Create(ctx, candidate); err == nil {
			t.Fatalf("created with invalid pin %+v", ref)
		}
		sandbox.Spec.Identity = &ref
		if err := store.WriteSpec(ctx, sandbox); err == nil {
			t.Fatalf("updated with invalid pin %+v", ref)
		}
	}
	if got := get(t, store, sandbox); got.Spec.Identity != nil || got.ResourceVersion != sandbox.ResourceVersion {
		t.Fatal("rejected spec write changed the record")
	}
}

func TestDeleteDrainsPersistedRuntimeAssignment(t *testing.T) {
	store := openMigrated(t)
	sb := create(t, store, "route")
	sb.Spec.Running = true
	if err := store.WriteSpec(t.Context(), sb); err != nil {
		t.Fatal(err)
	}
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 7, IncarnationUID: "pod", Admission: sandboxapi.RuntimeServing}
	if err := store.WriteStatus(t.Context(), sb); err != nil {
		t.Fatal(err)
	}
	var admission string
	if err := store.db.QueryRowContext(t.Context(), `SELECT object::jsonb #>> '{status,runtimeAssignment,admission}' FROM sandbox_record WHERE uid=$1`, sb.UID).Scan(&admission); err != nil || admission != "SERVING" {
		t.Fatalf("legacy JSON admission: %q, %v", admission, err)
	}
	var assignmentGeneration int64
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation FROM runtime_assignment WHERE environment_uid=$1`, sb.UID).Scan(&assignmentGeneration); err != nil || assignmentGeneration != 7 {
		t.Fatalf("typed assignment generation after status write: %d, %v", assignmentGeneration, err)
	}
	if err := store.RequestDeletion(t.Context(), sb); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, sb).Status.RuntimeAssignment
	if got == nil || got.Generation != 8 || got.Admission != sandboxapi.RuntimeDraining || got.IncarnationUID != "pod" {
		t.Fatal(got)
	}
	var typedGeneration int64
	var typedAdmission string
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation, admission FROM runtime_assignment WHERE environment_uid=$1`, sb.UID).Scan(&typedGeneration, &typedAdmission); err != nil || typedGeneration != 8 || typedAdmission != "DRAINING" {
		t.Fatalf("typed lifecycle assignment = generation %d, admission %q, %v", typedGeneration, typedAdmission, err)
	}
}

func TestRuntimeAssignmentWritesFenceGenerationsAndRetainWithdrawal(t *testing.T) {
	store := openMigrated(t)
	sb := create(t, store, "assignment-fence")
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 7, IncarnationUID: "pod-7", Host: "10.0.0.7", ExpectedPeerURI: "spiffe://runner/7",
		Admission: sandboxapi.RuntimeServing, AcceptedBootID: "boot-7",
	}
	if err := store.WriteStatus(t.Context(), sb); err != nil {
		t.Fatal(err)
	}

	version := sb.ResourceVersion
	conflicting := get(t, store, sb)
	conflicting.Status.RuntimeAssignment.Host = "10.0.0.99"
	if err := store.WriteStatus(t.Context(), conflicting); !errors.Is(err, ErrRuntimeAssignmentChanged) {
		t.Fatalf("same-generation conflicting assignment error = %v", err)
	}
	older := get(t, store, sb)
	older.Status.RuntimeAssignment.Generation = 6
	if err := store.WriteStatus(t.Context(), older); !errors.Is(err, ErrRuntimeAssignmentChanged) {
		t.Fatalf("older assignment error = %v", err)
	}
	if got := get(t, store, sb); got.ResourceVersion != version || got.Status.RuntimeAssignment.Generation != 7 || got.Status.RuntimeAssignment.Host != "10.0.0.7" {
		t.Fatalf("rejected writes changed JSON record: %+v", got)
	}

	withdrawn := get(t, store, sb)
	withdrawn.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 8, Admission: sandboxapi.RuntimeObserveOnly}
	if err := store.WriteStatus(t.Context(), withdrawn); err != nil {
		t.Fatal(err)
	}
	var generation int64
	var incarnation, host, peer, boot sql.NullString
	var port sql.NullInt64
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation, incarnation_uid, host, port, expected_peer_uri, accepted_boot_id
		FROM runtime_assignment WHERE environment_uid=$1`, sb.UID).Scan(&generation, &incarnation, &host, &port, &peer, &boot); err != nil {
		t.Fatal(err)
	}
	if generation != 8 || incarnation.Valid || host.Valid || port.Valid || peer.Valid || boot.Valid {
		t.Fatalf("typed withdrawal = %d, %v, %v, %v, %v, %v", generation, incarnation, host, port, peer, boot)
	}

	version = withdrawn.ResourceVersion
	if err := store.WriteStatus(t.Context(), withdrawn); err != nil {
		t.Fatal(err)
	}
	if withdrawn.ResourceVersion != version {
		t.Fatalf("idempotent assignment write changed resource version from %s to %s", version, withdrawn.ResourceVersion)
	}
}

func TestRuntimeAssignmentReadersFallBackToJSONAndWritesReconcileColumns(t *testing.T) {
	store := openMigrated(t)
	sb := create(t, store, "assignment-fallback")
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 7, IncarnationUID: "pod-7", Host: "10.0.0.7", Admission: sandboxapi.RuntimeServing,
	}
	if err := store.WriteStatus(t.Context(), sb); err != nil {
		t.Fatal(err)
	}

	legacyWrite := get(t, store, sb)
	legacyWrite.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 8, IncarnationUID: "pod-8", Host: "10.0.0.8", Admission: sandboxapi.RuntimeObserveOnly,
	}
	object, err := record(legacyWrite)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE sandbox_record SET object=$2, resource_version=resource_version+1 WHERE uid=$1`, sb.UID, object); err != nil {
		t.Fatal(err)
	}

	got := get(t, store, sb)
	if got.Status.RuntimeAssignment == nil || got.Status.RuntimeAssignment.Generation != 8 || got.Status.RuntimeAssignment.Host != "10.0.0.8" {
		t.Fatalf("JSON fallback assignment = %+v", got.Status.RuntimeAssignment)
	}
	items, _, err := store.List(t.Context(), testNamespace, "", 10)
	if err != nil || len(items) != 1 || items[0].Status.RuntimeAssignment == nil || items[0].Status.RuntimeAssignment.Generation != 8 {
		t.Fatalf("list fallback assignment = %+v, %v", items, err)
	}
	if err := store.WriteStatus(t.Context(), got); err != nil {
		t.Fatalf("repair typed columns from newer JSON assignment: %v", err)
	}
	var generation int64
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation FROM runtime_assignment WHERE environment_uid=$1`, sb.UID).Scan(&generation); err != nil || generation != 8 {
		t.Fatalf("reconciled typed generation = %d, %v", generation, err)
	}
}

func TestRuntimeAssignmentReadPreservesGenerationWhenLegacyJSONDropsIt(t *testing.T) {
	store := openMigrated(t)
	sb := create(t, store, "assignment-withdrawal-fallback")
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{
		Generation: 7, IncarnationUID: "pod-7", Host: "10.0.0.7", Admission: sandboxapi.RuntimeServing,
	}
	if err := store.WriteStatus(t.Context(), sb); err != nil {
		t.Fatal(err)
	}

	legacyWrite := get(t, store, sb)
	legacyWrite.Status.RuntimeAssignment = nil
	object, err := record(legacyWrite)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE sandbox_record SET object=$2, resource_version=resource_version+1 WHERE uid=$1`, sb.UID, object); err != nil {
		t.Fatal(err)
	}

	got := get(t, store, sb)
	if got.Status.RuntimeAssignment == nil || got.Status.RuntimeAssignment.Generation != 8 || got.Status.RuntimeAssignment.IncarnationUID != "" {
		t.Fatalf("legacy field removal did not become a fenced withdrawal: %+v", got.Status.RuntimeAssignment)
	}
	if err := store.WriteStatus(t.Context(), got); err != nil {
		t.Fatalf("persist withdrawal marker: %v", err)
	}
	var generation int64
	var incarnation sql.NullString
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation, incarnation_uid FROM runtime_assignment WHERE environment_uid=$1`, sb.UID).Scan(&generation, &incarnation); err != nil || generation != 8 || incarnation.Valid {
		t.Fatalf("retained typed withdrawal = generation %d, incarnation %v, %v", generation, incarnation, err)
	}
}

func TestRuntimeAssignmentWriteRollsBackJSONWhenTypedWriteFails(t *testing.T) {
	store := openMigrated(t)
	sb := create(t, store, "assignment-transaction")
	version := sb.ResourceVersion
	if _, err := store.db.ExecContext(t.Context(), `CREATE FUNCTION reject_runtime_assignment() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'assignment write rejected'; END; $$;
		CREATE TRIGGER reject_runtime_assignment BEFORE INSERT OR UPDATE ON runtime_assignment
		FOR EACH ROW EXECUTE FUNCTION reject_runtime_assignment()`); err != nil {
		t.Fatal(err)
	}
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod", Admission: sandboxapi.RuntimeServing}
	if err := store.WriteStatus(t.Context(), sb); err == nil {
		t.Fatal("typed assignment trigger unexpectedly allowed the write")
	}
	got := get(t, store, sb)
	if got.ResourceVersion != version || got.Status.RuntimeAssignment != nil {
		t.Fatalf("failed typed update committed JSON: %+v", got)
	}
	if count := postgres.Count(t, store.db, `SELECT count(*) FROM runtime_assignment WHERE environment_uid=$1`, sb.UID); count != 0 {
		t.Fatalf("failed transaction left %d typed assignment rows", count)
	}
}

func TestWithdrawAfterLegacyWriterResumes(t *testing.T) {
	store := openMigrated(t)
	sb := create(t, store, "legacy-resume")
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 7}
	if err := store.WriteStatus(t.Context(), sb); err != nil {
		t.Fatal(err)
	}
	// The old writer only updates JSON. The typed row still records withdrawal 7.
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 8, IncarnationUID: "pod-8", Host: "10.0.0.8", Admission: sandboxapi.RuntimeObserveOnly}
	object, err := record(sb)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE sandbox_record SET object=$2, resource_version=resource_version+1 WHERE uid=$1`, sb.UID, object); err != nil {
		t.Fatal(err)
	}
	resumed := get(t, store, sb)
	resumed.Status.RuntimeAssignment = nil
	if err := store.WriteStatus(t.Context(), resumed); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, sb).Status.RuntimeAssignment; got == nil || got.Generation != 9 || got.IncarnationUID != "" {
		t.Fatalf("withdrawal after resume: %+v", got)
	}
	var generation int64
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation FROM runtime_assignment WHERE environment_uid=$1 AND incarnation_uid IS NULL`, sb.UID).Scan(&generation); err != nil || generation != 9 {
		t.Fatalf("typed withdrawal: %d, %v", generation, err)
	}
}

func TestLiveReplicaAcrossAssignmentContract(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	sb := create(t, store, "live-replica")
	sb.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod", Host: "10.0.0.1", AcceptedBootID: "boot", Admission: sandboxapi.RuntimeServing}
	if err := store.WriteStatus(ctx, sb); err != nil {
		t.Fatal(err)
	}
	if legacy := recorded(t, store.db, sb.UID); legacy.Status.RuntimeAssignment == nil {
		t.Fatal("expand replica cannot see assignment")
	}
	// Simulate the next release removing the duplicate and installing its
	// constraint atomically. Keep using this replica's existing connection pool.
	postgres.Exec(t, store.db, `UPDATE sandbox_record SET object=object::jsonb #- '{status,runtimeAssignment}';
 ALTER TABLE sandbox_record ADD CONSTRAINT runtime_assignment_only_in_columns
 CHECK ((object #> '{status,runtimeAssignment}') IS NULL)`)
	current := get(t, store, sb)
	if a := current.Status.RuntimeAssignment; a == nil || a.Generation != 1 || a.AcceptedBootID != "boot" {
		t.Fatalf("spurious withdrawal: %+v", a)
	}
	rows, _, err := store.List(ctx, testNamespace, "", 10)
	if err != nil || len(rows) != 1 || rows[0].Status.RuntimeAssignment == nil || rows[0].Status.RuntimeAssignment.AcceptedBootID != "boot" {
		t.Fatalf("assignment list across contract: %v, %v", rows, err)
	}
	if err := store.RequestDeletion(ctx, current); err != nil {
		t.Fatal(err)
	}
	if a := get(t, store, sb).Status.RuntimeAssignment; a == nil || a.Generation != 2 || a.Admission != sandboxapi.RuntimeDraining {
		t.Fatalf("delete lost assignment: %+v", a)
	}
	other := create(t, store, "after-contract")
	other.Status.RuntimeAssignment = &sandboxapi.RuntimeAssignment{Generation: 1, IncarnationUID: "next", Admission: sandboxapi.RuntimeObserveOnly}
	if err := store.WriteStatus(ctx, other); err != nil {
		t.Fatal(err)
	}
	if a := get(t, store, other).Status.RuntimeAssignment; a == nil || a.IncarnationUID != "next" {
		t.Fatalf("new assignment: %+v", a)
	}
	other.Status.RuntimeAssignment = nil
	if err := store.WriteStatus(ctx, other); err != nil {
		t.Fatal(err)
	}
	if a := get(t, store, other).Status.RuntimeAssignment; a == nil || a.Generation != 2 || a.IncarnationUID != "" {
		t.Fatalf("withdrawal: %+v", a)
	}
}
