package management

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/service/view"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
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

type assigningClient struct {
	client.Client
	created int
}

func (c *assigningClient) Create(ctx context.Context, object client.Object, options ...client.CreateOption) error {
	if sandbox, ok := object.(*sandboxapi.Sandbox); ok {
		c.created++
		sandbox.UID = types.UID(fmt.Sprintf("created-%d", c.created))
		sandbox.CreationTimestamp = metav1.NewTime(time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC))
	}
	return c.Client.Create(ctx, object, options...)
}

func newAccess(t *testing.T, objects ...client.Object) (*Access, client.Client) {
	t.Helper()
	underlying := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(objects...).Build()
	objectsClient := &assigningClient{Client: underlying}
	access, err := New(namespace, recordstore.Records{Objects: objectsClient}, agentView(t, underlying), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	return access, objectsClient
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
	base := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	objects := &assigningClient{Client: base}
	caller := Actor{ServiceSPIFFEID: "spiffe://agentplane/app"}
	access, err := New(namespace, recordstore.Records{Objects: objects}, agentView(t, base), sandboxclaims.Disabled(), caller)
	if err != nil {
		t.Fatal(err)
	}
	preset := "selected-preset"
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "created-sandbox", Template: "pod-template", Bootstrap: "echo < start",
		Identity: "agent", Preset: &preset, WakeOnSend: true,
		IdleSuspendAfter: durationpb.New(time.Minute), InboxTags: []string{"team-b", "team-a", "team-b"},
	}
	created, err := access.Create(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != request.Name || created.Uid != "created-1" || created.Namespace != namespace {
		t.Fatalf("created target = %#v", created)
	}
	stored := &sandboxapi.Sandbox{}
	if err := objects.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: request.Name}, stored); err != nil {
		t.Fatal(err)
	}
	if stored.Spec.Template != request.Template || !stored.Spec.Running || !stored.Spec.WakeOnSend ||
		stored.Spec.Identity == nil || stored.Spec.Identity.Name != "agent" ||
		fmt.Sprint(stored.Spec.InboxTags) != "[team-a team-b]" || stored.Spec.IdleSuspendAfter.Duration != time.Minute {
		t.Fatalf("stored create spec = %#v", stored.Spec)
	}
	if stored.Labels[view.PresetLabel] != preset || stored.Annotations[sandboxapi.CreateIntentAnnotation] == "" {
		t.Fatalf("stored metadata = %#v", stored.ObjectMeta)
	}
	retry, err := access.Create(context.Background(), request)
	if err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("same Create retry = %#v, %v", retry, err)
	}
	otherCaller, err := New(namespace, recordstore.Records{Objects: objects}, agentView(t, base), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/notifications"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherCaller.Create(context.Background(), request); !isConflict(err) {
		t.Fatalf("different caller adopted name: %v", err)
	}
}

func TestCreateIntentKeepsServiceActorsAndRefusesLegacyAccountReceiptAdoption(t *testing.T) {
	request := &environmentpb.CreateEnvironmentRequest{Name: "created-sandbox", Template: "pod", Identity: "agent"}
	actor := Actor{ServiceSPIFFEID: "spiffe://agentplane/actions"}
	receipt, err := encodeCreateIntent(request, actor)
	if err != nil {
		t.Fatal(err)
	}
	if !sameIntent(receipt, request, actor) {
		t.Fatal("service could not retry its create")
	}
	if sameIntent(receipt, request, Actor{ServiceSPIFFEID: "spiffe://agentplane/notifications"}) {
		t.Fatal("another service adopted receipt")
	}
	requestJSON, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := json.Marshal(createIntent{Caller: &intentCaller{Namespace: namespace, Name: "app"}, Request: requestJSON})
	if err != nil {
		t.Fatal(err)
	}
	if sameIntent(string(legacy), request, actor) {
		t.Fatal("service adopted legacy account receipt")
	}
}

func TestCreateRejectsAMissingIdentityAndInvalidRequests(t *testing.T) {
	access, _ := newAccess(t)
	for _, identity := range []string{"", "missing-agent"} {
		_, err := access.Create(context.Background(), &environmentpb.CreateEnvironmentRequest{Name: "no-identity", Template: "pod", Identity: identity})
		if !isInvalid(err) {
			t.Fatalf("Create naming Identity %q = %v, want InvalidSandboxError", identity, err)
		}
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
	resource := testSandbox("paused", "sandbox-uid", sandboxapi.OperatingModeSuspended)
	resource.Spec.Running = false
	resource.Spec.WakeGeneration = 4
	access, objects := newAccess(t, resource)

	if err := access.Suspend(context.Background(), "paused", "old-uid"); !isNotFound(err) {
		t.Fatalf("stale suspend = %v, want NotFound", err)
	}
	if err := access.Suspend(context.Background(), "paused", "sandbox-uid"); err != nil {
		t.Fatal(err)
	}
	stored := readSandbox(t, objects, "paused")
	if stored.Spec.Running || stored.Spec.WakeGeneration != 4 {
		t.Fatalf("suspend state = running %v, generation %d", stored.Spec.Running, stored.Spec.WakeGeneration)
	}
	if err := access.SetWakeOnSend(context.Background(), "paused", "old-uid", false); !isNotFound(err) {
		t.Fatalf("stale wake policy update = %v", err)
	}
	if err := access.SetWakeOnSend(context.Background(), "paused", "sandbox-uid", true); err != nil {
		t.Fatal(err)
	}
	if !readSandbox(t, objects, "paused").Spec.WakeOnSend {
		t.Fatal("wake policy did not update")
	}
	if err := access.SetIdleSuspendAfter(context.Background(), "paused", "sandbox-uid", durationpb.New(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := readSandbox(t, objects, "paused").Spec.IdleSuspendAfter.Duration; got != 2*time.Minute {
		t.Fatalf("idle suspend duration = %v", got)
	}
	if err := access.SetIdleSuspendAfter(context.Background(), "paused", "sandbox-uid", nil); err != nil {
		t.Fatal(err)
	}
	if readSandbox(t, objects, "paused").Spec.IdleSuspendAfter != nil {
		t.Fatal("nil idle suspend policy did not clear field")
	}
}

func TestMutationsRefuseTeardown(t *testing.T) {
	deleting := metav1.NewTime(time.Now())
	resource := testSandbox("deleting", "uid-delete", sandboxapi.OperatingModeSuspended)
	resource.DeletionTimestamp = &deleting
	resource.Finalizers = []string{"test-finalizer"}
	access, _ := newAccess(t, resource)
	var tearingDown *SandboxTearingDownError
	if err := access.SetWakeOnSend(context.Background(), "deleting", "uid-delete", true); !errors.As(err, &tearingDown) {
		t.Fatalf("wake policy during deletion = %v", err)
	}
}

func TestDeleteRequiresReportedSuspensionAndUsesUIDFence(t *testing.T) {
	running := testSandbox("running", "uid-running", sandboxapi.OperatingModeRunning)
	unknown := testSandbox("unknown", "uid-unknown", "")
	paused := testSandbox("paused", "uid-paused", sandboxapi.OperatingModeSuspended)
	access, objects := newAccess(t, running, unknown, paused)
	var runningError *SandboxRunningError
	if err := access.Delete(context.Background(), "running", "uid-running"); !errors.As(err, &runningError) {
		t.Fatalf("delete running Sandbox = %v", err)
	}
	var modeError *SandboxModeUnknownError
	if err := access.Delete(context.Background(), "unknown", "uid-unknown"); !errors.As(err, &modeError) {
		t.Fatalf("delete unknown-mode Sandbox = %v", err)
	}
	if err := access.Delete(context.Background(), "paused", "old-uid"); !isNotFound(err) {
		t.Fatalf("stale delete = %v, want NotFound", err)
	}
	if err := access.Delete(context.Background(), "paused", "uid-paused"); err != nil {
		t.Fatal(err)
	}
	if err := objects.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: "paused"}, &sandboxapi.Sandbox{}); !apierrors.IsNotFound(err) {
		t.Fatalf("deleted Sandbox still exists: %v", err)
	}
}

func TestPatchConflictRetriesAndRechecksUID(t *testing.T) {
	resource := testSandbox("replaceable", "old-uid", sandboxapi.OperatingModeRunning)
	underlying := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(resource).Build()
	conflicts := &conflictOnceClient{Client: underlying}
	access, err := New(namespace, recordstore.Records{Objects: conflicts}, agentView(t, underlying), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	if err := access.SetWakeOnSend(context.Background(), "replaceable", "old-uid", true); err != nil {
		t.Fatal(err)
	}
	if conflicts.patches != 2 || !readSandbox(t, underlying, "replaceable").Spec.WakeOnSend {
		t.Fatalf("conflict retry patch count=%d stored=%#v", conflicts.patches, readSandbox(t, underlying, "replaceable").Spec)
	}

	underlying = clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(resource.DeepCopy()).Build()
	replacing := &replaceBeforeRetryClient{Client: underlying}
	access, err = New(namespace, recordstore.Records{Objects: replacing}, agentView(t, underlying), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	if err := access.SetWakeOnSend(context.Background(), "replaceable", "old-uid", true); !isNotFound(err) {
		t.Fatalf("mutation crossed a same-name UID replacement: %v", err)
	}
	if got := readSandbox(t, underlying, "replaceable"); string(got.UID) != "new-uid" || got.Spec.WakeOnSend {
		t.Fatalf("replacement changed: uid=%s spec=%#v", got.UID, got.Spec)
	}
}

func TestIdentityPatchRetriesWithCurrentResourceVersion(t *testing.T) {
	resource := testSandbox("rebind", "sandbox-uid", sandboxapi.OperatingModeSuspended)
	resource.Status.StopStage = sandboxapi.StopStageStopped
	base := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(resource).Build()
	policy := policyservicetesting.New(t, base, namespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, "agent")
	objects := &concurrentPolicyClient{Client: base}
	access, err := New(namespace, recordstore.Records{Objects: objects}, policy.View(), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: identity.Name, Uid: identity.UID}); err != nil {
		t.Fatal(err)
	}
	stored := readSandbox(t, base, resource.Name)
	if objects.patches != 2 || stored.Spec.Identity == nil || stored.Spec.Identity.Name != identity.Name || !stored.Spec.WakeOnSend {
		t.Fatalf("concurrent policy update: patches=%d spec=%+v", objects.patches, stored.Spec)
	}
}

type concurrentPolicyClient struct {
	client.Client
	patches int
}

func (c *concurrentPolicyClient) Patch(ctx context.Context, object client.Object, patch client.Patch, options ...client.PatchOption) error {
	c.patches++
	if c.patches == 1 {
		current := &sandboxapi.Sandbox{}
		if err := c.Client.Get(ctx, client.ObjectKeyFromObject(object), current); err != nil {
			return err
		}
		current.Spec.WakeOnSend = true
		if err := c.Client.Update(ctx, current); err != nil {
			return err
		}
	}
	return c.Client.Patch(ctx, object, patch, options...)
}

type conflictOnceClient struct {
	client.Client
	patches int
}

func (c *conflictOnceClient) Patch(ctx context.Context, object client.Object, patch client.Patch, options ...client.PatchOption) error {
	c.patches++
	if c.patches == 1 {
		return apierrors.NewConflict(sandboxapi.GroupVersion.WithResource("sandboxes").GroupResource(), object.GetName(), errors.New("test conflict"))
	}
	return c.Client.Patch(ctx, object, patch, options...)
}

type replaceBeforeRetryClient struct {
	client.Client
	replaced bool
}

func (c *replaceBeforeRetryClient) Patch(ctx context.Context, object client.Object, patch client.Patch, options ...client.PatchOption) error {
	if !c.replaced {
		c.replaced = true
		current := &sandboxapi.Sandbox{}
		key := client.ObjectKeyFromObject(object)
		if err := c.Client.Get(ctx, key, current); err != nil {
			return err
		}
		current.UID = "new-uid"
		if err := c.Client.Update(ctx, current); err != nil {
			return err
		}
		return apierrors.NewConflict(sandboxapi.GroupVersion.WithResource("sandboxes").GroupResource(), object.GetName(), errors.New("replacement race"))
	}
	return c.Client.Patch(ctx, object, patch, options...)
}

func readSandbox(t *testing.T, objects client.Client, name string) *sandboxapi.Sandbox {
	t.Helper()
	resource := &sandboxapi.Sandbox{}
	if err := objects.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: name}, resource); err != nil {
		t.Fatal(err)
	}
	return resource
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
	base := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	objects := &assigningClient{Client: base}
	access, err := New(namespace, recordstore.Records{Objects: objects}, agentView(t, base), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	request := &environmentpb.CreateEnvironmentRequest{
		Name: "unicode-sandbox", Template: "pod", Identity: "agent", Bootstrap: "echo '<b>&amp;</b> snowman ☃ 😀'",
	}
	created, err := access.Create(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := access.Create(context.Background(), proto.Clone(request).(*environmentpb.CreateEnvironmentRequest)); err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("identical retry with Unicode and HTML = %#v, %v", retry, err)
	}

	// The receipt is compared by meaning: a reformatted one that says the same still matches.
	stored := readSandbox(t, objects, request.Name)
	var intent map[string]any
	if err := json.Unmarshal([]byte(stored.Annotations[sandboxapi.CreateIntentAnnotation]), &intent); err != nil {
		t.Fatal(err)
	}
	reformatted, err := json.MarshalIndent(intent, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	stored.Annotations[sandboxapi.CreateIntentAnnotation] = string(reformatted)
	if err := objects.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	if retry, err := access.Create(context.Background(), request); err != nil || retry.GetUid() != created.GetUid() {
		t.Fatalf("retry against reformatted receipt = %#v, %v", retry, err)
	}

	changed := proto.Clone(request).(*environmentpb.CreateEnvironmentRequest)
	changed.WakeOnSend = true
	if _, err := access.Create(context.Background(), changed); !isConflict(err) {
		t.Fatalf("different request adopted name: %v", err)
	}

	stored = readSandbox(t, objects, request.Name)
	stored.Annotations[sandboxapi.CreateIntentAnnotation] = "not a receipt"
	if err := objects.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}
	if _, err := access.Create(context.Background(), request); !isConflict(err) {
		t.Fatalf("undecodable receipt adopted: %v", err)
	}
}

// A create whose outcome the client never saw still lands; the caller's retry of it adopts that Sandbox.
func TestCreateAdoptsItsOwnUncertainCreate(t *testing.T) {
	base := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	objects := &lostCreateClient{assigningClient: assigningClient{Client: base}}
	access, err := New(namespace, recordstore.Records{Objects: objects}, agentView(t, base), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	request := &environmentpb.CreateEnvironmentRequest{Name: "uncertain", Template: "pod", Identity: "agent"}
	created, err := access.Create(context.Background(), request)
	if err != nil || created.GetUid() != "created-1" {
		t.Fatalf("Create after a lost response = %#v, %v", created, err)
	}
}

// lostCreateClient makes the create land but reports it as a name conflict, as a retried request whose first
// attempt succeeded does.
type lostCreateClient struct {
	assigningClient
}

func (c *lostCreateClient) Create(ctx context.Context, object client.Object, options ...client.CreateOption) error {
	if err := c.assigningClient.Create(ctx, object, options...); err != nil {
		return err
	}
	return apierrors.NewAlreadyExists(sandboxapi.GroupVersion.WithResource("sandboxes").GroupResource(), object.GetName())
}

func TestListTemplates(t *testing.T) {
	access, _ := newAccess(t,
		&sandboxapi.SandboxTemplate{ObjectMeta: metav1.ObjectMeta{Name: "z-template", Namespace: namespace}},
		&sandboxapi.SandboxTemplate{ObjectMeta: metav1.ObjectMeta{Name: "a-template", Namespace: namespace}})
	names, err := access.ListTemplates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(names) != "[a-template z-template]" {
		t.Fatalf("templates = %v", names)
	}
}

type createOutcomeClient struct {
	client.Client
	outcome func(context.Context, client.Object) error
}

func (c *createOutcomeClient) Create(ctx context.Context, object client.Object, options ...client.CreateOption) error {
	if err := c.Client.Create(ctx, object, options...); err != nil {
		return err
	}
	return c.outcome(ctx, object)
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
			underlying := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
			assigning := &assigningClient{Client: underlying}
			objects := &createOutcomeClient{Client: assigning}
			objects.outcome = func(ctx context.Context, object client.Object) error {
				if test.replace {
					if err := underlying.Delete(ctx, object); err != nil {
						return err
					}
					replacement := object.DeepCopyObject().(*sandboxapi.Sandbox)
					replacement.ResourceVersion = ""
					replacement.UID = "replacement-uid"
					replacement.Annotations = nil
					if err := underlying.Create(ctx, replacement); err != nil {
						return err
					}
				}
				if test.uncertain {
					return context.DeadlineExceeded
				}
				return nil
			}
			access, err := New(namespace, recordstore.Records{Objects: objects}, agentView(t, underlying), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
			if err != nil {
				t.Fatal(err)
			}
			target, err := access.Create(t.Context(), &environmentpb.CreateEnvironmentRequest{Name: "created", Template: "pod", Identity: "agent"})
			if test.uncertain && test.replace {
				if target != nil || !isConflict(err) {
					t.Fatalf("uncertain write with foreign replacement = %v, %v", target, err)
				}
				return
			}
			if err != nil || target.GetUid() != "created-1" || target.GetNamespace() != namespace || target.GetName() != "created" {
				t.Fatalf("created target = %v, %v", target, err)
			}
			if test.replace {
				stored := &sandboxapi.Sandbox{}
				if err := underlying.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: "created"}, stored); err != nil {
					t.Fatal(err)
				}
				if string(stored.UID) == target.GetUid() {
					t.Fatal("same-name replacement was returned as the created target")
				}
			}
		})
	}
}

func TestCreateDoesNotInferPersistenceFromAnUncertainWrite(t *testing.T) {
	underlying := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	objects := &createOutcomeClient{Client: &assigningClient{Client: underlying}}
	objects.outcome = func(ctx context.Context, object client.Object) error {
		if err := underlying.Delete(ctx, object); err != nil {
			return err
		}
		return context.DeadlineExceeded
	}
	access, err := New(namespace, recordstore.Records{Objects: objects}, agentView(t, underlying), sandboxclaims.Disabled(), Actor{ServiceSPIFFEID: "spiffe://agentplane/app"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := access.Create(t.Context(), &environmentpb.CreateEnvironmentRequest{Name: "created", Template: "pod", Identity: "agent"})
	if target != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unreconciled uncertain write = %v, %v", target, err)
	}
}

// agentView is an Identity view of PolicyService over objects, which serves the Identity "agent" that created Sandboxes act as.
func agentView(t *testing.T, objects client.WithWatch) *identitycache.Cache {
	t.Helper()
	policy := policyservicetesting.New(t, objects, namespace, peertls.SandboxControllerURI)
	policy.CreateIdentityAndWait(t, "agent")
	return policy.View()
}

func TestMain(m *testing.M) { os.Exit(policyservicetesting.RunTests(m.Run)) }
