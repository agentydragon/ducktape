package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	discoveryNamespace = "test-envs"

	sandboxName  = "workspace"
	executionUID = "service-account-uid-current"

	// A Sandbox row's UID is a UUID.
	sandboxUID            = "00000000-0000-4000-8000-000000000001"
	otherSandboxUID       = "00000000-0000-4000-8000-000000000002"
	deletingSandboxUID    = "00000000-0000-4000-8000-000000000003"
	replacementSandboxUID = "00000000-0000-4000-8000-000000000004"

	delegatedIdentityName = "delegated-agent"
)

// testObjects are a namespace's objects: its Sandboxes as rows, and every other kind in a fake API server.
type testObjects struct {
	// objects serves every kind but Sandboxes.
	objects client.WithWatch
	rows    *recordstore.Store
	db      *sql.DB
}

// readerWithObjects records each Sandbox among objects as its row and serves the rest from a fake API server.
func readerWithObjects(t *testing.T, objects ...client.Object) testObjects {
	t.Helper()
	rows, db := recordstoretesting.Listening(t)
	// The fake client implements API field selection through explicit indexes.
	builder := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).
		WithIndex(&corev1.ServiceAccount{}, "metadata.name", func(object client.Object) []string { return []string{object.GetName()} })
	var sandboxes []*sandboxapi.Sandbox
	for _, object := range objects {
		if sandbox, ok := object.(*sandboxapi.Sandbox); ok {
			sandboxes = append(sandboxes, sandbox)
		} else {
			builder.WithObjects(object)
		}
	}
	recorded := testObjects{objects: builder.Build(), rows: rows, db: db}
	for _, sandbox := range sandboxes {
		recorded.record(t, sandbox)
	}
	return recorded
}

// record writes sandbox as its row's next version, as another writer would, and sets sandbox's UID and resource
// version to the row's.
func (o testObjects) record(t *testing.T, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	sandbox.ResourceVersion = ""
	recordstoretesting.Record(t, o.db, sandbox)
}

// sandbox is the named Sandbox's row.
func (o testObjects) sandbox(t *testing.T, name string) *sandboxapi.Sandbox {
	t.Helper()
	sandbox, err := o.rows.Get(t.Context(), types.NamespacedName{Namespace: discoveryNamespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return sandbox
}

// forget deletes the named Sandbox's row, as its removal does.
func (o testObjects) forget(t *testing.T, name string) {
	t.Helper()
	recordstoretesting.Forget(t, o.db, types.NamespacedName{Namespace: discoveryNamespace, Name: name})
}

// records are the rows as resume reads and writes them, with every other kind from objects.
func (o testObjects) records() recordstore.Records {
	return recordstore.Records{Objects: o.objects, Store: o.rows}
}

// options are options with the rows as the Sandbox records.
func (o testObjects) options(options Options) Options {
	options.Records = o.rows
	options.MinimumIdleSuspendAfter = time.Minute
	return options
}

// reading is o with every kind but Sandboxes read through objects, which wraps o's.
func (o testObjects) reading(objects client.WithWatch) testObjects {
	o.objects = objects
	return o
}

// newPolicy serves the Identities the test creates and the service reads.
func newPolicy(t *testing.T) *policyservicetesting.Fixture {
	t.Helper()
	return policyservicetesting.New(t, discoveryNamespace, peertls.SandboxControllerURI)
}

func discoveryLifecycle(t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, wakeServiceCallers []string) *resume.Manager {
	t.Helper()
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: policy.View(),
		WakeServiceCallers: wakeServiceCallers,
	})
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

// newService is the service over policy's Identity view with a lifecycle manager over another view of it.
func newService(t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, catalog runtimeconfig.Catalog, options Options) *Service {
	t.Helper()
	service, err := New(discoveryNamespace, objects.objects, policy.View(), catalog, discoveryLifecycle(t, policy, objects, nil), objects.options(options))
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func serveDiscovery(t *testing.T, objects testObjects, catalog runtimeconfig.Catalog) environmentpb.EnvironmentServiceClient {
	t.Helper()
	rpc, _ := serveDiscoveryWithDelegation(t, objects, catalog, nil)
	return rpc
}

// serveDiscoveryWithDelegation also returns the delegated Identity: created through PolicyService, and acted as by
// the Sandbox, when delegatedMethods is non-nil.
func serveDiscoveryWithDelegation(
	t *testing.T,
	objects testObjects,
	catalog runtimeconfig.Catalog,
	delegatedMethods []string,
) (environmentpb.EnvironmentServiceClient, auth.Identity) {
	return serveDiscoveryWithOptions(t, newPolicy(t), objects, catalog, delegatedMethods, nil)
}

func fixtureCallers() Callers {
	return Callers{Readers: []string{peertls.ActionsURI, peertls.GitHubObserverURI}, Managers: []string{peertls.ActionsURI}, Launchers: []string{peertls.RuntimeProxyURI}}
}

func fixtureMethods(t *testing.T) auth.Methods {
	t.Helper()
	methods, err := fixtureCallers().Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	return methods
}

func serveFixture(t *testing.T, methods auth.Methods, register func(*grpc.Server)) grpc.ClientConnInterface {
	return grpcmethods.ServeTLS(t, peertls.SandboxControllerURI, methods, register,
		peertls.ActionsURI, peertls.RuntimeProxyURI, peertls.GitHubObserverURI, peertls.AppURI)
}

func serveDiscoveryWithOptions(t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, catalog runtimeconfig.Catalog, delegatedMethods []string, wakeServiceCallers []string) (environmentpb.EnvironmentServiceClient, auth.Identity) {
	t.Helper()
	var delegated auth.Identity
	if delegatedMethods != nil {
		delegated = configureDelegatedIdentity(t, policy, objects, sandboxName, delegatedIdentityName)
	}
	identities := policy.View()
	service, err := New(discoveryNamespace, objects.objects, identities, catalog, discoveryLifecycle(t, policy, objects, wakeServiceCallers), objects.options(Options{
		Claims:          sandboxclaims.Disabled(),
		ServiceManagers: sets.New(peertls.ActionsURI), ServiceLaunchers: sets.New(peertls.RuntimeProxyURI),
	}))
	if err != nil {
		t.Fatal(err)
	}
	methods := fixtureMethods(t)
	if delegatedMethods != nil {
		methods, err = methods.WithServiceDelegation(delegatedMethods, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities)
		if err != nil {
			t.Fatal(err)
		}
	}
	return environmentpb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) })), delegated
}

// serveDiscoveryWithComponentReader is serveDiscoveryWithPolicy over a new PolicyService.
func serveDiscoveryWithComponentReader(t *testing.T, objects testObjects, catalog runtimeconfig.Catalog, wakeServiceCallers []string) environmentpb.EnvironmentServiceClient {
	t.Helper()
	return serveDiscoveryWithPolicy(t, newPolicy(t), objects, catalog, wakeServiceCallers)
}

// serveDiscoveryWithPolicy reads Identities and workload registrations from policy.
func serveDiscoveryWithPolicy(t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, catalog runtimeconfig.Catalog, wakeServiceCallers []string) environmentpb.EnvironmentServiceClient {
	t.Helper()
	service, err := New(discoveryNamespace, objects.objects, policy.View(), catalog, discoveryLifecycle(t, policy, objects, wakeServiceCallers), objects.options(Options{
		Claims:         sandboxclaims.Disabled(),
		ServiceReaders: sets.New(peertls.ActionsURI), ServiceManagers: sets.New(peertls.ActionsURI), ServiceLaunchers: sets.New(peertls.RuntimeProxyURI),
		WorkloadInspector: policy.WorkloadLifecycle(t), RegistrationWatch: policy.Policy(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return environmentpb.NewEnvironmentServiceClient(serveFixture(t, fixtureMethods(t), func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) }))
}

func configureDelegatedIdentity(t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, sandboxName, identityName string) auth.Identity {
	t.Helper()
	sandbox := objects.sandbox(t, sandboxName)
	identity := policy.CreateIdentityAndWait(t, identityName)
	sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: identity.Name, UID: identity.UID}
	objects.record(t, sandbox)
	return identity
}

func sandboxObject(uid types.UID) *sandboxapi.Sandbox {
	return &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: discoveryNamespace, Name: sandboxName, UID: uid},
		Spec: sandboxapi.SandboxSpec{
			Template: "runner-vm", Running: true, ResumePolicy: &sandboxapi.ResumePolicy{AllowOwnServiceAccount: true},
		},
		Status: sandboxapi.SandboxStatus{OperatingMode: sandboxapi.OperatingModeRunning},
	}
}

func executionAccountObject(sandboxUID types.UID) *corev1.ServiceAccount {
	controller := true
	return &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace,
		Name:      sandboxName,
		UID:       executionUID,
		OwnerReferences: []metav1.OwnerReference{{
			APIVersion: sandboxapi.GroupVersion.String(), Kind: "Sandbox", Name: sandboxName,
			UID: sandboxUID, Controller: &controller,
		}},
	}}
}

func baseReader(t *testing.T) testObjects {
	t.Helper()
	sandbox := sandboxObject(sandboxUID)
	return readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID))
}

// Simulate a newly created Identity visible only after waiting for the Policy watch.
type pendingIdentityView struct {
	auth.IdentityUIDReader
	identity auth.Identity
}

func (v pendingIdentityView) LookupUID(string) (auth.Identity, bool, error) {
	return auth.Identity{}, false, nil
}

func (v pendingIdentityView) WaitForUID(ctx context.Context, uid string) (auth.Identity, error) {
	if _, ok := ctx.Deadline(); !ok || uid != v.identity.UID {
		return auth.Identity{}, context.DeadlineExceeded
	}
	return v.identity, nil
}

func TestRebindWaitsForNewIdentityBeforeCheckingRunningSandbox(t *testing.T) {
	objects := baseReader(t)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "new-agent")
	view := pendingIdentityView{policy.View(), identity}
	service, err := New(discoveryNamespace, objects.objects, view, runtimeconfig.Catalog{}, discoveryLifecycle(t, policy, objects, nil), objects.options(Options{
		Claims: sandboxclaims.Disabled(), ServiceManagers: sets.New(peertls.ActionsURI),
	}))
	if err != nil {
		t.Fatal(err)
	}
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, fixtureMethods(t), func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) }))
	request := &environmentpb.SetEnvironmentIdentityRequest{EnvironmentUid: sandboxUID, ActingIdentityUid: proto.String(identity.UID)}
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected running Sandbox rejection after Identity propagation, got %v", err)
	}
}

func TestIdentityChangeRequiresManagerAndCurrentSandbox(t *testing.T) {
	resource := sandboxObject(sandboxUID)
	resource.Spec.Running = false
	resource.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	resource.Status.StopStage = observedstate.StopStageStopped
	objects := readerWithObjects(t, resource, executionAccountObject(sandboxUID))
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "test-agent")
	rpc, _ := serveDiscoveryWithOptions(t, policy, objects, runtimeconfig.Catalog{}, nil, nil)
	request := &environmentpb.SetEnvironmentIdentityRequest{
		EnvironmentUid:    sandboxUID,
		ActingIdentityUid: proto.String(identity.UID),
	}
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.GitHubObserverURI), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted caller = %v", err)
	}
	stale := proto.CloneOf(request)
	stale.EnvironmentUid = "00000000-0000-4000-8000-000000000099"
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), stale); status.Code(err) != codes.NotFound {
		t.Fatalf("stale target = %v", err)
	}
	withoutUID := proto.CloneOf(request)
	withoutUID.ActingIdentityUid = proto.String("")
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), withoutUID); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("name-only binding = %v, want InvalidArgument", err)
	}
	wrongUID := proto.CloneOf(request)
	wrongUID.ActingIdentityUid = proto.String("same-name-successor-uid")
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), wrongUID); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("stale selected Identity UID = %v, want InvalidArgument", err)
	}
	selected := &environmentpb.SetEnvironmentIdentityRequest{EnvironmentUid: sandboxUID, ActingIdentityUid: proto.String(identity.UID)}
	mixed := proto.CloneOf(selected)
	mixed.ProtoReflect().SetUnknown([]byte{0x12, 0x01, 0x61})
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), mixed); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("retired identity name: %v", err)
	}
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), selected); err != nil {
		t.Fatal(err)
	}
	selected.ActingIdentityUid = proto.String("")
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), selected); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty selector: %v", err)
	}
	stored := objects.sandbox(t, sandboxName)
	if stored.Spec.Identity == nil || stored.Spec.Identity.Name != "test-agent" {
		t.Fatalf("saved identity = %v", stored.Spec.Identity)
	}
	request.ActingIdentityUid = nil
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), request); err != nil {
		t.Fatal(err)
	}
	if stored := objects.sandbox(t, sandboxName); stored.Spec.Identity != nil {
		t.Fatalf("clear identity = %v", stored.Spec.Identity)
	}
}

func TestIdentityRecordIsOnlyTheCurrentSandboxsRegistration(t *testing.T) {
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}
	request := &environmentpb.GetEnvironmentIdentityRecordRequest{EnvironmentUid: target.GetUid()}
	for _, test := range []struct {
		name string
		// holder is the UID of the Sandbox the registration is for, which acts as identity; empty registers nothing.
		holder, identity string
		expected         string
	}{
		{name: "no retained record"},
		{name: "current Sandbox", holder: sandboxUID, identity: "review-agent", expected: "review-agent"},
		{name: "prior Sandbox of the name", holder: "00000000-0000-4000-8000-000000000099", identity: "old-agent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			objects := readerWithObjects(t, sandboxObject(sandboxUID), executionAccountObject(sandboxUID))
			policy := policyservicetesting.NewWithEnvironmentWriter(t, discoveryNamespace)
			if test.holder != "" {
				identity := policy.CreateIdentityAndWait(t, test.identity)
				if _, err := policy.WorkloadLifecycle(t).Ensure(t.Context(), requester.Request{
					Owner:   requester.ForSandbox(discoveryNamespace, sandboxName, types.UID(test.holder)),
					Subject: registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)},
				}); err != nil {
					t.Fatal(err)
				}
			}
			rpc := serveDiscoveryWithPolicy(t, policy, objects, runtimeconfig.Catalog{}, nil)
			got, err := rpc.GetEnvironmentIdentityRecord(serviceContext(t, peertls.ActionsURI), request)
			if err != nil || got.GetIdentity().GetName() != test.expected {
				t.Fatalf("identity record = %v, %v; want %q", got, err, test.expected)
			}
			ctx, cancel := context.WithTimeout(serviceContext(t, peertls.ActionsURI), 15*time.Second)
			defer cancel()
			stream, err := rpc.WatchEnvironmentIdentityRecord(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			current, err := stream.Recv()
			if err != nil || !proto.Equal(current, got) {
				t.Fatalf("watched subject %v, want %v: %v", current, got, err)
			}
			if test.expected != "" {
				if err := policy.WorkloadLifecycle(t).Revoke(ctx, requester.ForSandbox(discoveryNamespace, sandboxName, types.UID(sandboxUID))); err != nil {
					t.Fatal(err)
				}
				if empty, err := stream.Recv(); err != nil || empty.Identity != nil {
					t.Fatalf("after revocation: %v %v", empty, err)
				}
			}
			stale := proto.CloneOf(request)
			stale.EnvironmentUid = "00000000-0000-4000-8000-000000000099"
			if _, err := rpc.GetEnvironmentIdentityRecord(serviceContext(t, peertls.ActionsURI), stale); status.Code(err) != codes.NotFound {
				t.Fatalf("stale target = %v", err)
			}
		})
	}
}

func serviceContext(t *testing.T, uri string) context.Context {
	t.Helper()
	return grpcmethods.Caller(t.Context(), uri)
}

func delegatedServiceContext(t *testing.T, uri string, identity auth.Identity) context.Context {
	t.Helper()
	return grpcmethods.WithActionDelegation(t, serviceContext(t, uri), identity)
}

func serveIdentityDiscovery(
	t *testing.T,
	policy *policyservicetesting.Fixture,
	objects testObjects,
	catalog runtimeconfig.Catalog,
	readers sets.Set[string],
) environmentpb.EnvironmentServiceClient {
	t.Helper()
	return serveIdentityDiscoveryWithLifecycle(t, policy, objects, catalog, readers, discoveryLifecycle(t, policy, objects, nil))
}

func serveIdentityDiscoveryWithLifecycle(
	t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, catalog runtimeconfig.Catalog,
	readers sets.Set[string], manager *resume.Manager,
) environmentpb.EnvironmentServiceClient {
	t.Helper()
	identities := policy.View()
	service, err := New(discoveryNamespace, objects.objects, identities, catalog, manager, objects.options(Options{Claims: sandboxclaims.Disabled(), ServiceReaders: readers}))
	if err != nil {
		t.Fatal(err)
	}
	methods, err := fixtureMethods(t).WithServiceDelegation(
		[]string{
			environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
			environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName,
		},
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}},
		identities,
	)
	if err != nil {
		t.Fatal(err)
	}
	connection := serveFixture(t, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	})
	return environmentpb.NewEnvironmentServiceClient(connection)
}

func TestIdentityEnvironmentReadsFollowSandboxBindingWithoutActorPrivileges(t *testing.T) {
	first := sandboxObject(sandboxUID)
	first.Spec.Identity = &sandboxapi.IdentityRef{Name: "agent"}
	second := sandboxObject(otherSandboxUID)
	second.Name = "other"
	second.Spec.Identity = &sandboxapi.IdentityRef{Name: "other-agent"}
	secondAccount := executionAccountObject(second.UID)
	secondAccount.Name = second.Name
	secondAccount.OwnerReferences[0].Name = second.Name
	objects := readerWithObjects(t, first, executionAccountObject(first.UID), second, secondAccount)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "agent")
	other := policy.CreateIdentityAndWait(t, "other-agent")
	first.Spec.Identity.UID, second.Spec.Identity.UID = identity.UID, other.UID
	objects.record(t, first)
	objects.record(t, second)
	// The Action actor is a direct broad reader. Its component grant must not cross the delegation
	// boundary to the effective Identity.
	rpc := serveIdentityDiscovery(t, policy, objects, runtimeconfig.Catalog{}, sets.New(peertls.ActionsURI))
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	listed, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].GetName() != sandboxName {
		t.Fatalf("Identity list = %+v; want only the Sandbox bound to agent", listed.Items)
	}
	descriptor := listed.Items[0]
	if descriptor.GetExecutionAccount() != nil || descriptor.GetActions().GetResumeEligibility() != nil || descriptor.GetActions().GetResumeToken() != "" ||
		descriptor.GetActions().GetAutomaticWake() != environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_AVAILABLE {
		t.Fatalf("Identity descriptor inherited account or lifecycle authority: %+v", descriptor)
	}
	if _, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: descriptor.GetUid()}); err != nil {
		t.Fatalf("Identity GetEnvironment own Sandbox: %v", err)
	}
	if _, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: string(second.UID)}); status.Code(err) != codes.NotFound {
		t.Fatalf("Identity GetEnvironment other Identity Sandbox = %v, want NotFound", err)
	}
	// An earlier incarnation cannot act for the Environment or pass delegated admission.
	if _, err := rpc.GetEnvironment(delegatedServiceContext(t, peertls.ActionsURI, auth.Identity{Name: "agent", UID: "agent-uid-old"}), &environmentpb.GetEnvironmentRequest{EnvironmentUid: descriptor.GetUid()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("replaced Identity UID GetEnvironment = %v, want PermissionDenied", err)
	}

	replacement := policy.ReplaceIdentityAndWait(t, identity)
	replacementContext := delegatedServiceContext(t, peertls.ActionsURI, replacement)
	if _, err := rpc.GetEnvironment(replacementContext, &environmentpb.GetEnvironmentRequest{EnvironmentUid: descriptor.GetUid()}); status.Code(err) != codes.NotFound {
		t.Fatalf("same-name successor GetEnvironment = %v, want NotFound", err)
	}
	listed, err = rpc.ListEnvironments(replacementContext, &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(listed.GetItems()) != 0 {
		t.Fatalf("same-name successor list = %v, %v; want no Environments", listed, err)
	}

	// A direct service reader keeps its broad inventory grant.
	direct, err := rpc.ListEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(direct.Items) != 2 {
		t.Fatalf("direct component reader list = %+v, %v; want both Sandboxes", direct, err)
	}
}

func TestNameDiscoveryReturnsNewUIDAndExactReadStillFencesReplacement(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	ctx := serviceContext(t, peertls.ActionsURI)
	if _, err := rpc.GetEnvironmentByName(ctx, &environmentpb.GetEnvironmentByNameRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty name lookup = %v, want InvalidArgument", err)
	}
	request := &environmentpb.GetEnvironmentByNameRequest{Name: sandboxName}
	first, err := rpc.GetEnvironmentByName(ctx, request)
	if err != nil || first.GetUid() != sandboxUID {
		t.Fatalf("initial name lookup = %v, %v; want UID %s", first, err, sandboxUID)
	}
	objects.forget(t, sandboxName)
	objects.record(t, sandboxObject(replacementSandboxUID))
	exact := &environmentpb.GetEnvironmentRequest{EnvironmentUid: first.GetUid()}
	if _, err := rpc.GetEnvironment(ctx, exact); status.Code(err) != codes.NotFound {
		t.Fatalf("exact read without namespace after replacement = %v, want NotFound", err)
	}
	second, err := rpc.GetEnvironmentByName(ctx, request)
	if err != nil || second.GetUid() != replacementSandboxUID {
		t.Fatalf("lookup after replacement = %v, %v; want UID %s", second, err, replacementSandboxUID)
	}
	exact.EnvironmentUid = replacementSandboxUID
	got, err := rpc.GetEnvironment(ctx, exact)
	if err != nil || got.GetName() != second.GetName() || got.GetUid() != second.GetUid() {
		t.Fatalf("exact read = %v, %v; want %s/%s", got, err, second.GetName(), second.GetUid())
	}
}

func TestWorkloadSVIDInventoryAllowsZeroAndMultipleSandboxAttachments(t *testing.T) {
	const credentialID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, count := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("attachments=%d", count), func(t *testing.T) {
			objects := readerWithObjects(t)
			policyFixture := newPolicy(t)
			identity := policyFixture.CreateIdentityAndWait(t, "agent")
			uri := policyFixture.RegisterStandingWorkload(t, identity, workloadid.ID{
				Namespace: discoveryNamespace, Name: "standing-agent", CredentialID: credentialID,
			})
			unbound := sandboxObject(sandboxUID)
			objects.record(t, unbound)
			for i := range count {
				sandbox := sandboxObject("")
				sandbox.Name = fmt.Sprintf("workspace-%d", i)
				sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: identity.Name, UID: identity.UID}
				objects.record(t, sandbox)
			}
			identities := policyFixture.View()
			service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, discoveryLifecycle(t, policyFixture, objects, nil), objects.options(Options{Claims: sandboxclaims.Disabled()}))
			if err != nil {
				t.Fatal(err)
			}
			svids := policyFixture.SVIDResolver(t, []string{discoveryNamespace}, identities)
			methods, err := Callers{}.Methods(svids)
			if err != nil {
				t.Fatal(err)
			}
			connection := grpcmethods.ServeTLS(t, peertls.SandboxControllerURI, methods, func(server *grpc.Server) {
				environmentpb.RegisterEnvironmentServiceServer(server, service)
			}, uri)
			rpc := environmentpb.NewEnvironmentServiceClient(grpcmethods.AsCaller(connection, uri))
			listed, err := rpc.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 10})
			if err != nil || len(listed.GetItems()) != count {
				t.Fatalf("direct Identity list = %+v, %v; want %d attachments", listed, err, count)
			}
			for _, item := range listed.GetItems() {
				if _, err := rpc.GetEnvironment(t.Context(), &environmentpb.GetEnvironmentRequest{EnvironmentUid: item.GetUid()}); err != nil {
					t.Fatalf("direct Identity GetEnvironment: %v", err)
				}
				named, err := rpc.GetEnvironmentByName(t.Context(), &environmentpb.GetEnvironmentByNameRequest{Name: item.GetName()})
				if err != nil || named.GetName() != item.GetName() || named.GetUid() != item.GetUid() || named.GetExecutionAccount() != nil {
					t.Fatalf("direct Identity lookup = %v, %v; want exact target and no execution account", named, err)
				}
			}
			_, missing := rpc.GetEnvironmentByName(t.Context(), &environmentpb.GetEnvironmentByNameRequest{Name: "missing"})
			_, foreign := rpc.GetEnvironmentByName(t.Context(), &environmentpb.GetEnvironmentByNameRequest{Name: unbound.Name})
			if status.Code(missing) != codes.NotFound || !proto.Equal(status.Convert(foreign).Proto(), status.Convert(missing).Proto()) {
				t.Fatalf("direct Identity lookup of missing and unbound Sandboxes = %v, %v; want same NotFound status", missing, foreign)
			}
			// A workload registration acts as the Identity, so PolicyService would refuse to delete it.
			policyFixture.DeleteOutOfBandAndWait(t, identity)
			_, admission := rpc.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 10})
			if status.Code(admission) != codes.Unauthenticated {
				t.Fatalf("deleted Identity admission = %v, want Unauthenticated", admission)
			}
		})
	}
}

func TestManagementRequiresDirectGrantedServiceAndFencesTarget(t *testing.T) {
	objects := baseReader(t)
	policy := newPolicy(t)
	rpc, _ := serveDiscoveryWithOptions(t, policy, objects, runtimeconfig.Catalog{}, nil, nil)
	// An Identity that exists, as no Identity grants management.
	delegated := policy.CreateIdentityAndWait(t, delegatedIdentityName)
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}
	request := &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: target.GetUid(), WakeOnSend: true}
	if _, err := rpc.SetEnvironmentWakeOnSend(serviceContext(t, peertls.GitHubObserverURI), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service without management authority: got %v", err)
	}
	if _, err := rpc.SetEnvironmentWakeOnSend(delegatedServiceContext(t, peertls.ActionsURI, delegated), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity delegation reached a mutation method without an Identity grant: got %v", err)
	}
	stale := proto.CloneOf(request)
	stale.EnvironmentUid = "00000000-0000-4000-8000-000000000099"
	if _, err := rpc.SetEnvironmentWakeOnSend(serviceContext(t, peertls.ActionsURI), stale); status.Code(err) != codes.NotFound {
		t.Fatalf("stale target: got %v", err)
	}
	if _, err := rpc.SetEnvironmentWakeOnSend(serviceContext(t, peertls.ActionsURI), request); err != nil {
		t.Fatal(err)
	}
	stored := objects.sandbox(t, sandboxName)
	if !stored.Spec.WakeOnSend {
		t.Fatal("authorized mutation was not applied")
	}
}

func TestActionLauncherGrantDoesNotConferGeneralManagement(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	origin := &environmentpb.EnvironmentLaunchOrigin{Caller: &identitypb.ServiceAccount{Namespace: discoveryNamespace, Name: sandboxName}, ActionGroup: "orchestration_v1"}
	request := &environmentpb.CreateEnvironmentRequest{Name: "created", Template: "test", LaunchOrigin: origin}
	if _, err := rpc.CreateEnvironment(serviceContext(t, peertls.ActionsURI), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("manager supplied broker origin: %v", err)
	}
	if _, err := rpc.CreateEnvironment(serviceContext(t, peertls.RuntimeProxyURI), &environmentpb.CreateEnvironmentRequest{Name: "created", Template: "test"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("launcher omitted broker origin: %v", err)
	}
	if _, err := rpc.SuspendEnvironment(serviceContext(t, peertls.RuntimeProxyURI), &environmentpb.SuspendEnvironmentRequest{EnvironmentUid: sandboxUID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("launcher suspended environment: %v", err)
	}
}

func TestActionLauncherOriginRequiresExactlyOneCompleteCaller(t *testing.T) {
	objects := readerWithObjects(t)
	policy := newPolicy(t)
	policy.CreateIdentityAndWait(t, "test-agent")
	rpc, _ := serveDiscoveryWithOptions(t, policy, objects, runtimeconfig.Catalog{}, nil, nil)
	for name, origin := range map[string]*environmentpb.EnvironmentLaunchOrigin{
		"both":           {Caller: &identitypb.ServiceAccount{Namespace: discoveryNamespace, Name: "test-launcher"}, CallerIdentity: &identitypb.Identity{Name: "test-launcher", Uid: "test-launcher-uid"}, ActionGroup: "orchestration_v1"},
		"missing UID":    {CallerIdentity: &identitypb.Identity{Name: "test-launcher"}, ActionGroup: "orchestration_v1"},
		"missing name":   {CallerIdentity: &identitypb.Identity{Uid: "test-launcher-uid"}, ActionGroup: "orchestration_v1"},
		"missing caller": {ActionGroup: "orchestration_v1"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := rpc.CreateEnvironment(serviceContext(t, peertls.RuntimeProxyURI), &environmentpb.CreateEnvironmentRequest{Name: "identity-launched", Template: "test", LaunchOrigin: origin})
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("invalid launch origin result = %v", err)
			}
		})
	}
}

func TestManagementRejectsUnrepresentableDuration(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}
	tooLarge := &durationpb.Duration{Seconds: 315576000000}
	_, err := rpc.SetEnvironmentIdleSuspend(serviceContext(t, peertls.ActionsURI), &environmentpb.SetEnvironmentIdleSuspendRequest{EnvironmentUid: target.GetUid(), IdleSuspendAfter: tooLarge})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unrepresentable duration: got %v", err)
	}
	_, err = rpc.CreateEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.CreateEnvironmentRequest{Name: "overflow", Template: "runner-vm", IdleSuspendAfter: tooLarge})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unrepresentable create duration: got %v", err)
	}
}

func TestManagementTemplatesNeedManagerOrLauncherGrant(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	if _, err := rpc.ListEnvironmentTemplates(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.ListEnvironmentTemplatesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ungranted service listed templates: %v", err)
	}
}

func TestDirectComponentReaderListAndGetReturnTheExecutionAccountIdentity(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	listed, err := rpc.ListEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 {
		t.Fatalf("ListEnvironments returned %d items, want 1: %+v", len(listed.Items), listed)
	}
	item := listed.Items[0]
	if item.GetName() != sandboxName || item.GetUid() != sandboxUID {
		t.Fatalf("environment handle = %s/%s", item.GetName(), item.GetUid())
	}
	if item.ExecutionAccount.GetAccount().GetNamespace() != discoveryNamespace || item.ExecutionAccount.GetAccount().GetName() != sandboxName || item.ExecutionAccount.GetUid() != executionUID {
		t.Fatalf("execution account = %+v", item.ExecutionAccount)
	}
	got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: item.GetUid()})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetUid() != sandboxUID || got.GetExecutionAccount().GetUid() != executionUID {
		t.Fatalf("GetEnvironment returned UID/account %q / %+v", got.GetUid(), got.GetExecutionAccount())
	}
	if got.GetActions().GetResumeEligibility().GetState() != environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED ||
		got.GetActions().GetResumeEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT ||
		got.GetActions().GetResumeToken() != "" {
		t.Fatalf("component reader inherited workload resume eligibility = %+v", got.GetActions().GetResumeEligibility())
	}
	if got.GetActions().GetWakeGeneration() != 0 {
		t.Fatalf("read-only component discovery changed wake generation: %d", got.GetActions().GetWakeGeneration())
	}
	unchanged := objects.sandbox(t, sandboxName)
	if !unchanged.Spec.Running || unchanged.Spec.WakeGeneration != 0 {
		t.Fatalf("discovery changed Sandbox desired state: running=%t generation=%d", unchanged.Spec.Running, unchanged.Spec.WakeGeneration)
	}
}

func TestRevalidateDescriptorRefreshesIdentityAfterSameUIDChange(t *testing.T) {
	objects := baseReader(t)
	service := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{Claims: sandboxclaims.Disabled()})
	descriptor := &environmentpb.EnvironmentDescriptor{
		Name:         sandboxName,
		Uid:          sandboxUID,
		IdentityName: proto.String("old-agent"),
	}
	resource := objects.sandbox(t, sandboxName)
	resource.Spec.Identity = &sandboxapi.IdentityRef{Name: "new-agent"}
	objects.record(t, resource)
	if visible, err := service.revalidateDescriptor(t.Context(), descriptor, environmentCaller{}, true); err != nil || !visible || descriptor.GetIdentityName() != "new-agent" {
		t.Fatalf("revalidated identity = %q, visible %t, error %v; want new-agent", descriptor.GetIdentityName(), visible, err)
	}
	resource = objects.sandbox(t, sandboxName)
	resource.Spec.Identity = nil
	objects.record(t, resource)
	if visible, err := service.revalidateDescriptor(t.Context(), descriptor, environmentCaller{}, true); err != nil || !visible || descriptor.IdentityName != nil {
		t.Fatalf("revalidated unbound identity = %q, visible %t, error %v; want absent", descriptor.GetIdentityName(), visible, err)
	}
}

func TestInventoryReaderDoesNotGrantServiceResumeAuthority(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Spec.WakeGeneration = 7
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	sandbox.Status.StopStage = observedstate.StopStageStopped
	by := observedstate.SuspendedByIdle
	sandbox.Status.SuspendedBy = &by
	sandbox.Status.SuspendedAtWakeGeneration = proto.Int64(7)
	objects := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID))
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	ctx := serviceContext(t, peertls.ActionsURI)
	listed, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 1})
	if err != nil || len(listed.GetItems()) != 1 {
		t.Fatalf("ListEnvironments = %+v, %v", listed, err)
	}
	descriptor := listed.Items[0]
	_, err = rpc.ResumeEnvironment(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.ResumeEnvironmentRequest{
		EnvironmentUid: descriptor.GetUid(),
		ResumeToken: lifecycle.NewResumeToken(&lifecycle.Target{
			Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID,
		}, 7),
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service without operator role ResumeEnvironment = %v, want PermissionDenied", err)
	}
	current, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: descriptor.GetUid()})
	if err != nil || current.GetActions().GetWakeGeneration() != 7 || current.GetActions().GetResumeToken() != "" {
		t.Fatalf("GetEnvironment after refused resume = %+v, %v", current, err)
	}
	if current.GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_NOT_READY {
		t.Fatalf("resume acceptance invented readiness: %+v", current.GetObservedState().GetReadiness())
	}
}

func TestDiscoveryReportsResumeDenialAndReadinessFactsWithoutEffects(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Spec.ResumePolicy = &sandboxapi.ResumePolicy{AllowOwnServiceAccount: false}
	objects := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID))
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}
	got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: target.GetUid(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_NOT_READY ||
		got.GetObservedState().GetReadiness().GetReason() != "ReadyConditionUnavailable" {
		t.Fatalf("current readiness descriptor = %+v", got.GetObservedState().GetReadiness())
	}
	if got.GetActions().GetResumeEligibility().GetState() != environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED ||
		got.GetActions().GetResumeEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT || got.GetActions().GetResumeToken() != "" {
		t.Fatalf("denied resume facts = eligibility %+v token=%q", got.GetActions().GetResumeEligibility(), got.GetActions().GetResumeToken())
	}
	unchanged := objects.sandbox(t, sandboxName)
	if !unchanged.Spec.Running || unchanged.Spec.WakeGeneration != 0 {
		t.Fatalf("discovery changed Sandbox desired state: running=%t generation=%d", unchanged.Spec.Running, unchanged.Spec.WakeGeneration)
	}
}

func TestComponentReaderDoesNotInheritOtherServiceWakeAuthority(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Spec.WakeOnSend = true
	sandbox.Spec.ResumePolicy = &sandboxapi.ResumePolicy{AllowOwnServiceAccount: false}
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	sandbox.Status.StopStage = observedstate.StopStageStopped
	objects := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID))
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, []string{peertls.GitHubObserverURI})
	got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: sandboxUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetActions().GetAutomaticWake() != environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_AVAILABLE {
		t.Fatalf("component reader inherited another service automatic wake = %s", got.GetActions().GetAutomaticWake())
	}
	if got.GetActions().GetResumeEligibility().GetState() != environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED ||
		got.GetActions().GetResumeEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT ||
		got.GetActions().GetResumeToken() != "" {
		t.Fatalf("explicit resume projection = %+v token=%q, want policy denial and no token", got.GetActions().GetResumeEligibility(), got.GetActions().GetResumeToken())
	}
	unchanged := objects.sandbox(t, sandboxName)
	if !unchanged.Spec.Running || unchanged.Spec.WakeGeneration != 0 {
		t.Fatalf("wake assessment changed Sandbox desired state: running=%t generation=%d", unchanged.Spec.Running, unchanged.Spec.WakeGeneration)
	}
}

func TestGetReturnsTheCanonicalSandboxAndCurrentPodProjection(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	createdAt := metav1.NewTime(time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC))
	sandbox.CreationTimestamp = createdAt
	sandbox.Spec.Bootstrap = "echo initialized"
	sandbox.Spec.WakeOnSend = true
	sandbox.Spec.IdleSuspendAfter = &metav1.Duration{Duration: 3 * time.Minute}
	sandbox.Labels = map[string]string{"agentplane.allegedly.works/preset": "gpu-workbench"}
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "vm-launcher", UID: "pod-uid-current"}
	sandbox.Status.Conditions = []metav1.Condition{{
		Type: sandboxapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "RuntimeReady",
		Message: "Environment Runtime is accepting work", LastTransitionTime: createdAt,
	}}
	suspendedBy := observedstate.SuspendedByIdle
	sandbox.Status.SuspendedBy = &suspendedBy
	idleSuspendAt := metav1.NewTime(createdAt.Add(5 * time.Minute))
	sandbox.Status.IdleSuspendAt = &idleSuspendAt
	sessionID := "session-123"
	sandbox.Status.IdleSuspendBlockers = []sandboxapi.AutosuspendBlocker{
		{Reason: sandboxapi.AutosuspendBlockerActiveTurn, SessionID: &sessionID},
		{Reason: sandboxapi.AutosuspendBlockerBootstrap},
	}
	controller := true
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: discoveryNamespace, Name: "vm-launcher", UID: "pod-uid-current",
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "kubevirt.io/v1", Kind: "VirtualMachineInstance", Name: "vm", UID: "vmi-uid", Controller: &controller,
			}},
		},
		Spec:   corev1.PodSpec{NodeName: "worker-a"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.42"},
	}
	objects := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID), pod)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}
	got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetObservedState().GetCreatedAt().AsTime() != createdAt.Time || got.GetConfiguration().GetBinding().GetBootstrap() != sandbox.Spec.Bootstrap || got.GetConfiguration().GetPreset() != "gpu-workbench" {
		t.Fatalf("creation/binding/preset projection = %v / %v / %q", got.GetObservedState().GetCreatedAt(), got.GetConfiguration().GetBinding(), got.GetConfiguration().GetPreset())
	}
	if got.GetKubernetesDiagnostics().GetPod().GetUid() != "pod-uid-current" || got.GetKubernetesDiagnostics().GetPod().GetNodeName() != "worker-a" || got.GetKubernetesDiagnostics().GetPod().GetStatus().AsMap()["phase"] != "Running" ||
		len(got.GetKubernetesDiagnostics().GetPod().GetOwnerReferences()) != 1 || !got.GetKubernetesDiagnostics().GetPod().GetOwnerReferences()[0].GetController() {
		t.Fatalf("current Pod projection = %v", got.GetKubernetesDiagnostics().GetPod())
	}
	incarnation, ok := got.GetKubernetesDiagnostics().GetRecordStatus().AsMap()["incarnation"].(map[string]any)
	if !ok || incarnation["uid"] != "pod-uid-current" {
		t.Fatalf("raw Sandbox status = %v", got.GetKubernetesDiagnostics().GetRecordStatus())
	}
	if got.GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_READY ||
		got.GetObservedState().GetPhase() != environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_RUNNING || got.GetObservedState().GetSuspendedBy() != "Idle" ||
		got.GetConfiguration().GetIdleSuspendAfter().AsDuration() != 3*time.Minute || got.GetObservedState().GetIdleSuspendAt().AsTime() != idleSuspendAt.Time {
		t.Fatalf("Sandbox status projection = %v", got)
	}
	if len(got.GetObservedState().GetAutosuspendBlockers()) != 2 || got.GetObservedState().GetAutosuspendBlockers()[0].GetSessionId() != sessionID {
		t.Fatalf("autosuspend blockers = %v", got.GetObservedState().GetAutosuspendBlockers())
	}
	if _, err := rpc.GetEnvironment(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign caller GetEnvironment error = %v, want NotFound", err)
	}
}

func TestGetDoesNotProjectAReplacedPodWithTheSameName(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "runner", UID: "pod-uid-expected"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-replacement",
	}}
	rpc := serveDiscoveryWithComponentReader(t, readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID), pod), runtimeconfig.Catalog{}, nil)
	got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: sandboxUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetKubernetesDiagnostics().GetPod() != nil || got.GetObservedState().GetRuntimeIncarnationUid() != "pod-uid-expected" {
		t.Fatalf("replacement Pod was projected as current: Pod=%v incarnationUID=%q", got.GetKubernetesDiagnostics().GetPod(), got.GetObservedState().GetRuntimeIncarnationUid())
	}
}

func TestDelegatedIdentityReadsUseLiveBindingAndTargetUIDFences(t *testing.T) {
	rpc, effective := serveDiscoveryWithDelegation(t, baseReader(t), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	})
	ctx := delegatedServiceContext(t, peertls.ActionsURI, effective)

	listed, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].GetUid() != sandboxUID {
		t.Fatalf("delegated ListEnvironments returned %+v, want the effective caller's current Sandbox", listed.Items)
	}
	got, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: listed.Items[0].GetUid()})
	if err != nil {
		t.Fatal(err)
	}
	if got.GetExecutionAccount() != nil {
		t.Fatalf("delegated Identity GetEnvironment exposed a ServiceAccount account: %+v", got.GetExecutionAccount())
	}
	if got.GetActions().GetResumeEligibility() != nil {
		t.Fatalf("Identity read inherited ServiceAccount lifecycle authority: %+v", got.GetActions().GetResumeEligibility())
	}

	for _, target := range []*identitypb.EnvironmentTarget{
		{Namespace: discoveryNamespace, Name: sandboxName, Uid: "00000000-0000-4000-8000-000000000099"},
	} {
		if _, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.NotFound {
			t.Errorf("delegated GetEnvironment target %+v error = %v, want NotFound", target, err)
		}
	}

	// An admitted service without a reader role cannot borrow Identity inventory access.
	if _, err := rpc.GetEnvironment(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: listed.Items[0].GetUid()}); status.Code(err) != codes.NotFound {
		t.Fatalf("service without reader role received environment access: %v", err)
	}
}

func TestDelegatedDiscoveryRejectsUntrustedActorAndReplacedCallerUID(t *testing.T) {
	rpc, effective := serveDiscoveryWithDelegation(t, baseReader(t), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	})
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}
	for _, test := range []struct {
		name string
		ctx  context.Context
		code codes.Code
	}{
		{
			name: "untrusted actor",
			ctx:  delegatedServiceContext(t, peertls.AppURI, effective),
			code: codes.PermissionDenied,
		},
		{
			name: "replaced effective Identity UID",
			ctx:  delegatedServiceContext(t, peertls.ActionsURI, auth.Identity{Name: delegatedIdentityName, UID: "old-identity-uid"}),
			code: codes.PermissionDenied,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := rpc.GetEnvironment(test.ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != test.code {
				t.Fatalf("GetEnvironment error = %v, want %s", err, test.code)
			}
		})
	}
}

func TestDelegatedDiscoveryRequiresOneValidEnvelopeAndAnOptedInMethod(t *testing.T) {
	methods := []string{
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	}
	rpc, effective := serveDiscoveryWithDelegation(t, baseReader(t), runtimeconfig.Catalog{}, methods)
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}
	valid := delegatedServiceContext(t, peertls.ActionsURI, effective)
	validMetadata, _ := metadata.FromOutgoingContext(valid)
	encodedEnvelope := validMetadata.Get(auth.DelegationMetadataKey)[0]
	for _, test := range []struct {
		name string
		ctx  context.Context
	}{
		{
			name: "missing envelope",
			ctx:  metadata.NewOutgoingContext(t.Context(), metadata.Pairs("authorization", "Agentplane-Delegated retired-actions")),
		},
		{
			name: "malformed envelope",
			ctx: metadata.NewOutgoingContext(serviceContext(t, peertls.ActionsURI), metadata.Pairs(
				auth.DelegationMetadataKey, "\x00",
			)),
		},
		{
			name: "repeated envelope",
			ctx: metadata.NewOutgoingContext(serviceContext(t, peertls.ActionsURI), metadata.Pairs(
				auth.DelegationMetadataKey, encodedEnvelope,
				auth.DelegationMetadataKey, encodedEnvelope,
			)),
		},
		{
			name: "bearer mode with envelope",
			ctx: metadata.NewOutgoingContext(t.Context(), metadata.Pairs(
				"authorization", "Bearer retired-account",
				auth.DelegationMetadataKey, encodedEnvelope,
			)),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := rpc.GetEnvironment(test.ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.Unauthenticated {
				t.Fatalf("GetEnvironment error = %v, want Unauthenticated", err)
			}
		})
	}

	listOnly, _ := serveDiscoveryWithDelegation(t, baseReader(t), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
	})
	if _, err := listOnly.GetEnvironment(valid, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated GetEnvironment without method opt-in error = %v, want PermissionDenied", err)
	}
	if _, err := rpc.ResumeEnvironment(valid, &environmentpb.ResumeEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated reads granted resume without method opt-in: %v", err)
	}
}

func TestGetUsesTheSameNotFoundForMissingAndUnauthorizedTargets(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	var want *status.Status
	for _, test := range []struct {
		name   string
		uri    string
		target *identitypb.EnvironmentTarget
	}{
		{name: "missing name", uri: peertls.GitHubObserverURI, target: &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: "missing", Uid: "00000000-0000-4000-8000-000000000099"}},
		{name: "foreign caller", uri: peertls.GitHubObserverURI, target: &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: sandboxName, Uid: sandboxUID}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := rpc.GetEnvironment(serviceContext(t, test.uri), &environmentpb.GetEnvironmentRequest{EnvironmentUid: test.target.GetUid()})
			got := status.Convert(err)
			if got.Code() != codes.NotFound {
				t.Fatalf("GetEnvironment status = %v, want NotFound", got)
			}
			if want == nil {
				want = got
			} else if !proto.Equal(want.Proto(), got.Proto()) {
				t.Fatalf("GetEnvironment status for %s = %v, want the same status as missing name: %v", test.name, got, want)
			}
		})
	}
}

func TestGetRejectsStaleAndDeletingSandboxIncarnations(t *testing.T) {
	for _, test := range []struct {
		name       string
		sandbox    *sandboxapi.Sandbox
		requested  string
		wantListed int
		wantGet    bool
	}{
		{name: "stale UID", sandbox: sandboxObject(sandboxUID), requested: "00000000-0000-4000-8000-000000000099", wantListed: 1},
		{name: "deleting Sandbox", sandbox: deletingSandbox(), requested: sandboxUID, wantListed: 1, wantGet: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := readerWithObjects(t, test.sandbox, executionAccountObject(test.sandbox.UID))
			rpc := serveDiscoveryWithComponentReader(t, reader, runtimeconfig.Catalog{}, nil)
			_, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
				EnvironmentUid: test.requested,
			})
			if test.wantGet {
				if err != nil {
					t.Fatalf("GetEnvironment error = %v, want broad-reader visibility during deletion", err)
				}
			} else if status.Code(err) != codes.NotFound {
				t.Fatalf("GetEnvironment error = %v, want NotFound", err)
			}
			listed, err := rpc.ListEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.Items) != test.wantListed {
				t.Fatalf("ListEnvironments returned %d items, want %d: %+v", len(listed.Items), test.wantListed, listed.Items)
			}
		})
	}
}

func deletingSandbox() *sandboxapi.Sandbox {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Finalizers = []string{"test.agentplane/finalizer"}
	deletionTime := metav1.NewTime(time.Now())
	sandbox.DeletionTimestamp = &deletionTime
	return sandbox
}

func TestInventoryDoesNotProjectUnownedExecutionAccounts(t *testing.T) {
	for _, test := range []struct {
		name    string
		account *corev1.ServiceAccount
	}{
		{name: "missing execution account"},
		{name: "missing controller owner reference", account: &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: discoveryNamespace, Name: sandboxName, UID: executionUID}}},
		{name: "owner reference names another Sandbox incarnation", account: executionAccountObject("00000000-0000-4000-8000-000000000099")},
		{name: "owner reference is not controller-owned", account: accountWithoutControllerOwner()},
	} {
		t.Run(test.name, func(t *testing.T) {
			sandbox := sandboxObject(sandboxUID)
			objects := []client.Object{sandbox}
			if test.account != nil {
				objects = append(objects, test.account)
			}
			rpc := serveDiscoveryWithComponentReader(t, readerWithObjects(t, objects...), runtimeconfig.Catalog{}, nil)
			got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
				EnvironmentUid: sandboxUID,
			})
			if err != nil {
				t.Fatalf("GetEnvironment error = %v", err)
			}
			if got.GetExecutionAccount() != nil {
				t.Fatalf("GetEnvironment projected unowned execution account: %+v", got.GetExecutionAccount())
			}
			listed, err := rpc.ListEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.Items) != 1 || listed.Items[0].GetExecutionAccount() != nil {
				t.Fatalf("ListEnvironments account projection without ownership proof: %+v", listed.Items)
			}
		})
	}
}

func accountWithoutControllerOwner() *corev1.ServiceAccount {
	account := executionAccountObject(sandboxUID)
	controller := false
	account.OwnerReferences[0].Controller = &controller
	return account
}

func TestDiscoveryValidatesLimitsPageTokensAndExactHandles(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	for _, limit := range []uint32{0, maxLimit + 1} {
		if _, err := rpc.ListEnvironments(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.ListEnvironmentsRequest{Limit: limit}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("limit %d error = %v, want InvalidArgument", limit, err)
		}
	}
	if _, err := rpc.ListEnvironments(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.ListEnvironmentsRequest{Limit: 10, PageToken: "next-page"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("page token error = %v, want InvalidArgument", err)
	}
	for _, target := range []*identitypb.EnvironmentTarget{
		nil,
		{Namespace: discoveryNamespace, Name: sandboxName},
		{Uid: "invalid"},
	} {
		if _, err := rpc.GetEnvironment(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("target %+v error = %v, want InvalidArgument", target, err)
		}
	}
}

// failingAccountReader fails each read of the Sandbox's execution ServiceAccount.
type failingAccountReader struct{ client.WithWatch }

func (r failingAccountReader) Get(ctx context.Context, key types.NamespacedName, object client.Object, options ...client.GetOption) error {
	if _, ok := object.(*corev1.ServiceAccount); ok && key.Name == sandboxName {
		return apierrors.NewInternalError(errors.New("injected ServiceAccount API failure"))
	}
	return r.WithWatch.Get(ctx, key, object, options...)
}

func TestRecordAndKubernetesReadFailuresReturnUnavailable(t *testing.T) {
	for _, test := range []struct {
		name   string
		reader func(t *testing.T) testObjects
	}{
		{
			name: "Sandbox read",
			reader: func(t *testing.T) testObjects {
				objects := baseReader(t)
				if _, err := objects.db.ExecContext(t.Context(), `ALTER TABLE sandbox_record RENAME TO unreadable_sandbox_record`); err != nil {
					t.Fatal(err)
				}
				return objects
			},
		},
		{
			name: "execution ServiceAccount read",
			reader: func(t *testing.T) testObjects {
				objects := baseReader(t)
				return objects.reading(failingAccountReader{objects.objects})
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, operation := range []string{"GetEnvironment", "ListEnvironments"} {
				t.Run(operation, func(t *testing.T) {
					rpc := serveDiscoveryWithComponentReader(t, test.reader(t), runtimeconfig.Catalog{}, nil)
					var err error
					switch operation {
					case "GetEnvironment":
						_, err = rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
							EnvironmentUid: sandboxUID,
						})
					case "ListEnvironments":
						_, err = rpc.ListEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
					}
					if status.Code(err) != codes.Unavailable {
						t.Fatalf("%s error = %v, want Unavailable", operation, err)
					}
				})
			}
		})
	}
}

func TestEveryGeneratedRPCRejectsBearerAndUnlistedMethods(t *testing.T) {
	register := func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, environmentpb.UnimplementedEnvironmentServiceServer{})
	}
	configured := fixtureMethods(t)
	connection := serveFixture(t, configured, register)
	for _, method := range grpcmethods.Of(environmentpb.EnvironmentService_ServiceDesc) {
		t.Run(method.Name, func(t *testing.T) {
			ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer retired-account")
			if got := status.Code(method.Call(ctx, connection)); got != codes.Unauthenticated {
				t.Fatalf("bearer reached %s: %v", method.Name, got)
			}
			unlisted := maps.Clone(configured)
			delete(unlisted, method.Name)
			if got := status.Code(method.Call(serviceContext(t, peertls.ActionsURI), serveFixture(t, unlisted, register))); got != codes.PermissionDenied {
				t.Fatalf("unlisted %s: %v", method.Name, got)
			}
		})
	}
}

func TestServiceInventoryRequiresHandlerReaderRole(t *testing.T) {
	other := sandboxObject(otherSandboxUID)
	other.Name = "other"
	terminating := sandboxObject(deletingSandboxUID)
	terminating.Name = "deleting"
	deletion := metav1.Now()
	terminating.DeletionTimestamp = &deletion
	terminating.Finalizers = []string{"test.example/retain"}
	terminating.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	objects := readerWithObjects(t, sandboxObject(sandboxUID), executionAccountObject(sandboxUID), other, terminating)
	service := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{Claims: sandboxclaims.Disabled(), ServiceReaders: sets.New(peertls.ActionsURI)})
	connection := serveFixture(t, fixtureMethods(t), func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) })
	rpc := environmentpb.NewEnvironmentServiceClient(connection)
	own, err := rpc.ListEnvironments(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(own.GetItems()) != 0 {
		t.Fatalf("service without reader role list = %v, %v; want empty", own, err)
	}
	all, err := rpc.ListEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(all.GetItems()) != 3 {
		t.Fatalf("reader list = %v, %v", all, err)
	}
	for _, target := range []*identitypb.EnvironmentTarget{
		{Namespace: discoveryNamespace, Name: "other", Uid: otherSandboxUID},
		{Namespace: discoveryNamespace, Name: "deleting", Uid: deletingSandboxUID},
	} {
		if _, err := rpc.GetEnvironment(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.NotFound {
			t.Fatalf("own get = %v", err)
		}
		got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
		if err != nil || got.GetName() != target.Name || got.ExecutionAccount != nil {
			t.Fatalf("reader get = %v, %v", got, err)
		}
		if target.Name == "deleting" && (got.GetActions().GetResumeEligibility() != nil || got.GetActions().GetResumeToken() != "" || got.GetActions().GetAutomaticWake() != environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_AVAILABLE) {
			t.Fatalf("deleting environment advertises resume: %v", got)
		}
	}
}

func TestDelegatedActorDoesNotLendInventoryReaderGrant(t *testing.T) {
	first := sandboxObject(sandboxUID)
	first.Spec.Identity = &sandboxapi.IdentityRef{Name: "owned-identity"}
	other := sandboxObject(otherSandboxUID)
	other.Name = "other"
	other.Spec.Identity = &sandboxapi.IdentityRef{Name: "other-identity"}
	objects := readerWithObjects(t, first, executionAccountObject(first.UID), other)
	policy := newPolicy(t)
	ownedIdentity := policy.CreateIdentityAndWait(t, "owned-identity")
	otherIdentity := policy.CreateIdentityAndWait(t, "other-identity")
	first.Spec.Identity.UID, other.Spec.Identity.UID = ownedIdentity.UID, otherIdentity.UID
	objects.record(t, first)
	objects.record(t, other)
	identities := policy.View()
	service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, discoveryLifecycle(t, policy, objects, nil), objects.options(Options{Claims: sandboxclaims.Disabled(), ServiceReaders: sets.New(peertls.ActionsURI)}))
	if err != nil {
		t.Fatal(err)
	}
	methods, err := fixtureMethods(t).WithServiceDelegation([]string{environmentpb.EnvironmentService_ListEnvironments_FullMethodName}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities)
	if err != nil {
		t.Fatal(err)
	}
	connection := serveFixture(t, methods, func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) })
	rpc := environmentpb.NewEnvironmentServiceClient(connection)
	response, err := rpc.ListEnvironments(delegatedServiceContext(t, peertls.ActionsURI, ownedIdentity), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(response.GetItems()) != 1 || response.GetItems()[0].GetName() != first.Name {
		t.Fatalf("delegated Identity list inherited actor reader scope: %v, %v", response, err)
	}
}

func TestCollectionSnapshotSurvivesDeletionDuringEligibilityRead(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-current",
	}}
	base := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID), pod)
	reader := &changeAfterPodRead{WithWatch: base.objects, change: func(context.Context) error {
		base.forget(t, sandbox.Name)
		return nil
	}}
	rpc := serveDiscoveryWithComponentReader(t, base.reading(reader), runtimeconfig.Catalog{}, nil)
	stream, err := rpc.WatchEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if rows := grpcstream.Opening(t, stream); len(rows) != 0 {
		t.Fatalf("collection snapshot included the deleted Sandbox: %v", rows)
	}
	if !reader.changed {
		t.Fatal("test did not delete the Sandbox during projection")
	}
}

func TestGetFencesSandboxReplacementDuringProjection(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-current",
	}}
	base := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID), pod)
	replacement := sandboxObject(replacementSandboxUID)
	reader := &changeAfterPodRead{WithWatch: base.objects, change: func(context.Context) error {
		base.record(t, replacement)
		return nil
	}}
	rpc := serveDiscoveryWithComponentReader(t, base.reading(reader), runtimeconfig.Catalog{}, nil)
	_, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: sandboxUID,
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("GetEnvironment during same-name replacement = %v, want NotFound", err)
	}
	if !reader.changed {
		t.Fatal("test did not install the same-name Sandbox replacement during projection")
	}
	if current := base.sandbox(t, sandboxName); current.UID != replacement.UID {
		t.Fatalf("current Sandbox UID = %q, want replacement UID %q", current.UID, replacement.UID)
	}
}

func TestGetRechecksExecutionAccountProjectionAfterPodProjection(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-current",
	}}
	base := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID), pod)
	reader := &changeAfterPodRead{WithWatch: base.objects, change: func(ctx context.Context) error {
		var account corev1.ServiceAccount
		if err := base.objects.Get(ctx, types.NamespacedName{Namespace: discoveryNamespace, Name: sandboxName}, &account); err != nil {
			return err
		}
		account.OwnerReferences = nil
		return base.objects.Update(ctx, &account)
	}}
	rpc := serveDiscoveryWithComponentReader(t, base.reading(reader), runtimeconfig.Catalog{}, nil)
	got, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: sandboxUID,
	})
	if err != nil {
		t.Fatalf("GetEnvironment after owner changed during Pod projection = %v", err)
	}
	if !reader.changed {
		t.Fatal("test did not remove the execution account owner during projection")
	}
	if got.GetExecutionAccount() != nil {
		t.Fatalf("GetEnvironment projected stale execution account after recheck: %+v", got.GetExecutionAccount())
	}
}

func TestGetUsesRevalidatedIdentityAfterPodProjection(t *testing.T) {
	sandbox := sandboxObject(sandboxUID)
	sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: delegatedIdentityName}
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-current",
	}}
	base := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID), pod)
	reader := &changeAfterPodRead{WithWatch: base.objects, change: func(context.Context) error {
		current := base.sandbox(t, sandboxName)
		current.Spec.Identity = &sandboxapi.IdentityRef{Name: "after-pod-read"}
		base.record(t, current)
		return nil
	}}
	rpc, delegated := serveDiscoveryWithDelegation(t, base.reading(reader), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	})
	_, err := rpc.GetEnvironment(delegatedServiceContext(t, peertls.ActionsURI, delegated), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: sandboxUID,
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("GetEnvironment after Identity binding changed during Pod projection = %v, want NotFound", err)
	}
	if !reader.changed {
		t.Fatal("test did not change Sandbox Identity during Pod projection")
	}
}

// changeAfterPodRead injects a concurrent change between reading the Pod and finishing its descriptor.
type changeAfterPodRead struct {
	client.WithWatch
	change  func(context.Context) error
	changed bool
}

func (r *changeAfterPodRead) Get(ctx context.Context, key types.NamespacedName, object client.Object, options ...client.GetOption) error {
	if err := r.WithWatch.Get(ctx, key, object, options...); err != nil {
		return err
	}
	if _, ok := object.(*corev1.Pod); ok && !r.changed {
		r.changed = true
		return r.change(ctx)
	}
	return nil
}
