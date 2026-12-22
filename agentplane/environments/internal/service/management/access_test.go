package management

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/createintent"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/observedstate"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/testscheme"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/service/view"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const namespace = "test-sandboxes"

// Test Sandbox UIDs: a row's UID is a UUID.
const (
	sandboxUID     = "00000000-0000-4000-8000-0000000000a1"
	otherUID       = "00000000-0000-4000-8000-0000000000a2"
	replacementUID = "00000000-0000-4000-8000-0000000000a3"
)

// sandboxRows are the Sandboxes' rows a test's Access reads and writes.
type sandboxRows struct {
	store *recordstore.Store
	db    *sql.DB
	// objects serves the other Kubernetes resources.
	objects client.WithWatch
}

// newSandboxRows records sandboxes.
func newSandboxRows(t *testing.T, sandboxes ...*sandboxapi.Sandbox) sandboxRows {
	t.Helper()
	store, db := recordstoretesting.Listening(t)
	rows := sandboxRows{store: store, db: db, objects: clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()}
	for _, sandbox := range sandboxes {
		rows.record(t, sandbox)
	}
	return rows
}

// record writes sandbox as its row's next version.
func (r sandboxRows) record(t *testing.T, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	recorded := sandbox.DeepCopy()
	recorded.ResourceVersion = ""
	recordstoretesting.Record(t, r.db, recorded)
}

func (r sandboxRows) records() recordstore.Records {
	return recordstore.Records{Objects: r.objects, Store: r.store}
}

// read is the named Sandbox's row.
func (r sandboxRows) read(t *testing.T, name string) *sandboxapi.Sandbox {
	t.Helper()
	sandbox, err := r.store.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return sandbox
}

// exists is whether the named Sandbox has a row.
func (r sandboxRows) exists(t *testing.T, name string) bool {
	t.Helper()
	_, err := r.store.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: name})
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

// replace records a Sandbox of the named one's spec with replacementUID in its place, as a delete and create by
// another writer would.
func (r sandboxRows) replace(t *testing.T, name string) {
	t.Helper()
	replacement := r.read(t, name)
	replacement.UID, replacement.Annotations = replacementUID, nil
	r.record(t, replacement)
}

// faultyRecords is Records with a test's faults: afterCreate runs once a create lands, and its error is the
// create's; beforeWriteSpec runs ahead of each spec write, and its error is the write's.
type faultyRecords struct {
	Records
	afterCreate     func(ctx context.Context, sandbox *sandboxapi.Sandbox) error
	beforeWriteSpec func(ctx context.Context, sandbox *sandboxapi.Sandbox) error
}

func (r faultyRecords) Create(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
	if err := r.Records.Create(ctx, sandbox); err != nil || r.afterCreate == nil {
		return err
	}
	return r.afterCreate(ctx, sandbox)
}

func (r faultyRecords) WriteSpec(ctx context.Context, sandbox *sandboxapi.Sandbox, change func(*sandboxapi.SandboxSpec)) error {
	if r.beforeWriteSpec != nil {
		if err := r.beforeWriteSpec(ctx, sandbox); err != nil {
			return err
		}
	}
	return r.Records.WriteSpec(ctx, sandbox, change)
}

// newAccess is Access, as the app, over rows holding sandboxes.
func newAccess(t *testing.T, sandboxes ...*sandboxapi.Sandbox) (*Access, sandboxRows) {
	t.Helper()
	rows := newSandboxRows(t, sandboxes...)
	return accessOver(t, rows, rows.records(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"}), rows
}

// accessOver is Access through records, as actor, with the Identity "agent" live.
func accessOver(t *testing.T, rows sandboxRows, records Records, actor Actor) *Access {
	t.Helper()
	access, err := New(namespace, records, agentView(t), sandboxclaims.Disabled(), actor)
	if err != nil {
		t.Fatal(err)
	}
	return access
}

func testSandbox(name, uid string, mode sandboxapi.OperatingMode) *sandboxapi.Sandbox {
	return &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name, UID: types.UID(uid),
			CreationTimestamp: metav1.NewTime(time.Date(2026, 10, 20, 1, 2, 3, 0, time.UTC)),
		},
		Spec:   sandboxapi.SandboxSpec{Template: "pod", Running: mode == sandboxapi.OperatingModeRunning},
		Status: sandboxapi.SandboxStatus{OperatingMode: mode},
	}
}

func TestCreateNamesTheIdentityAndCallerIntentAndIsIdempotent(t *testing.T) {
	access, rows := newAccess(t)
	template, err := rows.store.CreateTemplate(t.Context(), "pod-template", &templatespec.SandboxTemplateSpec{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	preset := "selected-preset"
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "created-sandbox", Template: "pod-template", Bootstrap: "echo < start",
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
	if stored.Labels[view.PresetLabel] != preset || stored.Annotations[sandboxapi.CreateIntentAnnotation] == "" {
		t.Fatalf("stored metadata = %#v", stored.ObjectMeta)
	}
	if err := rows.store.DeleteTemplate(t.Context(), template.Name, template.UID); err != nil {
		t.Fatal(err)
	}
	if _, err := rows.store.CreateTemplate(t.Context(), template.Name, &templatespec.SandboxTemplateSpec{}, nil); err != nil {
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
	rows := newSandboxRows(t)
	policy := policyservicetesting.New(t, namespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, "agent")
	access, err := New(namespace, rows.records(), policy.View(), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "created-sandbox", Template: "pod", ActingIdentityUid: identity.UID,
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

func TestCreateIntentKeepsServiceActorsAndRefusesUnpinnedReceipts(t *testing.T) {
	request := &environmentpb.CreateEnvironmentRequest{Name: "created-sandbox", Template: "pod", ActingIdentityUid: "expected-uid"}
	actor := Actor{ServiceSPIFFEID: "spiffe://agentplane/actions"}
	receipt, err := encodeCreateIntent(request, actor, "expected-uid")
	if err != nil {
		t.Fatal(err)
	}
	if !sameIntent(receipt, request, actor) {
		t.Fatal("service could not retry its create")
	}
	// Older writers stored the name inside the request and the UID alongside it.
	preCutover, err := json.Marshal(createintent.Receipt{
		Actor:       &createintent.Actor{Kind: "service", ServiceSPIFFEID: actor.ServiceSPIFFEID},
		Request:     json.RawMessage(`{"name":"created-sandbox","template":"pod","identity":"agent"}`),
		IdentityUID: "expected-uid",
	})
	if err != nil || !sameIntent(string(preCutover), request, actor) {
		t.Fatalf("failed to recover pre-cutover receipt: %v", err)
	}
	nameOnly := proto.CloneOf(request)
	nameOnly.ActingIdentityUid = ""
	if sameIntent(receipt, nameOnly, actor) {
		t.Fatal("a name-only retry adopted a receipt pinned to an Identity UID")
	}
	if sameIntent(receipt, request, Actor{ServiceSPIFFEID: "spiffe://agentplane/github-observer"}) {
		t.Fatal("another service adopted receipt")
	}
	requestJSON, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(createintent.Receipt{Caller: &createintent.Caller{Namespace: namespace, Name: "app"}, Request: requestJSON})
	if err != nil {
		t.Fatal(err)
	}
	if sameIntent(string(legacy), request, actor) {
		t.Fatal("service adopted legacy account receipt")
	}
	legacyRequestJSON, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(withoutActingIdentity(request))
	if err != nil {
		t.Fatal(err)
	}
	legacyService, err := json.Marshal(createintent.Receipt{
		Actor:   &createintent.Actor{Kind: "service", ServiceSPIFFEID: actor.ServiceSPIFFEID},
		Request: legacyRequestJSON,
	})
	if err != nil {
		t.Fatal(err)
	}
	if sameIntent(string(legacyService), request, actor) {
		t.Fatal("service adopted a receipt without its immutable Identity UID")
	}
}

func TestCreateReceiptFencesAnExactIdentityRetry(t *testing.T) {
	request := &environmentpb.CreateEnvironmentRequest{Name: "created-sandbox", Template: "pod", ActingIdentityUid: "former"}
	actor := Actor{ServiceSPIFFEID: "spiffe://agentplane/actions"}
	receipt, err := encodeCreateIntent(request, actor, "former")
	if err != nil {
		t.Fatal(err)
	}
	if !sameIntent(receipt, request, actor) {
		t.Fatal("the original UID could not recover its create receipt")
	}
	request.ActingIdentityUid = "successor"
	if sameIntent(receipt, request, actor) {
		t.Fatal("a create using the successor UID recovered the predecessor's receipt")
	}
}

func TestCreateRejectsAMissingIdentityAndInvalidRequests(t *testing.T) {
	access, _ := newAccess(t)
	for _, tc := range []struct{ identity, uid string }{{"", ""}, {"missing-agent", "missing-uid"}} {
		_, err := access.Create(context.Background(), &environmentpb.CreateEnvironmentRequest{Name: "no-identity", Template: "pod", ActingIdentityUid: tc.uid})
		if !isInvalid(err) {
			t.Fatalf("Create naming Identity %q = %v, want InvalidSandboxError", tc.identity, err)
		}
	}
	if _, err := access.Create(context.Background(), &environmentpb.CreateEnvironmentRequest{Name: "missing-uid", Template: "pod"}); !isInvalid(err) {
		t.Fatalf("Create without the selected Identity UID = %v, want InvalidSandboxError", err)
	}
	emptyPreset := ""
	nonASCIIPreset := "ašb"
	for _, request := range []*environmentpb.CreateEnvironmentRequest{
		{Name: "Upper", Template: "pod"},
		{Name: "ašb", Template: "pod"},
		{Name: "valid-name", Template: ""},
		{Name: "empty-preset", Template: "pod", Preset: &emptyPreset},
		{Name: "unicode-preset", Template: "pod", Preset: &nonASCIIPreset},
		{Name: "valid-name", Template: "pod", Bootstrap: string(make([]byte, maxBootstrapCharacters+1))},
	} {
		if _, err := access.Create(context.Background(), request); !isInvalid(err) {
			t.Errorf("Create(%q) = %v, want InvalidSandboxError", request.GetName(), err)
		}
	}
}

func TestSuspendAndPolicyUpdatesKeepUIDFenceAndWakeGeneration(t *testing.T) {
	resource := testSandbox("paused", sandboxUID, sandboxapi.OperatingModeSuspended)
	resource.Spec.Running = false
	resource.Spec.WakeGeneration = 4
	access, rows := newAccess(t, resource)

	if err := access.Suspend(context.Background(), "paused", "old-uid"); !isNotFound(err) {
		t.Fatalf("stale suspend = %v, want NotFound", err)
	}
	if err := access.Suspend(context.Background(), "paused", sandboxUID); err != nil {
		t.Fatal(err)
	}
	stored := rows.read(t, "paused")
	if stored.Spec.Running || stored.Spec.WakeGeneration != 4 {
		t.Fatalf("suspend state = running %v, generation %d", stored.Spec.Running, stored.Spec.WakeGeneration)
	}
	if err := access.SetWakeOnSend(context.Background(), "paused", "old-uid", false); !isNotFound(err) {
		t.Fatalf("stale wake policy update = %v", err)
	}
	if err := access.SetWakeOnSend(context.Background(), "paused", sandboxUID, true); err != nil {
		t.Fatal(err)
	}
	if !rows.read(t, "paused").Spec.WakeOnSend {
		t.Fatal("wake policy did not update")
	}
	if err := access.SetIdleSuspendAfter(context.Background(), "paused", sandboxUID, durationpb.New(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := rows.read(t, "paused").Spec.IdleSuspendAfter.Duration; got != 2*time.Minute {
		t.Fatalf("idle suspend duration = %v", got)
	}
	if err := access.SetIdleSuspendAfter(context.Background(), "paused", sandboxUID, nil); err != nil {
		t.Fatal(err)
	}
	if rows.read(t, "paused").Spec.IdleSuspendAfter != nil {
		t.Fatal("nil idle suspend policy did not clear field")
	}
}

func TestMutationsRefuseTeardown(t *testing.T) {
	deleting := metav1.NewTime(time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC))
	resource := testSandbox("deleting", sandboxUID, sandboxapi.OperatingModeSuspended)
	resource.DeletionTimestamp = &deleting
	access, _ := newAccess(t, resource)
	var tearingDown *SandboxTearingDownError
	if err := access.SetWakeOnSend(context.Background(), "deleting", sandboxUID, true); !errors.As(err, &tearingDown) {
		t.Fatalf("wake policy during deletion = %v", err)
	}
}

func TestDeleteChecksWakeGenerationBeforeTeardown(t *testing.T) {
	paused := testSandbox("idle", sandboxUID, sandboxapi.OperatingModeSuspended)
	paused.Spec.Running = true
	paused.Status.SuspendedBy = new(observedstate.SuspendedByIdle)
	paused.Status.SuspendedAtWakeGeneration = new(int64(3))
	paused.Spec.WakeGeneration = 3
	waking := paused.DeepCopy()
	waking.Name = "waking"
	waking.UID = otherUID
	waking.Spec.WakeGeneration++
	access, rows := newAccess(t, paused, waking)
	var running *SandboxRunningError
	if err := access.Delete(t.Context(), "waking", otherUID); !errors.As(err, &running) || rows.read(t, "waking").DeletionTimestamp != nil {
		t.Fatalf("delete after wake: %v", err)
	}
	if err := access.Delete(t.Context(), "idle", sandboxUID); err != nil || rows.read(t, "idle").DeletionTimestamp == nil {
		t.Fatalf("delete idle: %v", err)
	}
}

func TestDeleteRequiresReportedSuspensionAndUsesUIDFence(t *testing.T) {
	running := testSandbox("running", sandboxUID, sandboxapi.OperatingModeRunning)
	unknown := testSandbox("unknown", otherUID, "")
	paused := testSandbox("paused", replacementUID, sandboxapi.OperatingModeSuspended)
	access, rows := newAccess(t, running, unknown, paused)
	var runningError *SandboxRunningError
	if err := access.Delete(context.Background(), "running", sandboxUID); !errors.As(err, &runningError) {
		t.Fatalf("delete running Sandbox = %v", err)
	}
	var modeError *SandboxModeUnknownError
	if err := access.Delete(context.Background(), "unknown", otherUID); !errors.As(err, &modeError) {
		t.Fatalf("delete unknown-mode Sandbox = %v", err)
	}
	if err := access.Delete(context.Background(), "paused", "old-uid"); !isNotFound(err) {
		t.Fatalf("stale delete = %v, want NotFound", err)
	}
	if err := access.Delete(context.Background(), "paused", replacementUID); err != nil {
		t.Fatal(err)
	}
	if rows.read(t, "paused").DeletionTimestamp == nil {
		t.Fatal("the deleted Sandbox's deletion was not requested")
	}
}

func TestSpecWriteConflictRetriesAndRechecksUID(t *testing.T) {
	resource := testSandbox("replaceable", sandboxUID, sandboxapi.OperatingModeRunning)
	rows := newSandboxRows(t, resource)
	writes := 0
	access := accessOver(t, rows, faultyRecords{Records: rows.records(), beforeWriteSpec: func(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
		writes++
		if writes == 1 { // Another writer changes the spec after Access read it.
			current := rows.read(t, sandbox.Name)
			current.Spec.WakeGeneration++
			return rows.store.WriteSpec(ctx, current)
		}
		return nil
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err := access.SetWakeOnSend(context.Background(), "replaceable", sandboxUID, true); err != nil {
		t.Fatal(err)
	}
	if stored := rows.read(t, "replaceable"); writes != 2 || !stored.Spec.WakeOnSend {
		t.Fatalf("conflict retry writes=%d stored=%#v", writes, stored.Spec)
	}

	rows = newSandboxRows(t, resource)
	replaced := false
	access = accessOver(t, rows, faultyRecords{Records: rows.records(), beforeWriteSpec: func(context.Context, *sandboxapi.Sandbox) error {
		if !replaced { // The Sandbox is replaced under the same name after Access read it.
			replaced = true
			rows.replace(t, "replaceable")
		}
		return nil
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err := access.SetWakeOnSend(context.Background(), "replaceable", sandboxUID, true); !isNotFound(err) {
		t.Fatalf("mutation crossed a same-name UID replacement: %v", err)
	}
	if got := rows.read(t, "replaceable"); string(got.UID) != replacementUID || got.Spec.WakeOnSend {
		t.Fatalf("replacement changed: uid=%s spec=%#v", got.UID, got.Spec)
	}
}

func TestIdentityWriteRetriesOnTheCurrentRecord(t *testing.T) {
	resource := testSandbox("rebind", sandboxUID, sandboxapi.OperatingModeSuspended)
	resource.Status.StopStage = observedstate.StopStageStopped
	rows := newSandboxRows(t, resource)
	policy := policyservicetesting.New(t, namespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, "agent")
	writes := 0
	records := bindingRace{Records: rows.records(), before: func(ctx context.Context, sandbox *sandboxapi.Sandbox) error {
		writes++
		if writes == 1 { // A concurrent wake policy update lands after Access read the Sandbox.
			current := rows.read(t, sandbox.Name)
			current.Spec.WakeOnSend = true
			return rows.store.WriteSpec(ctx, current)
		}
		return nil
	}}
	access, err := New(namespace, records, policy.View(), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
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
	var target *SandboxNotFoundError
	return errors.As(err, &target)
}

func isConflict(err error) bool {
	var target *SandboxConflictError
	return errors.As(err, &target)
}

func isInvalid(err error) bool {
	var target *InvalidSandboxError
	return errors.As(err, &target)
}

func TestCreateRetryMatchesRecordedIntentSemantically(t *testing.T) {
	access, rows := newAccess(t)
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "unicode-sandbox", Template: "pod", Bootstrap: "echo '<b>&amp;</b> snowman ☃ 😀'",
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

	// Retries no longer need the annotation. Keep it for rollback readers.
	stored := rows.read(t, request.Name)
	annotation := stored.Annotations[sandboxapi.CreateIntentAnnotation]
	delete(stored.Annotations, sandboxapi.CreateIntentAnnotation)
	rows.record(t, stored)
	if retry, err := access.Create(t.Context(), request); err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("binary-only retry = %#v, %v", retry, err)
	}

	changed := proto.CloneOf(request)
	changed.WakeOnSend = true
	if _, err := access.Create(context.Background(), changed); !isConflict(err) {
		t.Fatalf("different request adopted name: %v", err)
	}

	stored = rows.read(t, request.Name)
	stored.Annotations = map[string]string{sandboxapi.CreateIntentAnnotation: annotation}
	rows.record(t, stored)
	for _, query := range []string{
		"UPDATE environment_create_receipt SET creator_spiffe_id='spiffe://example.org/other' WHERE environment_uid=$1",
		"DELETE FROM environment_create_receipt WHERE environment_uid=$1",
	} {
		if _, err := rows.db.ExecContext(t.Context(), query, created.GetUid()); err != nil {
			t.Fatal(err)
		}
		if _, err := access.Create(t.Context(), request); !isConflict(err) {
			t.Fatalf("annotation authorized retry after %s: %v", query, err)
		}
	}
}

// A create whose outcome the client never saw still lands; the caller's retry of it adopts that Sandbox.
func TestCreateAdoptsItsOwnUncertainCreate(t *testing.T) {
	rows := newSandboxRows(t)
	// The create lands but reports a name conflict, as a retried request whose first attempt succeeded does.
	access := accessOver(t, rows, faultyRecords{Records: rows.records(), afterCreate: func(_ context.Context, sandbox *sandboxapi.Sandbox) error {
		return apierrors.NewAlreadyExists(sandboxapi.GroupVersion.WithResource("sandboxes").GroupResource(), sandbox.Name)
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "uncertain", Template: "pod",
		Bootstrap: "echo test\x00script", InboxTags: []string{"test\x00tag"},
	}
	setCreateIdentityUID(t, access, request)
	created, err := access.Create(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	stored := rows.read(t, request.Name)
	if created.GetUid() != string(stored.UID) || stored.Spec.Bootstrap != request.Bootstrap ||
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
			rows := newSandboxRows(t)
			created := ""
			access := accessOver(t, rows, faultyRecords{Records: rows.records(), afterCreate: func(_ context.Context, sandbox *sandboxapi.Sandbox) error {
				created = string(sandbox.UID)
				if test.replace {
					rows.replace(t, sandbox.Name)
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
	rows := newSandboxRows(t)
	access := accessOver(t, rows, faultyRecords{Records: rows.records(), afterCreate: func(_ context.Context, sandbox *sandboxapi.Sandbox) error {
		recordstoretesting.Forget(t, rows.db, client.ObjectKeyFromObject(sandbox))
		return context.DeadlineExceeded
	}}, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	request := &environmentpb.CreateEnvironmentRequest{Name: "created", Template: "pod"}
	setCreateIdentityUID(t, access, request)
	target, err := access.Create(t.Context(), request)
	if target != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unreconciled uncertain write = %v, %v", target, err)
	}
}

// agentView serves the Identity "agent" that created Sandboxes act as.
func agentView(t *testing.T) *identitycache.Cache {
	t.Helper()
	policy := policyservicetesting.New(t, namespace, peertls.SandboxControllerURI)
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

func TestCheckpointRetainsIdentityUntilRetirement(t *testing.T) {
	access, rows, _, ids := claimingAccess(t, "former", "next")
	sb := rebindable(t, rows, ids["former"])
	sb.Status.RunnerCredential = &sandboxapi.RunnerCredential{PodUID: "retained"}
	sb.Status.Volumes = &sandboxapi.SandboxVolumes{State: &sandboxapi.StateBinding{Layout: templatespec.VolumeLayout{Type: templatespec.RawDiskImage, Filesystem: "ext4"}}}
	rows.record(t, sb)
	for _, target := range []*identitypb.Identity{nil, {Name: "next", Uid: ids["next"].UID}} {
		var stopped *SandboxNotStoppedError
		if err := access.SetIdentity(t.Context(), sb.Name, string(sb.UID), target); !errors.As(err, &stopped) {
			t.Fatalf("changed checkpoint Identity: %v", err)
		}
	}
	if !rows.read(t, sb.Name).Spec.Identity.Matches("former", ids["former"].UID) {
		t.Fatal("updated checkpoint binding")
	}
}

// sameIntent reports whether recorded is a create by caller of request. A receipt that does not decode is
// someone else's.
func sameIntent(recorded string, request *environmentpb.CreateEnvironmentRequest, actor Actor) bool {
	intent, original := createintent.Decode(recorded)
	return intent != nil && intent.Actor.ServiceSPIFFEID == actor.ServiceSPIFFEID &&
		intent.IdentityUID == request.GetActingIdentityUid() && proto.Equal(original, withoutActingIdentity(request))
}
