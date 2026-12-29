package management

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const namespace = "test-environments"

// Test Environment UIDs: a row's UID is a UUID.
const (
	environmentUID = "00000000-0000-4000-8000-0000000000a1"
	otherUID       = "00000000-0000-4000-8000-0000000000a2"
	replacementUID = "00000000-0000-4000-8000-0000000000a3"
)

// environmentRows are the Environments' rows a test's Access reads and writes.
type environmentRows struct {
	store *recordstore.Store
	db    *sql.DB
}

// newEnvironmentRows records environments.
func newEnvironmentRows(t *testing.T, environments ...*environmentapi.Environment) environmentRows {
	t.Helper()
	store, db := recordstoretesting.Listening(t)
	rows := environmentRows{store: store, db: db}
	for _, environment := range environments {
		rows.record(t, environment)
	}
	return rows
}

// record writes environment as its row's next version.
func (r environmentRows) record(t *testing.T, environment *environmentapi.Environment) {
	t.Helper()
	recorded := environment.DeepCopy()
	recorded.Revision = ""
	recordstoretesting.Record(t, r.db, recorded)
}

func (r environmentRows) records() recordstore.Records {
	return recordstore.Records{Store: r.store}
}

// read is the named Environment's row.
func (r environmentRows) read(t *testing.T, name string) *environmentapi.Environment {
	t.Helper()
	environment, err := r.store.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

// exists is whether the named Environment has a row.
func (r environmentRows) exists(t *testing.T, name string) bool {
	t.Helper()
	_, err := r.store.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: name})
	if err != nil && !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

// replace records an Environment of the named one's spec with replacementUID in its place, as a delete and create by
// another writer would.
func (r environmentRows) replace(t *testing.T, name string) {
	t.Helper()
	replacement := r.read(t, name)
	replacement.UID, replacement.Annotations = replacementUID, nil
	r.record(t, replacement)
}

// faultyRecords is Records with a test's faults: afterCreate runs once a create lands, and its error is the
// create's; beforeWriteSpec runs ahead of each spec write, and its error is the write's.
type faultyRecords struct {
	Records
	afterCreate     func(ctx context.Context, environment *environmentapi.Environment) error
	beforeWriteSpec func(ctx context.Context, environment *environmentapi.Environment) error
}

func (r faultyRecords) CreateWithReceipt(ctx context.Context, environment *environmentapi.Environment, caller string, request *environmentpb.CreateEnvironmentRequest) error {
	if err := r.Records.CreateWithReceipt(ctx, environment, caller, request); err != nil || r.afterCreate == nil {
		return err
	}
	return r.afterCreate(ctx, environment)
}

func (r faultyRecords) WriteSpec(ctx context.Context, environment *environmentapi.Environment, change func(*environmentapi.EnvironmentSpec)) error {
	if r.beforeWriteSpec != nil {
		if err := r.beforeWriteSpec(ctx, environment); err != nil {
			return err
		}
	}
	return r.Records.WriteSpec(ctx, environment, change)
}

// newAccess is Access, as the app, over rows holding environments.
func newAccess(t *testing.T, environments ...*environmentapi.Environment) (*Access, environmentRows) {
	t.Helper()
	rows := newEnvironmentRows(t, environments...)
	return accessOver(t, rows, rows.records(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"}), rows
}

// accessOver is Access through records, as actor, with the Identity "agent" live.
func accessOver(t *testing.T, rows environmentRows, records Records, actor Actor) *Access {
	t.Helper()
	access, err := New(namespace, records, agentView(t), environmentclaims.Disabled(), actor, time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	return access
}

func testEnvironment(name, uid string, mode environmentapi.OperatingMode) *environmentapi.Environment {
	return &environmentapi.Environment{
		Namespace: namespace, Name: name, UID: types.UID(uid),
		CreationTimestamp: metav1.NewTime(time.Date(2026, 10, 20, 1, 2, 3, 0, time.UTC)),
		Spec:              environmentapi.EnvironmentSpec{Template: "pod", Running: mode == environmentapi.OperatingModeRunning},
		Status:            environmentapi.EnvironmentStatus{OperatingMode: mode},
	}
}

func TestCreateNamesTheIdentityAndCallerIntentAndIsIdempotent(t *testing.T) {
	access, rows := newAccess(t)
	template, err := rows.store.CreateTemplate(t.Context(), "pod-template", &templatespec.EnvironmentTemplateSpec{Pod: &corev1.PodTemplateSpec{}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	preset := "selected-preset"
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "created-environment", Template: "pod-template",
		Preset: &preset, WakeOnSend: true,
		IdleSuspendAfter: durationpb.New(time.Minute), InboxTags: []string{"team-b", "team-a", "team-b"},
	}
	setCreateIdentityUID(t, access, request)
	created, err := access.Create(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	stored := rows.read(t, request.Name)
	if created.Name != request.Name || created.Uid != string(stored.UID) || created.Namespace != namespace {
		t.Fatalf("created target = %#v, recorded UID %s", created, stored.UID)
	}
	if stored.Spec.Template != request.Template || !stored.Spec.Running || !stored.Spec.WakeOnSend ||
		stored.Spec.Identity == nil || stored.Spec.Identity.Name != "agent" ||
		fmt.Sprint(stored.Spec.InboxTags) != "[team-a team-b]" || stored.Spec.IdleSuspendAfter.Duration != time.Minute {
		t.Fatalf("stored create spec = %#v", stored.Spec)
	}
	if stored.Preset == nil || *stored.Preset != preset || len(stored.Labels) != 0 || stored.Annotations[environmentapi.CreateIntentAnnotation] != "" {
		t.Fatalf("stored metadata = %#v", stored)
	}
	if err := rows.store.DeleteTemplate(t.Context(), template.Name, template.UID); err != nil {
		t.Fatal(err)
	}
	if _, err := rows.store.CreateTemplate(t.Context(), template.Name, &templatespec.EnvironmentTemplateSpec{Pod: &corev1.PodTemplateSpec{}}, nil); err != nil {
		t.Fatal(err)
	}
	retry, err := access.Create(context.Background(), request)
	if err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("same Create retry = %#v, %v", retry, err)
	}
	if got := rows.read(t, request.Name).Spec.TemplateUID; got != template.UID.String() {
		t.Fatalf("retry's template UID = %q, want %s", got, template.UID)
	}
	otherCaller := accessOver(t, rows, rows.records(), Actor{ServiceSPIFFEID: "spiffe://agentplane/github-observer"})
	if _, err := otherCaller.Create(context.Background(), request); !isConflict(err) {
		t.Fatalf("different caller adopted name: %v", err)
	}
}

func TestCreateRetryUsesItsPinnedReceiptAfterIdentityRemoval(t *testing.T) {
	rows := newEnvironmentRows(t)
	policy := policyservicetesting.New(t, namespace, peertls.EnvironmentControllerURI)
	identity := policy.CreateIdentityAndWait(t, "agent")
	access, err := New(namespace, rows.records(), policy.View(), environmentclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"}, time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "created-environment", Template: "pod", ActingIdentityUid: identity.UID,
	}
	created, err := access.Create(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	policy.DeleteIdentityAndWait(t, identity)
	if retry, err := access.Create(t.Context(), request); err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("retry with the original immutable receipt = %#v, %v; want UID %s", retry, err, created.GetUid())
	}

	successor := policy.CreateIdentityAndWait(t, identity.Name)
	rebound := proto.CloneOf(request)
	rebound.ActingIdentityUid = successor.UID
	if _, err := access.Create(t.Context(), rebound); !isConflict(err) {
		t.Fatalf("same-name successor adopted the original create receipt: %v", err)
	}
}

func TestCreateRejectsAMissingIdentityAndInvalidRequests(t *testing.T) {
	access, _ := newAccess(t)
	for _, tc := range []struct{ identity, uid string }{{"", ""}, {"missing-agent", "missing-uid"}} {
		_, err := access.Create(context.Background(), &environmentpb.CreateEnvironmentRequest{Name: "no-identity", Template: "pod", ActingIdentityUid: tc.uid})
		if !isInvalid(err) {
			t.Fatalf("Create naming Identity %q = %v, want InvalidEnvironmentError", tc.identity, err)
		}
	}
	if _, err := access.Create(context.Background(), &environmentpb.CreateEnvironmentRequest{Name: "missing-uid", Template: "pod"}); !isInvalid(err) {
		t.Fatalf("Create without the selected Identity UID = %v, want InvalidEnvironmentError", err)
	}
	emptyPreset := ""
	nonASCIIPreset := "ašb"
	for _, request := range []*environmentpb.CreateEnvironmentRequest{
		{Name: "Upper", Template: "pod"},
		{Name: "ašb", Template: "pod"},
		{Name: "valid-name", Template: ""},
		{Name: "empty-preset", Template: "pod", Preset: &emptyPreset},
		{Name: "unicode-preset", Template: "pod", Preset: &nonASCIIPreset},
	} {
		if _, err := access.Create(context.Background(), request); !isInvalid(err) {
			t.Errorf("Create(%q) = %v, want InvalidEnvironmentError", request.GetName(), err)
		}
	}
}

func TestSuspendAndPolicyUpdatesKeepUIDFenceAndWakeGeneration(t *testing.T) {
	resource := testEnvironment("paused", environmentUID, environmentapi.OperatingModeSuspended)
	resource.Spec.Running = false
	resource.Spec.WakeGeneration = 4
	access, rows := newAccess(t, resource)

	if err := access.Suspend(context.Background(), "paused", "old-uid"); !isNotFound(err) {
		t.Fatalf("stale suspend = %v, want NotFound", err)
	}
	if err := access.Suspend(context.Background(), "paused", environmentUID); err != nil {
		t.Fatal(err)
	}
	stored := rows.read(t, "paused")
	if stored.Spec.Running || stored.Spec.WakeGeneration != 4 {
		t.Fatalf("suspend state = running %v, generation %d", stored.Spec.Running, stored.Spec.WakeGeneration)
	}
	if err := access.SetWakeOnSend(context.Background(), "paused", "old-uid", false); !isNotFound(err) {
		t.Fatalf("stale wake policy update = %v", err)
	}
	if err := access.SetWakeOnSend(context.Background(), "paused", environmentUID, true); err != nil {
		t.Fatal(err)
	}
	if !rows.read(t, "paused").Spec.WakeOnSend {
		t.Fatal("wake policy did not update")
	}
	// accessOver configures a one-minute minimum.
	if err := access.SetIdleSuspendAfter(context.Background(), "paused", environmentUID, durationpb.New(time.Minute-time.Second)); !isInvalid(err) {
		t.Fatalf("idle suspend below the minimum = %v, want InvalidEnvironmentError", err)
	}
	if err := access.SetIdleSuspendAfter(context.Background(), "paused", environmentUID, durationpb.New(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := rows.read(t, "paused").Spec.IdleSuspendAfter.Duration; got != time.Minute {
		t.Fatalf("idle suspend duration = %v", got)
	}
	if err := access.SetIdleSuspendAfter(context.Background(), "paused", environmentUID, nil); err != nil {
		t.Fatal(err)
	}
	if rows.read(t, "paused").Spec.IdleSuspendAfter != nil {
		t.Fatal("nil idle suspend policy did not clear field")
	}
}

func TestMutationsRefuseTeardown(t *testing.T) {
	deleting := metav1.NewTime(time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC))
	resource := testEnvironment("deleting", environmentUID, environmentapi.OperatingModeSuspended)
	resource.DeletionTimestamp = &deleting
	access, _ := newAccess(t, resource)
	var tearingDown *EnvironmentTearingDownError
	if err := access.SetWakeOnSend(context.Background(), "deleting", environmentUID, true); !errors.As(err, &tearingDown) {
		t.Fatalf("wake policy during deletion = %v", err)
	}
}

func TestDeleteChecksWakeGenerationBeforeTeardown(t *testing.T) {
	paused := testEnvironment("idle", environmentUID, environmentapi.OperatingModeSuspended)
	paused.Spec.Running = true
	paused.Status.SuspendedBy = new(observedstate.SuspendedByIdle)
	paused.Status.SuspendedAtWakeGeneration = new(int64(3))
	paused.Spec.WakeGeneration = 3
	waking := paused.DeepCopy()
	waking.Name = "waking"
	waking.UID = otherUID
	waking.Spec.WakeGeneration++
	access, rows := newAccess(t, paused, waking)
	var running *EnvironmentRunningError
	if err := access.Delete(t.Context(), "waking", otherUID); !errors.As(err, &running) || rows.read(t, "waking").DeletionTimestamp != nil {
		t.Fatalf("delete after wake: %v", err)
	}
	if err := access.Delete(t.Context(), "idle", environmentUID); err != nil || rows.read(t, "idle").DeletionTimestamp == nil {
		t.Fatalf("delete idle: %v", err)
	}
}

func TestDeleteRequiresReportedSuspensionAndUsesUIDFence(t *testing.T) {
	running := testEnvironment("running", environmentUID, environmentapi.OperatingModeRunning)
	unknown := testEnvironment("unknown", otherUID, "")
	paused := testEnvironment("paused", replacementUID, environmentapi.OperatingModeSuspended)
	access, rows := newAccess(t, running, unknown, paused)
	var runningError *EnvironmentRunningError
	if err := access.Delete(context.Background(), "running", environmentUID); !errors.As(err, &runningError) {
		t.Fatalf("delete running Environment = %v", err)
	}
	var modeError *EnvironmentModeUnknownError
	if err := access.Delete(context.Background(), "unknown", otherUID); !errors.As(err, &modeError) {
		t.Fatalf("delete unknown-mode Environment = %v", err)
	}
	if err := access.Delete(context.Background(), "paused", "old-uid"); !isNotFound(err) {
		t.Fatalf("stale delete = %v, want NotFound", err)
	}
	if err := access.Delete(context.Background(), "paused", replacementUID); err != nil {
		t.Fatal(err)
	}
	if rows.read(t, "paused").DeletionTimestamp == nil {
		t.Fatal("the deleted Environment's deletion was not requested")
	}
}

func TestSpecWriteConflictRetriesAndRechecksUID(t *testing.T) {
	resource := testEnvironment("replaceable", environmentUID, environmentapi.OperatingModeRunning)
	rows := newEnvironmentRows(t, resource)
	writes := 0
	access := accessOver(t, rows, faultyRecords{Records: rows.records(), beforeWriteSpec: func(ctx context.Context, environment *environmentapi.Environment) error {
		writes++
		if writes == 1 { // Another writer changes the spec after Access read it.
			current := rows.read(t, environment.Name)
			current.Spec.WakeGeneration++
			return rows.store.WriteSpec(ctx, current)
		}
		return nil
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err := access.SetWakeOnSend(context.Background(), "replaceable", environmentUID, true); err != nil {
		t.Fatal(err)
	}
	if stored := rows.read(t, "replaceable"); writes != 2 || !stored.Spec.WakeOnSend {
		t.Fatalf("conflict retry writes=%d stored=%#v", writes, stored.Spec)
	}

	rows = newEnvironmentRows(t, resource)
	replaced := false
	access = accessOver(t, rows, faultyRecords{Records: rows.records(), beforeWriteSpec: func(context.Context, *environmentapi.Environment) error {
		if !replaced { // The Environment is replaced under the same name after Access read it.
			replaced = true
			rows.replace(t, "replaceable")
		}
		return nil
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err := access.SetWakeOnSend(context.Background(), "replaceable", environmentUID, true); !isNotFound(err) {
		t.Fatalf("mutation crossed a same-name UID replacement: %v", err)
	}
	if got := rows.read(t, "replaceable"); string(got.UID) != replacementUID || got.Spec.WakeOnSend {
		t.Fatalf("replacement changed: uid=%s spec=%#v", got.UID, got.Spec)
	}
}

func TestIdentityWriteRetriesOnTheCurrentRecord(t *testing.T) {
	resource := testEnvironment("rebind", environmentUID, environmentapi.OperatingModeSuspended)
	resource.Status.StopStage = observedstate.StopStageStopped
	rows := newEnvironmentRows(t, resource)
	policy := policyservicetesting.New(t, namespace, peertls.EnvironmentControllerURI)
	identity := policy.CreateIdentityAndWait(t, "agent")
	writes := 0
	records := bindingRace{Records: rows.records(), before: func(ctx context.Context, environment *environmentapi.Environment) error {
		writes++
		if writes == 1 { // A concurrent wake policy update lands after Access read the Environment.
			current := rows.read(t, environment.Name)
			current.Spec.WakeOnSend = true
			return rows.store.WriteSpec(ctx, current)
		}
		return nil
	}}
	access, err := New(namespace, records, policy.View(), environmentclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"}, time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: identity.Name, Uid: identity.UID}); err != nil {
		t.Fatal(err)
	}
	stored := rows.read(t, resource.Name)
	if writes != 2 || stored.Spec.Identity == nil || stored.Spec.Identity.Name != identity.Name || !stored.Spec.WakeOnSend {
		t.Fatalf("concurrent policy update: writes=%d spec=%+v", writes, stored.Spec)
	}
}

func isNotFound(err error) bool {
	var target *EnvironmentNotFoundError
	return errors.As(err, &target)
}

func isConflict(err error) bool {
	var target *EnvironmentConflictError
	return errors.As(err, &target)
}

func isInvalid(err error) bool {
	var target *InvalidEnvironmentError
	return errors.As(err, &target)
}

func TestRetiredLaunchFieldOnlyRecoversAnExactReceipt(t *testing.T) {
	access, rows := newAccess(t)
	request := &environmentpb.CreateEnvironmentRequest{Name: "legacy", Template: "pod"}
	setCreateIdentityUID(t, access, request)
	legacy := proto.CloneOf(request)
	// Old CreateEnvironmentRequest field 7, a length-delimited script.
	script := []byte{0x3a, 0x01, ':'}
	legacy.ProtoReflect().SetUnknown(script)
	if _, err := access.Create(t.Context(), legacy); !isInvalid(err) {
		t.Fatalf("new launch with retired field: %v", err)
	}
	created, err := access.Create(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rows.db.ExecContext(t.Context(), "UPDATE environment_create_receipt SET request_proto=request_proto || $1::bytea WHERE environment_uid=$2", script, created.GetUid()); err != nil {
		t.Fatal(err)
	}
	if retry, err := access.Create(t.Context(), legacy); err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("legacy retry = %v, %v", retry, err)
	}
	if _, err := access.Create(t.Context(), request); !isConflict(err) {
		t.Fatalf("adopted a different launch: %v", err)
	}
}

var directoryTree = templatespec.VolumeLayout{Type: templatespec.DirectoryTree}

func createVolume(t *testing.T, store *recordstore.Store, purpose volumepb.VolumePurpose, layout templatespec.VolumeLayout) uuid.UUID {
	t.Helper()
	v := recordstore.Volume{
		UID: uuid.New(), Purpose: purpose, Layout: layout,
		Kubernetes: recordstore.KubernetesVolume{StorageClass: "fast"}, CapacityBytes: 1 << 30,
	}
	if _, err := store.CreateVolume(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	pin := recordstore.ClaimPin{Namespace: namespace, Name: "claim-" + v.UID.String(), UID: uuid.NewString()}
	if err := store.PinClaim(t.Context(), v.UID, pin); err != nil {
		t.Fatal(err)
	}
	return v.UID
}

func podSpecRequest(name, workspace, harness string) *environmentpb.CreateEnvironmentRequest {
	return &environmentpb.CreateEnvironmentRequest{Name: name, Spec: &environmentpb.EnvironmentSpec{
		Workspace:       &environmentpb.WorkspaceSource{Source: &environmentpb.WorkspaceSource_VolumeUid{VolumeUid: workspace}},
		HarnessStoreUid: harness,
		Backend: &environmentpb.EnvironmentSpec_KubernetesPod{KubernetesPod: &environmentpb.KubernetesPod{
			Resources: &environmentpb.KubernetesResourceRequirements{
				Requests: &environmentpb.KubernetesResources{Cpu: "250m", Memory: "1Gi", EphemeralStorage: "2Gi"},
				Limits:   &environmentpb.KubernetesResources{Cpu: "2", Memory: "8Gi"},
			},
		}},
	}}
}

func TestCreateFromAPodSpec(t *testing.T) {
	access, rows := newAccess(t)
	workspace := createVolume(t, rows.store, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, directoryTree).String()
	harness := createVolume(t, rows.store, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, directoryTree).String()
	request := podSpecRequest("typed", workspace, harness)
	setCreateIdentityUID(t, access, request)
	created, err := access.Create(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	stored := rows.read(t, request.Name)
	if stored.Spec.Backend == nil || !proto.Equal(stored.Spec.Backend.Message().GetKubernetesPod(), request.GetSpec().GetKubernetesPod()) {
		t.Fatalf("stored backend = %+v", stored.Spec.Backend)
	}
	if stored.Spec.WorkspaceVolumeUID != workspace || stored.Spec.HarnessStoreUID != harness || stored.Status.Volumes == nil {
		t.Fatalf("stored Volumes = %+v, %+v", stored.Spec, stored.Status.Volumes)
	}
	if retry, err := access.Create(t.Context(), proto.CloneOf(request)); err != nil || !proto.Equal(retry, created) {
		t.Fatalf("exact retry = %v, %v", retry, err)
	}
	changed := proto.CloneOf(request)
	changed.GetSpec().GetKubernetesPod().Resources.Limits.Memory = "16Gi"
	if _, err := access.Create(t.Context(), changed); !isConflict(err) {
		t.Fatalf("changed resources: got %v, want conflict", err)
	}
	stored.Spec.Backend.KubernetesPod.Resources.Limits = nil
	if err := rows.store.WriteSpec(t.Context(), stored); !errors.Is(err, recordstore.ErrBackendChanged) {
		t.Fatalf("rewriting the backend: %v", err)
	}
}

func TestCreateFromAVMSpec(t *testing.T) {
	access, rows := newAccess(t)
	block := templatespec.VolumeLayout{Type: templatespec.BlockFilesystem, Filesystem: "ext4"}
	tree := createVolume(t, rows.store, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, directoryTree).String()
	disk := createVolume(t, rows.store, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, block).String()
	harness := createVolume(t, rows.store, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, directoryTree).String()
	request := podSpecRequest("typed-vm", tree, harness)
	request.Spec.Backend = &environmentpb.EnvironmentSpec_KubernetesVm{KubernetesVm: &environmentpb.KubernetesVm{}}
	setCreateIdentityUID(t, access, request)
	if _, err := access.Create(t.Context(), request); !errors.Is(err, recordstore.ErrVolumeConflict) {
		t.Fatalf("a directory tree as a VM workspace: got %v, want conflict", err)
	}
	request.Spec.Workspace.Source = &environmentpb.WorkspaceSource_VolumeUid{VolumeUid: disk}
	if _, err := access.Create(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if backend := rows.read(t, request.Name).Spec.Backend; backend == nil || backend.KubernetesVM == nil || backend.KubernetesPod != nil {
		t.Fatalf("stored backend = %+v", backend)
	}
}

func TestCreateRejectsInvalidPodSpecs(t *testing.T) {
	access, _ := newAccess(t)
	for name, change := range map[string]func(*environmentpb.CreateEnvironmentRequest){
		"template too":        func(r *environmentpb.CreateEnvironmentRequest) { r.Template = "pod" },
		"outer workspace":     func(r *environmentpb.CreateEnvironmentRequest) { r.WorkspaceVolumeUid = uuid.NewString() },
		"outer harness store": func(r *environmentpb.CreateEnvironmentRequest) { r.HarnessStoreUid = uuid.NewString() },
		"no workspace":        func(r *environmentpb.CreateEnvironmentRequest) { r.Spec.Workspace = nil },
		"no harness store":    func(r *environmentpb.CreateEnvironmentRequest) { r.Spec.HarnessStoreUid = "" },
		"no backend":          func(r *environmentpb.CreateEnvironmentRequest) { r.Spec.Backend = nil },
		"no limits":           func(r *environmentpb.CreateEnvironmentRequest) { r.Spec.GetKubernetesPod().Resources.Limits = nil },
		"unparsable quantity": func(r *environmentpb.CreateEnvironmentRequest) {
			r.Spec.GetKubernetesPod().Resources.Limits.Cpu = "two"
		},
		"negative quantity": func(r *environmentpb.CreateEnvironmentRequest) {
			r.Spec.GetKubernetesPod().Resources.Requests.Cpu = "-1"
		},
		"request over limit": func(r *environmentpb.CreateEnvironmentRequest) {
			r.Spec.GetKubernetesPod().Resources.Requests.Memory = "9Gi"
		},
	} {
		request := podSpecRequest("typed", uuid.NewString(), uuid.NewString())
		setCreateIdentityUID(t, access, request)
		change(request)
		if _, err := access.Create(t.Context(), request); !isInvalid(err) {
			t.Errorf("%s: got %v, want InvalidEnvironmentError", name, err)
		}
	}
}

func TestCreateRetryPreservesStorageReservations(t *testing.T) {
	ctx := t.Context()
	access, rows := newAccess(t)
	layout := templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
	spec := &templatespec.EnvironmentTemplateSpec{
		Pod: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "runner", VolumeMounts: []corev1.VolumeMount{{Name: "workspace", MountPath: "/workspace"}},
		}}}},
		StateVolume:     templatespec.StateVolume{Name: "state", Layout: layout},
		WorkspaceVolume: &templatespec.WorkspaceVolume{Name: "workspace", Layout: layout},
	}
	if _, err := rows.store.CreateTemplate(ctx, "storage", spec, nil); err != nil {
		t.Fatal(err)
	}
	volume := func(purpose volumepb.VolumePurpose) uuid.UUID {
		t.Helper()
		return createVolume(t, rows.store, purpose, layout)
	}
	workspace, harness := volume(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE), volume(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE)
	req := &environmentpb.CreateEnvironmentRequest{
		Name: "reserved", Template: "storage", WorkspaceVolumeUid: workspace.String(), HarnessStoreUid: harness.String(),
	}
	setCreateIdentityUID(t, access, req)
	created, err := access.Create(ctx, proto.CloneOf(req))
	if err != nil {
		t.Fatal(err)
	}
	changed := proto.CloneOf(req)
	changed.WorkspaceVolumeUid = volume(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE).String()
	if _, err := access.Create(ctx, changed); !isConflict(err) {
		t.Fatalf("changed workspace: got %v, want conflict", err)
	}
	changed = proto.CloneOf(req)
	changed.HarnessStoreUid = volume(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE).String()
	if _, err := access.Create(ctx, changed); !isConflict(err) {
		t.Fatalf("changed HarnessStore: got %v, want conflict", err)
	}
	if retry, err := access.Create(ctx, req); err != nil || !proto.Equal(retry, created) {
		t.Fatalf("exact retry = %v, %v; want %v", retry, err, created)
	}
	for _, uid := range []uuid.UUID{workspace, harness} {
		if err := rows.store.BeginVolumeDeletion(ctx, uid); !errors.Is(err, recordstore.ErrVolumeConflict) {
			t.Fatalf("deleting reserved Volume %s: got %v, want conflict", uid, err)
		}
	}
}

func TestCreateRetryMatchesRecordedIntentSemantically(t *testing.T) {
	access, rows := newAccess(t)
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "unicode-environment", Template: "pod", InboxTags: []string{"<b>&amp;</b> snowman ☃ 😀"},
	}
	setCreateIdentityUID(t, access, request)
	created, err := access.Create(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := access.Create(context.Background(), proto.CloneOf(request)); err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("identical retry with Unicode and HTML = %#v, %v", retry, err)
	}
	successor := proto.CloneOf(request)
	successor.ActingIdentityUid = "same-name-successor-uid"
	if _, err := access.Create(context.Background(), successor); !isConflict(err) {
		t.Fatalf("retry for a same-name successor Identity = %v, want conflict", err)
	}

	changed := proto.CloneOf(request)
	changed.WakeOnSend = true
	if _, err := access.Create(context.Background(), changed); !isConflict(err) {
		t.Fatalf("different request adopted name: %v", err)
	}

	for _, query := range []string{
		"UPDATE environment_create_receipt SET creator_spiffe_id='spiffe://example.org/other' WHERE environment_uid=$1",
		"DELETE FROM environment_create_receipt WHERE environment_uid=$1",
	} {
		if _, err := rows.db.ExecContext(t.Context(), query, created.GetUid()); err != nil {
			t.Fatal(err)
		}
		if _, err := access.Create(t.Context(), request); !isConflict(err) {
			t.Fatalf("authorized retry after %s: %v", query, err)
		}
	}
}

// A create whose outcome the client never saw still lands; the caller's retry of it adopts that Environment.
func TestCreateAdoptsItsOwnUncertainCreate(t *testing.T) {
	rows := newEnvironmentRows(t)
	// The create lands but reports a name conflict, as a retried request whose first attempt succeeded does.
	access := accessOver(t, rows, faultyRecords{Records: rows.records(), afterCreate: func(_ context.Context, environment *environmentapi.Environment) error {
		return recordstore.ErrNameTaken
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "uncertain", Template: "pod",
		InboxTags: []string{"test\x00tag"},
	}
	setCreateIdentityUID(t, access, request)
	created, err := access.Create(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	stored := rows.read(t, request.Name)
	if created.GetUid() != string(stored.UID) ||
		!slices.Equal(stored.Spec.InboxTags, request.InboxTags) {
		t.Fatalf("Create after a lost response = %#v, stored spec = %#v", created, stored.Spec)
	}
}

func TestCreateReturnsPersistedIdentityAcrossUncertainWritesAndReplacement(t *testing.T) {
	for _, test := range []struct {
		name      string
		uncertain bool
		replace   bool
	}{
		{name: "acknowledged write"},
		{name: "persisted write with lost acknowledgement", uncertain: true},
		{name: "same-name replacement after acknowledged write", replace: true},
		{name: "same-name replacement after uncertain write", uncertain: true, replace: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := newEnvironmentRows(t)
			created := ""
			access := accessOver(t, rows, faultyRecords{Records: rows.records(), afterCreate: func(_ context.Context, environment *environmentapi.Environment) error {
				created = string(environment.UID)
				if test.replace {
					rows.replace(t, environment.Name)
				}
				if test.uncertain {
					return context.DeadlineExceeded
				}
				return nil
			}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
			request := &environmentpb.CreateEnvironmentRequest{Name: "created", Template: "pod"}
			setCreateIdentityUID(t, access, request)
			target, err := access.Create(t.Context(), request)
			if test.uncertain && test.replace {
				if target != nil || !isConflict(err) {
					t.Fatalf("uncertain write with foreign replacement = %v, %v", target, err)
				}
				return
			}
			if err != nil || target.GetUid() != created || target.GetNamespace() != namespace || target.GetName() != "created" {
				t.Fatalf("created target = %v, %v; want UID %s", target, err, created)
			}
			if test.replace && string(rows.read(t, "created").UID) == target.GetUid() {
				t.Fatal("same-name replacement was returned as the created target")
			}
		})
	}
}

func TestCreateDoesNotInferPersistenceFromAnUncertainWrite(t *testing.T) {
	rows := newEnvironmentRows(t)
	access := accessOver(t, rows, faultyRecords{Records: rows.records(), afterCreate: func(_ context.Context, environment *environmentapi.Environment) error {
		recordstoretesting.Forget(t, rows.db, environment.Key())
		return context.DeadlineExceeded
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	request := &environmentpb.CreateEnvironmentRequest{Name: "created", Template: "pod"}
	setCreateIdentityUID(t, access, request)
	target, err := access.Create(t.Context(), request)
	if target != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unreconciled uncertain write = %v, %v", target, err)
	}
}

// agentView serves the Identity "agent" that created Environments act as.
func agentView(t *testing.T) *identitycache.Cache {
	t.Helper()
	policy := policyservicetesting.New(t, namespace, peertls.EnvironmentControllerURI)
	policy.CreateIdentityAndWait(t, "agent")
	return policy.View()
}

func setCreateIdentityUID(t *testing.T, access *Access, request *environmentpb.CreateEnvironmentRequest) {
	t.Helper()
	uid, found, err := access.identities.GetIdentityUID(t.Context(), "agent")
	if err != nil || !found || uid == "" {
		t.Fatalf("read Identity %q for create request: UID %q, found %t, error %v", "agent", uid, found, err)
	}
	request.ActingIdentityUid = uid
}

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int { return policyservicetesting.RunTests(m.Run) }))
}

func TestATemplateCreateIsRefusedUnlessItRetriesARecordedOne(t *testing.T) {
	access, rows := newAccess(t)
	request := &environmentpb.CreateEnvironmentRequest{Name: "launched", Template: "pod"}
	setCreateIdentityUID(t, access, request)
	created, err := access.Create(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	specsOnly, err := New(namespace, rows.records(), agentView(t), environmentclaims.Disabled(), access.actor, time.Minute, false)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := specsOnly.Create(t.Context(), proto.CloneOf(request)); err != nil || !proto.Equal(retry, created) {
		t.Errorf("exact retry = %v, %v, want %v", retry, err, created)
	}
	fresh := proto.CloneOf(request)
	fresh.Name = "new"
	if _, err := specsOnly.Create(t.Context(), fresh); !isInvalid(err) {
		t.Errorf("new template create: got %v, want InvalidEnvironmentError", err)
	}
}
