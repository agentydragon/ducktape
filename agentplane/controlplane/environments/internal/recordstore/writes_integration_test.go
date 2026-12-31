package recordstore

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	detailspb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/details"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func create(t *testing.T, store *Store, name string) *environmentapi.Environment {
	t.Helper()
	environment := launchable(t, store, name)
	if err := store.Create(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	return environment
}

func get(t *testing.T, store *Store, environment *environmentapi.Environment) *environmentapi.Environment {
	t.Helper()
	current, err := store.Get(t.Context(), environment.Key())
	if err != nil {
		t.Fatal(err)
	}
	return current
}

func version(t *testing.T, environment *environmentapi.Environment) uint64 {
	t.Helper()
	parsed, err := strconv.ParseUint(environment.Revision, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestCreateRecordsANewEnvironmentUnderANewUID(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	environment := launchable(t, store, "test-box")
	environment.UID, environment.Revision = firstUID, "7"
	environment.Generation = 5
	environment.Labels = map[string]string{"test.example/label": "x"}
	environment.Status.OperatingMode = environmentapi.OperatingModeRunning
	deleted := metav1.Now()
	environment.DeletionTimestamp = &deleted
	if err := store.Create(ctx, environment); err != nil {
		t.Fatal(err)
	}
	if _, err := uuid.Parse(string(environment.UID)); err != nil || environment.UID == firstUID {
		t.Fatalf("created UID %q, want a new UUID", environment.UID)
	}
	if environment.Generation != 1 || environment.CreationTimestamp.IsZero() || environment.DeletionTimestamp != nil ||
		environment.Status.OperatingMode != "" || environment.Revision == "7" || environment.Labels["test.example/label"] != "x" {
		t.Fatalf("created %+v, want generation 1, a creation time, a new version, the label and no status or deletion", environment)
	}
	if got := get(t, store, environment); got.Revision != environment.Revision || got.UID != environment.UID ||
		!got.CreationTimestamp.Equal(&environment.CreationTimestamp) {
		t.Fatalf("read %+v after creating %+v", got, environment)
	}
	if err := store.Create(ctx, launchable(t, store, "test-box")); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("creating a taken name returned %v", err)
	}
}

func TestWritesApplyOnlyToTheRecordTheCallerRead(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	environment := create(t, store, "test-box")
	stale := environment.DeepCopy()
	environment.Status.OperatingMode = environmentapi.OperatingModeRunning
	if err := store.WriteStatus(ctx, environment); err != nil {
		t.Fatal(err)
	}
	otherUID := environment.DeepCopy()
	otherUID.UID = secondUID
	missing := testEnvironment("test-box-missing", thirdUID, "1")
	for _, write := range []struct {
		name  string
		write func(context.Context, *environmentapi.Environment) error
	}{
		{"spec", store.WriteSpec}, {"status", store.WriteStatus}, {"deletion request", store.RequestDeletion}, {"removal", store.Remove},
	} {
		if err := write.write(ctx, stale.DeepCopy()); !errors.Is(err, ErrChanged) {
			t.Errorf("%s write at a stale version returned %v", write.name, err)
		}
		if err := write.write(ctx, otherUID.DeepCopy()); !errors.Is(err, ErrChanged) {
			t.Errorf("%s write of another incarnation returned %v", write.name, err)
		}
		if err := write.write(ctx, missing.DeepCopy()); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s write without a record returned %v", write.name, err)
		}
	}
	if got := get(t, store, environment); got.Revision != environment.Revision {
		t.Fatalf("refused writes moved the version from %s to %s", environment.Revision, got.Revision)
	}
}

func TestWriteSpecKeepsTheRestOfTheRecord(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	environment := create(t, store, "test-box")
	environment.Status.OperatingMode = environmentapi.OperatingModeRunning
	if err := store.WriteStatus(ctx, environment); err != nil {
		t.Fatal(err)
	}
	before := version(t, environment)
	stopped := environment.DeepCopy()
	stopped.Spec.Running = false
	stopped.Labels = map[string]string{"test.example/label": "x"}
	stopped.Status.OperatingMode = environmentapi.OperatingModeSuspended
	if err := store.WriteSpec(ctx, stopped); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, environment)
	if got.Spec.Running || got.Generation != 2 || len(got.Labels) != 0 || got.Status.OperatingMode != environmentapi.OperatingModeRunning ||
		version(t, got) <= before || got.Revision != stopped.Revision {
		t.Fatalf("after a spec change read %+v, want the spec, generation 2, the stored status and a newer version", got)
	}

	unchanged := got.DeepCopy()
	if err := store.WriteSpec(ctx, unchanged); err != nil {
		t.Fatal(err)
	}
	if unchanged.Revision != got.Revision || unchanged.Generation != 2 {
		t.Fatalf("a spec write that changed nothing made version %s, generation %d", unchanged.Revision, unchanged.Generation)
	}
}

func TestWriteStatusChangesOnlyTheStatus(t *testing.T) {
	store := openMigrated(t)
	environment := create(t, store, "test-box")
	changed := environment.DeepCopy()
	changed.Spec.WakeOnSend = true
	changed.Labels = map[string]string{"test.example/label": "x"}
	changed.Status.OperatingMode = environmentapi.OperatingModeRunning
	if err := store.WriteStatus(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, environment)
	if got.Spec.WakeOnSend || len(got.Labels) != 0 || got.Generation != 1 ||
		got.Status.OperatingMode != environmentapi.OperatingModeRunning {
		t.Fatalf("after a status write read %+v, want only the status changed", got)
	}
}

func TestADeletionRequestKeepsTheRecordUntilRemove(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	environment := create(t, store, "test-box")
	if err := store.Remove(ctx, environment.DeepCopy()); !errors.Is(err, ErrNotDeleting) {
		t.Fatalf("removing an Environment nobody deleted returned %v", err)
	}
	if err := store.RequestDeletion(ctx, environment); err != nil {
		t.Fatal(err)
	}
	marked := get(t, store, environment)
	if marked.DeletionTimestamp == nil || marked.Generation != 2 {
		t.Fatalf("an Environment whose deletion was requested read %+v, want it marked with the next generation", marked)
	}
	again := marked.DeepCopy()
	if err := store.RequestDeletion(ctx, again); err != nil {
		t.Fatal(err)
	}
	if again.Revision != marked.Revision {
		t.Fatal("requesting the deletion again changed the record")
	}
	if err := store.Create(ctx, launchable(t, store, "test-box")); !errors.Is(err, ErrNameTaken) {
		t.Fatalf("creating the name of a deleting Environment returned %v", err)
	}

	if err := store.Remove(ctx, marked); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, environment.Key()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a removed Environment read %v", err)
	}
	if recreated := create(t, store, "test-box"); recreated.UID == environment.UID {
		t.Fatal("an Environment created under a removed one's name took its UID")
	}
}

func TestWritesMoveAVersionPastTheMirroredOne(t *testing.T) {
	store := openMigrated(t)
	put(t, store, testEnvironment("test-box", firstUID, "900000"))
	environment := get(t, store, testEnvironment("test-box", firstUID, ""))
	environment.Status.OperatingMode = environmentapi.OperatingModeRunning
	if err := store.WriteStatus(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	if version(t, environment) <= 900000 {
		t.Fatalf("version %s does not follow the mirrored 900000", environment.Revision)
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

	check := func(action, want string) {
		t.Helper()
		got := channeltest.Receive(t, ctx, names, action)
		if got.Namespace != testNamespace || got.Name != want {
			t.Fatalf("%s named %v, want %s/%s", action, got, testNamespace, want)
		}
	}

	environment := create(t, store, "test-box")
	check("create", "test-box")
	environment.Status.OperatingMode = environmentapi.OperatingModeRunning
	if err := store.WriteStatus(ctx, environment); err != nil {
		t.Fatal(err)
	}
	check("status write", "test-box")
	// A write that changes nothing writes nothing, so the next name is the next write's.
	if err := store.WriteSpec(ctx, environment); err != nil {
		t.Fatal(err)
	}
	other := create(t, store, "test-box-other")
	check("second create", "test-box-other")
	if err := store.RequestDeletion(ctx, environment); err != nil {
		t.Fatal(err)
	}
	check("deletion request", "test-box")
	if err := store.Remove(ctx, environment); err != nil {
		t.Fatal(err)
	}
	check("removal", "test-box")
	if ok, err := store.ClaimController(ctx, other, "controller", time.Minute); err != nil || !ok {
		t.Fatalf("claim controller: ok=%v err=%v", ok, err)
	}
	if err := store.ReleaseController(ctx, "controller"); err != nil {
		t.Fatal(err)
	}
	check("controller release", "test-box-other")
}

func TestSpecWritesRequireExactActingIdentity(t *testing.T) {
	store := openMigrated(t)
	ctx := t.Context()
	environment := launchable(t, store, "test-box")
	if err := store.Create(ctx, environment); err != nil {
		t.Fatal(err)
	}
	pinned := environment.Spec.Identity.UID
	for _, ref := range []environmentapi.IdentityRef{
		{},
		{UID: uuid.Nil.String()},
		{UID: "invalid"},
		{UID: "{" + uuid.NewString() + "}"},
	} {
		candidate := launchable(t, store, "other-box")
		candidate.Spec.Identity = &ref
		if err := store.Create(ctx, candidate); err == nil {
			t.Fatalf("created with invalid pin %+v", ref)
		}
		environment.Spec.Identity = &ref
		if err := store.WriteSpec(ctx, environment); err == nil {
			t.Fatalf("updated with invalid pin %+v", ref)
		}
	}
	if got := get(t, store, environment); got.Spec.Identity.UID != pinned || got.Revision != environment.Revision {
		t.Fatal("rejected spec write changed the record")
	}
}

func TestDeleteDrainsPersistedRuntimeAssignment(t *testing.T) {
	store := openMigrated(t)
	environment := create(t, store, "route")
	environment.Spec.Running = true
	if err := store.WriteSpec(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	environment.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{Generation: 7, IncarnationUID: "pod", Port: environmentapi.EnvironmentRuntimeServicePort, Admission: environmentapi.RuntimeServing}
	if err := store.WriteStatus(t.Context(), environment); err != nil {
		t.Fatal(err)
	}

	var assignmentGeneration int64
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation FROM runtime_assignment WHERE environment_uid=$1`, environment.UID).Scan(&assignmentGeneration); err != nil || assignmentGeneration != 7 {
		t.Fatalf("typed assignment generation after status write: %d, %v", assignmentGeneration, err)
	}
	if err := store.RequestDeletion(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	got := get(t, store, environment).Status.RuntimeAssignment
	if got == nil || got.Generation != 8 || got.Admission != environmentapi.RuntimeDraining || got.IncarnationUID != "pod" {
		t.Fatal(got)
	}
	var typedGeneration int64
	var typedAdmission string
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation, admission FROM runtime_assignment WHERE environment_uid=$1`, environment.UID).Scan(&typedGeneration, &typedAdmission); err != nil || typedGeneration != 8 || typedAdmission != "DRAINING" {
		t.Fatalf("typed lifecycle assignment = generation %d, admission %q, %v", typedGeneration, typedAdmission, err)
	}
}

func TestRuntimeAssignmentWritesFenceGenerationsAndRetainWithdrawal(t *testing.T) {
	store := openMigrated(t)
	environment := create(t, store, "assignment-fence")
	environment.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{
		Generation: 7, IncarnationUID: "pod-7", Host: "10.0.0.7", Port: environmentapi.EnvironmentRuntimeServicePort,
		ExpectedPeerURI: "spiffe://runner/7", Admission: environmentapi.RuntimeServing, AcceptedBootID: "boot-7",
	}
	if err := store.WriteStatus(t.Context(), environment); err != nil {
		t.Fatal(err)
	}

	version := environment.Revision
	conflicting := get(t, store, environment)
	conflicting.Status.RuntimeAssignment.Host = "10.0.0.99"
	if err := store.WriteStatus(t.Context(), conflicting); !errors.Is(err, ErrRuntimeAssignmentChanged) {
		t.Fatalf("same-generation conflicting assignment error = %v", err)
	}
	older := get(t, store, environment)
	older.Status.RuntimeAssignment.Generation = 6
	if err := store.WriteStatus(t.Context(), older); !errors.Is(err, ErrRuntimeAssignmentChanged) {
		t.Fatalf("older assignment error = %v", err)
	}
	if got := get(t, store, environment); got.Revision != version || got.Status.RuntimeAssignment.Generation != 7 || got.Status.RuntimeAssignment.Host != "10.0.0.7" {
		t.Fatalf("rejected writes changed JSON record: %+v", got)
	}

	withdrawn := get(t, store, environment)
	withdrawn.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{Generation: 8, Admission: environmentapi.RuntimeObserveOnly}
	if err := store.WriteStatus(t.Context(), withdrawn); err != nil {
		t.Fatal(err)
	}
	var generation int64
	var incarnation, host, peer, boot sql.NullString
	var port sql.NullInt64
	if err := store.db.QueryRowContext(t.Context(), `SELECT generation, incarnation_uid, host, port, expected_peer_uri, accepted_boot_id
		FROM runtime_assignment WHERE environment_uid=$1`, environment.UID).Scan(&generation, &incarnation, &host, &port, &peer, &boot); err != nil {
		t.Fatal(err)
	}
	if generation != 8 || incarnation.Valid || host.Valid || port.Valid || peer.Valid || boot.Valid {
		t.Fatalf("typed withdrawal = %d, %v, %v, %v, %v, %v", generation, incarnation, host, port, peer, boot)
	}

	version = withdrawn.Revision
	if err := store.WriteStatus(t.Context(), withdrawn); err != nil {
		t.Fatal(err)
	}
	if withdrawn.Revision != version {
		t.Fatalf("idempotent assignment write changed resource version from %s to %s", version, withdrawn.Revision)
	}
}

func TestRuntimeAssignmentWriteRollsBackStatusWhenAssignmentFails(t *testing.T) {
	store := openMigrated(t)
	environment := create(t, store, "assignment-transaction")
	version := environment.Revision
	if _, err := store.db.ExecContext(t.Context(), `CREATE FUNCTION reject_runtime_assignment() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'assignment write rejected'; END; $$;
		CREATE TRIGGER reject_runtime_assignment BEFORE INSERT OR UPDATE ON runtime_assignment
		FOR EACH ROW EXECUTE FUNCTION reject_runtime_assignment()`); err != nil {
		t.Fatal(err)
	}
	environment.Status.RuntimeAssignment = &environmentapi.RuntimeAssignment{Generation: 1, IncarnationUID: "pod", Port: environmentapi.EnvironmentRuntimeServicePort, Admission: environmentapi.RuntimeServing}
	if err := store.WriteStatus(t.Context(), environment); err == nil {
		t.Fatal("typed assignment trigger unexpectedly allowed the write")
	}
	got := get(t, store, environment)
	if got.Revision != version || got.Status.RuntimeAssignment != nil {
		t.Fatalf("failed assignment update committed status: %+v", got)
	}
	if count := postgres.Count(t, store.db, `SELECT count(*) FROM runtime_assignment WHERE environment_uid=$1`, environment.UID); count != 0 {
		t.Fatalf("failed transaction left %d typed assignment rows", count)
	}
}

func TestWakeDebitCommitsOnlyWithGeneration(t *testing.T) {
	ctx := t.Context()
	store := openMigrated(t)
	box := create(t, store, "test-wake")
	if _, err := store.db.ExecContext(ctx, "CREATE TABLE debit (generation bigint PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	next := box.Spec.WakeGeneration + 1
	debit := func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO debit VALUES ($1)", next)
		return err
	}
	change := func(spec *environmentapi.EnvironmentSpec) { spec.WakeGeneration = next; spec.Running = true }
	interrupted := errors.New("interrupted after debit")
	writer := Records{Store: store, WakeDebit: func(ctx context.Context, tx *sql.Tx) error {
		if err := debit(ctx, tx); err != nil {
			return err
		}
		return interrupted
	}}
	if err := writer.WriteSpec(ctx, box.DeepCopy(), change); !errors.Is(err, interrupted) {
		t.Fatalf("interruption: %v", err)
	}
	writer.WakeDebit = debit
	stale := box.DeepCopy()
	box.Status.OperatingMode = environmentapi.OperatingModeSuspended
	if err := store.WriteStatus(ctx, box); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteSpec(ctx, stale, change); !errors.Is(err, ErrChanged) {
		t.Fatalf("stale version: %v", err)
	}
	if got := get(t, store, box); got.Spec.WakeGeneration != next-1 {
		t.Fatal("failed wake advanced generation")
	}
	if err := writer.WriteSpec(ctx, box, change); err != nil {
		t.Fatalf("retry: %v", err)
	}
	var generation int64
	if err := store.db.QueryRowContext(ctx, "SELECT generation FROM debit").Scan(&generation); err != nil || generation != get(t, store, box).Spec.WakeGeneration {
		t.Fatalf("committed debit %d: %v", generation, err)
	}
}

// withEveryDetail sets each status field the details row held: conditions and idle blockers out of name order, both
// Volume bindings, and who suspended the Environment.
func withEveryDetail(environment *environmentapi.Environment, by observedstate.SuspendedBy) *environmentapi.Environment {
	changed := environment.DeepCopy()
	backend := changed.Spec.Backend
	at := metav1.NewTime(time.Date(2026, 12, 31, 6, 0, 0, 0, time.UTC))
	changed.Status.OperatingMode = environmentapi.OperatingModeSuspended
	changed.Status.SuspendedBy = &by
	changed.Status.Conditions = []metav1.Condition{
		{Type: environmentapi.ConditionRunning, Status: metav1.ConditionFalse, ObservedGeneration: 1, LastTransitionTime: at, Reason: "Suspended", Message: "test suspension"},
		{Type: environmentapi.ConditionQuiesced, Status: metav1.ConditionTrue, ObservedGeneration: 1, LastTransitionTime: at, Reason: "Quiesced"},
	}
	changed.Status.IdleSuspendBlockers = []environmentapi.AutosuspendBlocker{
		{Reason: environmentapi.AutosuspendBlockerSetup},
		{Reason: environmentapi.AutosuspendBlockerActiveTurn, SessionID: new("test-session")},
	}
	changed.Status.Volumes = &environmentapi.EnvironmentVolumes{
		State:     &environmentapi.StateBinding{Name: "test-state-claim", UID: "test-state-claim-uid", Layout: backend.StateLayout()},
		Workspace: &environmentapi.WorkspaceBinding{Name: "test-workspace-claim", UID: "test-workspace-claim-uid", Layout: backend.WorkspaceLayout()},
	}
	return changed
}

func TestStatusReadsBackAsWritten(t *testing.T) {
	store := openMigrated(t)
	environment := create(t, store, "test-box")
	changed := withEveryDetail(environment, observedstate.SuspendedByIdle)
	if err := store.WriteStatus(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	if got := get(t, store, environment); !equality.Semantic.DeepEqual(got.Status, changed.Status) {
		t.Fatalf("read status %+v, want %+v as written", got.Status, changed.Status)
	}
}

// asOlderWriter leaves the Environment's rows as a writer without the typed columns would have written them.
func asOlderWriter(t *testing.T, store *Store, uid types.UID) {
	t.Helper()
	var raw []byte
	if err := store.db.QueryRowContext(t.Context(), `SELECT details_proto FROM environment_record_details WHERE environment_uid = $1`, uid).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var d detailspb.RecordDetails
	if err := proto.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	d.TypedColumns = false
	raw, err := proto.Marshal(&d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(t.Context(), `UPDATE environment_record_details SET details_proto = $2 WHERE environment_uid = $1`, uid, raw); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`UPDATE environment_spec SET harness_store_uid = NULL, workspace_volume_uid = NULL WHERE environment_uid = $1`,
		`UPDATE environment_lifecycle SET operating_mode = NULL, suspended_by = NULL WHERE environment_uid = $1`,
		`UPDATE environment_idle_blocker SET position = NULL WHERE environment_uid = $1`,
		`DELETE FROM environment_condition WHERE environment_uid = $1`,
		`DELETE FROM environment_volume_binding WHERE environment_uid = $1`,
	} {
		if _, err := store.db.ExecContext(t.Context(), statement, uid); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadsWhatAnOlderWriterRecorded(t *testing.T) {
	for _, by := range []observedstate.SuspendedBy{observedstate.SuspendedByRequested, observedstate.SuspendedByIdle} {
		t.Run(string(by), func(t *testing.T) {
			store := openMigrated(t)
			environment := create(t, store, "test-box")
			if err := store.WriteStatus(t.Context(), withEveryDetail(environment, by)); err != nil {
				t.Fatal(err)
			}
			want := get(t, store, environment)
			asOlderWriter(t, store, environment.UID)
			if got := get(t, store, environment); !equality.Semantic.DeepEqual(got, want) {
				t.Fatalf("read %+v from the older writer's rows, want %+v", got, want)
			}
		})
	}
}
