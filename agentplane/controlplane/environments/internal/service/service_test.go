package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	discoveryNamespace = "test-envs"

	environmentName = "workspace"

	// An Environment row's UID is a UUID.
	environmentUID            = "00000000-0000-4000-8000-000000000001"
	otherEnvironmentUID       = "00000000-0000-4000-8000-000000000002"
	deletingEnvironmentUID    = "00000000-0000-4000-8000-000000000003"
	replacementEnvironmentUID = "00000000-0000-4000-8000-000000000004"

	delegatedIdentityName = "delegated-agent"
)

// testObjects are a namespace's objects: its Environments as rows, and every other kind in a fake API server.
type testObjects struct {
	// objects serves every kind but Environments.
	objects client.WithWatch
	rows    *recordstore.Store
	db      *sql.DB
}

// readerWithEnvironments records each Environment in PostgreSQL.
func readerWithEnvironments(t *testing.T, environments ...*environmentapi.Environment) testObjects {
	t.Helper()
	return readerWithWorkloads(t, environments)
}

func readerWithWorkloads(t *testing.T, environments []*environmentapi.Environment, objects ...client.Object) testObjects {
	t.Helper()
	rows, db := recordstoretesting.Listening(t)
	builder := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(objects...)
	recorded := testObjects{objects: builder.Build(), rows: rows, db: db}
	for _, environment := range environments {
		recorded.record(t, environment)
	}
	return recorded
}

// record writes environment as its row's next version, as another writer would, and sets environment's UID and resource
// version to the row's.
func (o testObjects) record(t *testing.T, environment *environmentapi.Environment) {
	t.Helper()
	environment.Revision = ""
	recordstoretesting.Record(t, o.db, environment)
}

// environment is the named Environment's row.
func (o testObjects) environment(t *testing.T, name string) *environmentapi.Environment {
	t.Helper()
	environment, err := o.rows.Get(t.Context(), types.NamespacedName{Namespace: discoveryNamespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

// forget deletes the named Environment's row, as its removal does.
func (o testObjects) forget(t *testing.T, name string) {
	t.Helper()
	recordstoretesting.Forget(t, o.db, types.NamespacedName{Namespace: discoveryNamespace, Name: name})
}

// records are the rows as resume reads and writes them.
func (o testObjects) records() recordstore.Records {
	return recordstore.Records{Store: o.rows}
}

// options are options with the rows as the Environment records.
func (o testObjects) options(options Options) Options {
	options.Records = o.rows
	options.MinimumIdleSuspendAfter = time.Minute
	return options
}

// reading is o with every kind but Environments read through objects, which wraps o's.
func (o testObjects) reading(objects client.WithWatch) testObjects {
	o.objects = objects
	return o
}

// newPolicy serves the Identities the test creates and the service reads.
func newPolicy(t *testing.T) *policyservicetesting.Fixture {
	t.Helper()
	return policyservicetesting.New(t, discoveryNamespace, peertls.EnvironmentControllerURI)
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
// the Environment, when delegatedMethods is non-nil.
func serveDiscoveryWithDelegation(
	t *testing.T,
	objects testObjects,
	catalog runtimeconfig.Catalog,
	delegatedMethods []string,
) (environmentpb.EnvironmentServiceClient, auth.Identity) {
	return serveDiscoveryWithOptions(t, newPolicy(t), objects, catalog, delegatedMethods, nil)
}

func fixtureCallers() DirectServiceMethods {
	return DirectServiceMethods{
		peertls.ActionsURI: {
			environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironmentByName_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironments_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironmentIdentityRecord_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironmentIdentityRecord_FullMethodName,
			environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName,
			environmentpb.EnvironmentService_CreateEnvironment_FullMethodName,
			environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName,
			environmentpb.EnvironmentService_SetEnvironmentIdentity_FullMethodName,
			environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName,
			environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName,
			environmentpb.EnvironmentService_SetEnvironmentIdleSuspend_FullMethodName,
			environmentpb.EnvironmentService_CreateStoragePool_FullMethodName,
			environmentpb.EnvironmentService_GetStoragePool_FullMethodName,
			environmentpb.EnvironmentService_ListStoragePools_FullMethodName,
			environmentpb.EnvironmentService_UpdateStoragePool_FullMethodName,
			environmentpb.EnvironmentService_DeleteStoragePool_FullMethodName,
			environmentpb.EnvironmentService_CreateVolume_FullMethodName,
			environmentpb.EnvironmentService_GetVolume_FullMethodName,
			environmentpb.EnvironmentService_ListVolumes_FullMethodName,
			environmentpb.EnvironmentService_DeleteVolume_FullMethodName,
			environmentpb.EnvironmentService_WatchVolumes_FullMethodName,
		},
		peertls.AppURI: {
			environmentpb.EnvironmentService_WatchEnvironmentResources_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironmentResourceSummaries_FullMethodName,
			environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName,
		},
		peertls.RuntimeProxyURI: {environmentpb.EnvironmentService_WatchRuntimeAssignments_FullMethodName},
		peertls.GitHubObserverURI: {
			environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironmentByName_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironments_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironmentIdentityRecord_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironmentIdentityRecord_FullMethodName,
			environmentpb.EnvironmentService_GetRuntimeDiagnostics_FullMethodName,
		},
	}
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
	return grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, register,
		peertls.ActionsURI, peertls.RuntimeProxyURI, peertls.GitHubObserverURI, peertls.AppURI)
}

func serveDiscoveryWithOptions(t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, catalog runtimeconfig.Catalog, delegatedMethods []string, wakeServiceCallers []string) (environmentpb.EnvironmentServiceClient, auth.Identity) {
	t.Helper()
	var delegated auth.Identity
	if delegatedMethods != nil {
		delegated = configureDelegatedIdentity(t, policy, objects, environmentName, delegatedIdentityName)
	}
	identities := policy.View()
	service, err := New(discoveryNamespace, objects.objects, identities, catalog, discoveryLifecycle(t, policy, objects, wakeServiceCallers), objects.options(Options{
		Claims: environmentclaims.Disabled(),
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
		Claims: environmentclaims.Disabled(),

		WorkloadInspector: policy.WorkloadLifecycle(t), RegistrationWatch: policy.Policy(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return environmentpb.NewEnvironmentServiceClient(serveFixture(t, fixtureMethods(t), func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) }))
}

func configureDelegatedIdentity(t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, environmentName, identityName string) auth.Identity {
	t.Helper()
	environment := objects.environment(t, environmentName)
	identity := policy.CreateIdentityAndWait(t, identityName)
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: identity.UID}
	objects.record(t, environment)
	return identity
}

func environmentObject(uid types.UID) *environmentapi.Environment {
	return &environmentapi.Environment{
		Namespace: discoveryNamespace, Name: environmentName, UID: uid,
		Spec: environmentapi.EnvironmentSpec{
			Running: true, ResumePolicy: &environmentapi.ResumePolicy{AllowOwnServiceAccount: true},
		},
		Status: environmentapi.EnvironmentStatus{OperatingMode: environmentapi.OperatingModeRunning},
	}
}

func TestDeleterCanDeleteUnrelatedSuspendedEnvironment(t *testing.T) {
	objects := baseReader(t) // No creation receipt for Actions.
	methods, err := (DirectServiceMethods{
		peertls.ActionsURI: {environmentpb.EnvironmentService_DeleteEnvironment_FullMethodName},
	}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	service := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(),
	})
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}))
	ctx := serviceContext(t, peertls.ActionsURI)
	request := &environmentpb.DeleteEnvironmentRequest{EnvironmentUid: environmentUID}
	if _, err := rpc.DeleteEnvironment(ctx, request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("delete while running: %v", err)
	}
	if _, err := rpc.SuspendEnvironment(ctx, &environmentpb.SuspendEnvironmentRequest{EnvironmentUid: environmentUID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("deleter gained suspend: %v", err)
	}
	env := objects.environment(t, environmentName)
	env.Status.OperatingMode = environmentapi.OperatingModeSuspended
	env.Status.SuspendedBy = new(observedstate.SuspendedByIdle)
	env.Status.SuspendedAtWakeGeneration = new(env.Spec.WakeGeneration)
	if err := objects.rows.WriteStatus(t.Context(), env); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.DeleteEnvironment(ctx, request); err != nil {
		t.Fatal(err)
	}
	if objects.environment(t, env.Name).DeletionTimestamp == nil {
		t.Fatal("teardown not requested")
	}
}

func TestEnvironmentCreationPermissionsAndStorage(t *testing.T) {
	ctx := t.Context()
	objects := baseReader(t)
	const broker = peertls.RuntimeProxyURI
	const other = peertls.GitHubObserverURI
	callers := fixtureCallers()
	for _, caller := range []string{broker, other} {
		callers[caller] = append(callers[caller], environmentpb.EnvironmentService_CreateEnvironment_FullMethodName)
	}
	methods, err := callers.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	policy := newPolicy(t)
	actor := policy.CreateIdentityAndWait(t, "acting")
	service := newService(t, policy, objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(),
	})
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}))
	check := func(actor, uid string, want codes.Code) {
		t.Helper()
		_, err := rpc.DeleteEnvironment(serviceContext(t, actor), &environmentpb.DeleteEnvironmentRequest{EnvironmentUid: uid})
		if status.Code(err) != want {
			t.Fatalf("delete as %s: %v, want %s", actor, err, want)
		}
	}
	check(broker, environmentUID, codes.PermissionDenied) // No receipt.
	layout := environmentapi.VolumeLayout{Type: environmentapi.DirectoryTree}
	pool := uuid.MustParse(createVolumePool(t, rpc, "fast"))
	volume := func(purpose volumepb.VolumePurpose) string {
		t.Helper()
		v, err := objects.rows.CreateVolume(ctx, recordstore.Volume{UID: uuid.New(), Purpose: purpose, PoolUID: pool, IdentityUID: uuid.MustParse(actor.UID), Layout: layout, CapacityBytes: 1 << 30})
		if err != nil {
			t.Fatal(err)
		}
		if err := objects.rows.PinClaim(ctx, v.UID, recordstore.ClaimPin{Namespace: discoveryNamespace, Name: "claim-" + v.UID.String(), UID: uuid.NewString()}); err != nil {
			t.Fatal(err)
		}
		return v.UID.String()
	}
	req := &environmentpb.CreateEnvironmentRequest{
		Name: "paired", ActingIdentityUid: actor.UID,
		Spec: recordstoretesting.PodSpec(
			volume(volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE), volume(volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE)),
	}
	create := func(request *environmentpb.CreateEnvironmentRequest, want codes.Code) string {
		t.Helper()
		resp, err := rpc.CreateEnvironment(serviceContext(t, broker), request)
		if status.Code(err) != want {
			t.Fatalf("create %v: %v, want %v", request, err, want)
		}
		return resp.GetUid()
	}
	for _, uid := range []string{uuid.Nil.String(), "{" + req.Spec.Workspace.GetVolumeUid() + "}", req.Spec.HarnessStoreUid} {
		bad := proto.CloneOf(req)
		bad.Spec.Workspace.Source = &environmentpb.WorkspaceSource_VolumeUid{VolumeUid: uid}
		create(bad, codes.InvalidArgument)
	}
	uid := create(req, codes.OK)
	if create(req, codes.OK) != uid {
		t.Fatal("retry did not recover the original creation")
	}
	changed := proto.CloneOf(req)
	changed.Spec.HarnessStoreUid = uuid.NewString()
	create(changed, codes.AlreadyExists)
	check(broker, uid, codes.PermissionDenied)
	check(other, uid, codes.PermissionDenied)

	for name, caller := range map[string]string{"creator": other, "manager": peertls.ActionsURI} {
		request := &environmentpb.CreateEnvironmentRequest{
			Name: name, ActingIdentityUid: actor.UID, Spec: recordstoretesting.NewPodSpec(t, objects.rows, discoveryNamespace, actor.UID),
		}
		if _, err := rpc.CreateEnvironment(serviceContext(t, caller), request); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func baseReader(t *testing.T) testObjects {
	t.Helper()
	environment := environmentObject(environmentUID)
	return readerWithEnvironments(t, environment)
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

func TestRebindWaitsForNewIdentityBeforeCheckingRunningEnvironment(t *testing.T) {
	objects := baseReader(t)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "new-agent")
	view := pendingIdentityView{policy.View(), identity}
	service, err := New(discoveryNamespace, objects.objects, view, runtimeconfig.Catalog{}, discoveryLifecycle(t, policy, objects, nil), objects.options(Options{
		Claims: environmentclaims.Disabled(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, fixtureMethods(t), func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) }))
	request := &environmentpb.SetEnvironmentIdentityRequest{EnvironmentUid: environmentUID, ActingIdentityUid: proto.String(identity.UID)}
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected running Environment rejection after Identity propagation, got %v", err)
	}
}

func TestIdentityChangeRequiresManagerAndCurrentEnvironment(t *testing.T) {
	resource := environmentObject(environmentUID)
	resource.Spec.Running = false
	resource.Status.OperatingMode = environmentapi.OperatingModeSuspended
	resource.Status.StopStage = observedstate.StopStageStopped
	objects := readerWithEnvironments(t, resource)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "test-agent")
	rpc, _ := serveDiscoveryWithOptions(t, policy, objects, runtimeconfig.Catalog{}, nil, nil)
	request := &environmentpb.SetEnvironmentIdentityRequest{
		EnvironmentUid:    environmentUID,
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
	selected := &environmentpb.SetEnvironmentIdentityRequest{EnvironmentUid: environmentUID, ActingIdentityUid: proto.String(identity.UID)}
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
	stored := objects.environment(t, environmentName)
	if stored.Spec.Identity == nil || stored.Spec.Identity.UID != identity.UID {
		t.Fatalf("saved identity = %v", stored.Spec.Identity)
	}
	request.ActingIdentityUid = nil
	if _, err := rpc.SetEnvironmentIdentity(serviceContext(t, peertls.ActionsURI), request); err != nil {
		t.Fatal(err)
	}
	if stored := objects.environment(t, environmentName); stored.Spec.Identity != nil {
		t.Fatalf("clear identity = %v", stored.Spec.Identity)
	}
}

// Every Action method is delegatable, so the handlers alone keep admin writes from the Identity an Action runs as.
func TestAdminActionsRefuseDelegatedIdentityAndBindersOnlyRebind(t *testing.T) {
	resource := environmentObject(environmentUID)
	resource.Spec.Running = false
	resource.Status.OperatingMode = environmentapi.OperatingModeSuspended
	resource.Status.StopStage = observedstate.StopStageStopped
	objects := readerWithEnvironments(t, resource)
	policy := newPolicy(t)
	bound := configureDelegatedIdentity(t, policy, objects, environmentName, delegatedIdentityName)
	next := policy.CreateIdentityAndWait(t, "rebind-target")
	identities := policy.View()
	service := newService(t, policy, objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(),
	})
	methods, err := (DirectServiceMethods{
		peertls.ActionsURI: {environmentpb.EnvironmentService_SetEnvironmentIdentity_FullMethodName},
	}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	delegation := auth.ServiceDelegationFromConfig(&delegationconfig.ServiceDelegation{
		Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
	}, &environmentpb.EnvironmentService_ServiceDesc)
	if methods, err = methods.WithServiceDelegation(delegation.Methods, delegation.Actors, identities); err != nil {
		t.Fatal(err)
	}
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}))
	rebind := &environmentpb.SetEnvironmentIdentityRequest{EnvironmentUid: environmentUID, ActingIdentityUid: proto.String(next.UID)}

	delegated := delegatedServiceContext(t, peertls.ActionsURI, bound)
	poolUID := "00000000-0000-4000-8000-0000000000aa"
	for name, call := range map[string]func() error{
		"SetEnvironmentIdentity": func() error { _, err := rpc.SetEnvironmentIdentity(delegated, rebind); return err },
		"CreateStoragePool":      func() error { _, err := rpc.CreateStoragePool(delegated, testPool("builds", nil)); return err },
		"UpdateStoragePool": func() error {
			_, err := rpc.UpdateStoragePool(delegated, &environmentpb.UpdateStoragePoolRequest{Uid: poolUID, Spec: testPool("builds", nil).Spec})
			return err
		},
		"DeleteStoragePool": func() error {
			_, err := rpc.DeleteStoragePool(delegated, &environmentpb.DeleteStoragePoolRequest{Uid: poolUID})
			return err
		},
	} {
		if err := call(); status.Code(err) != codes.PermissionDenied {
			t.Errorf("delegated %s = %v, want PermissionDenied", name, err)
		}
	}
	if stored := objects.environment(t, environmentName); stored.Spec.Identity == nil || stored.Spec.Identity.UID != bound.UID {
		t.Fatalf("delegated rebind changed the binding to %v", stored.Spec.Identity)
	}

	binder := serviceContext(t, peertls.ActionsURI)
	if _, err := rpc.DeleteEnvironment(binder, &environmentpb.DeleteEnvironmentRequest{EnvironmentUid: environmentUID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity binder gained general management: %v", err)
	}
	if _, err := rpc.SetEnvironmentIdentity(binder, rebind); err != nil {
		t.Fatal(err)
	}
	if stored := objects.environment(t, environmentName); stored.Spec.Identity == nil || stored.Spec.Identity.UID != next.UID {
		t.Fatalf("binder rebind stored %v, want %s", stored.Spec.Identity, next.UID)
	}
}

func TestIdentityRecordIsOnlyTheCurrentEnvironmentsRegistration(t *testing.T) {
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
	request := &environmentpb.GetEnvironmentIdentityRecordRequest{EnvironmentUid: target.GetUid()}
	for _, test := range []struct {
		name string
		// holder is the UID of the Environment the registration is for, which acts as identity; empty registers nothing.
		holder, identity string
		expected         string
	}{
		{name: "no retained record"},
		{name: "current Environment", holder: environmentUID, identity: "review-agent", expected: "review-agent"},
		{name: "prior Environment of the name", holder: "00000000-0000-4000-8000-000000000099", identity: "old-agent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			objects := readerWithEnvironments(t, environmentObject(environmentUID))
			policy := policyservicetesting.NewWithEnvironmentWriter(t, discoveryNamespace)
			if test.holder != "" {
				identity := policy.CreateIdentityAndWait(t, test.identity)
				if _, err := policy.WorkloadLifecycle(t).Ensure(t.Context(), requester.Request{
					Owner:   requester.ForEnvironment(discoveryNamespace, environmentName, types.UID(test.holder)),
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
			stream, err := rpc.WatchEnvironmentIdentityRecord(ctx, &environmentpb.WatchEnvironmentIdentityRecordRequest{EnvironmentUid: request.GetEnvironmentUid()})
			if err != nil {
				t.Fatal(err)
			}
			current, err := stream.Recv()
			if err != nil || !proto.Equal(current.GetIdentity(), got.GetIdentity()) {
				t.Fatalf("watched subject %v, want %v: %v", current, got, err)
			}
			if test.expected != "" {
				if err := policy.WorkloadLifecycle(t).Revoke(ctx, requester.ForEnvironment(discoveryNamespace, environmentName, types.UID(environmentUID))); err != nil {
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
) environmentpb.EnvironmentServiceClient {
	t.Helper()
	return serveIdentityDiscoveryWithLifecycle(t, policy, objects, catalog, discoveryLifecycle(t, policy, objects, nil))
}

func serveIdentityDiscoveryWithLifecycle(
	t *testing.T, policy *policyservicetesting.Fixture, objects testObjects, catalog runtimeconfig.Catalog, manager *resume.Manager,
) environmentpb.EnvironmentServiceClient {
	t.Helper()
	identities := policy.View()
	service, err := New(discoveryNamespace, objects.objects, identities, catalog, manager, objects.options(Options{Claims: environmentclaims.Disabled()}))
	if err != nil {
		t.Fatal(err)
	}
	methods, err := fixtureMethods(t).WithServiceDelegation(
		[]string{
			environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
			environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName,
			environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName,
			environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName,
			environmentpb.EnvironmentService_SetEnvironmentIdleSuspend_FullMethodName,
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

func TestIdentityEnvironmentReadsFollowEnvironmentBindingWithoutActorPrivileges(t *testing.T) {
	first := environmentObject(environmentUID)
	first.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	second := environmentObject(otherEnvironmentUID)
	second.Name = "other"
	second.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	objects := readerWithEnvironments(t, first, second)
	policy := newPolicy(t)
	identity := policy.CreateIdentityAndWait(t, "agent")
	other := policy.CreateIdentityAndWait(t, "other-agent")
	first.Spec.Identity.UID, second.Spec.Identity.UID = identity.UID, other.UID
	objects.record(t, first)
	objects.record(t, second)
	// The Action actor is a direct broad reader. Its component grant must not cross the delegation
	// boundary to the effective Identity.
	rpc := serveIdentityDiscovery(t, policy, objects, runtimeconfig.Catalog{})
	ctx := delegatedServiceContext(t, peertls.ActionsURI, identity)
	listed, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Items) != 1 || listed.Items[0].GetName() != environmentName {
		t.Fatalf("Identity list = %+v; want only the Environment bound to agent", listed.Items)
	}
	descriptor := listed.Items[0]
	if descriptor.GetActions().GetResumeEligibility() != nil || descriptor.GetActions().GetResumeToken() != "" ||
		descriptor.GetActions().GetAutomaticWake() != environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_AVAILABLE {
		t.Fatalf("Identity descriptor inherited lifecycle authority: %+v", descriptor)
	}
	if _, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: descriptor.GetUid()}); err != nil {
		t.Fatalf("Identity GetEnvironment own Environment: %v", err)
	}
	if _, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: string(second.UID)}); status.Code(err) != codes.NotFound {
		t.Fatalf("Identity GetEnvironment other Identity Environment = %v, want NotFound", err)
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
		t.Fatalf("direct component reader list = %+v, %v; want both Environments", direct, err)
	}
}

func TestNameDiscoveryReturnsNewUIDAndExactReadStillFencesReplacement(t *testing.T) {
	objects := baseReader(t)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	ctx := serviceContext(t, peertls.ActionsURI)
	if _, err := rpc.GetEnvironmentByName(ctx, &environmentpb.GetEnvironmentByNameRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty name lookup = %v, want InvalidArgument", err)
	}
	request := &environmentpb.GetEnvironmentByNameRequest{Name: environmentName}
	firstResponse, err := rpc.GetEnvironmentByName(ctx, request)
	first := firstResponse.GetEnvironment()
	if err != nil || first.GetUid() != environmentUID {
		t.Fatalf("initial name lookup = %v, %v; want UID %s", first, err, environmentUID)
	}
	objects.forget(t, environmentName)
	objects.record(t, environmentObject(replacementEnvironmentUID))
	exact := &environmentpb.GetEnvironmentRequest{EnvironmentUid: first.GetUid()}
	if _, err := rpc.GetEnvironment(ctx, exact); status.Code(err) != codes.NotFound {
		t.Fatalf("exact read without namespace after replacement = %v, want NotFound", err)
	}
	secondResponse, err := rpc.GetEnvironmentByName(ctx, request)
	second := secondResponse.GetEnvironment()
	if err != nil || second.GetUid() != replacementEnvironmentUID {
		t.Fatalf("lookup after replacement = %v, %v; want UID %s", second, err, replacementEnvironmentUID)
	}
	exact.EnvironmentUid = replacementEnvironmentUID
	gotResponse, err := rpc.GetEnvironment(ctx, exact)
	got := gotResponse.GetEnvironment()
	if err != nil || got.GetName() != second.GetName() || got.GetUid() != second.GetUid() {
		t.Fatalf("exact read = %v, %v; want %s/%s", got, err, second.GetName(), second.GetUid())
	}
}

func TestStoragePoolIdentityRead(t *testing.T) {
	for _, mode := range []string{"none", "bound", "all"} {
		t.Run(mode, func(t *testing.T) {
			objects := baseReader(t)
			policy := newPolicy(t)
			identity := policy.CreateIdentityAndWait(t, "agent")
			uri := policy.RegisterStandingWorkload(t, identity, workloadid.ID{
				Namespace: discoveryNamespace, Name: "standing-agent", CredentialID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			})
			identities := policy.View()
			rules := access.NewIndex()
			rules.PutIdentity(identity.UID)
			if mode != "none" {
				subject := &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: identity.UID}}}
				if mode == "all" {
					subject = &resourcepb.Subject{Selector: &resourcepb.Subject_AllIdentities{AllIdentities: true}}
				}
				const uid = "00000000-0000-4000-8000-00000000000e"
				rules.PutPolicySet(&policypb.PolicySet{
					Identity: &policypb.PolicyResourceIdentity{Namespace: discoveryNamespace, Name: "pool", Uid: uid},
					Spec:     &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_ReadStoragePoolInventory{ReadStoragePoolInventory: &resourcepb.ReadStoragePoolInventory{}}}}},
				})
				rules.PutBinding(&policypb.PolicyBinding{
					Identity: &policypb.PolicyResourceIdentity{Namespace: discoveryNamespace, Name: "grant"},
					Spec:     &resourcepb.PolicyBindingSpec{Subject: subject, PolicySetRefs: []*resourcepb.SetReference{{Uid: uid}}},
				})
			}
			var unhealthy atomic.Bool
			manager, err := resume.NewManager(lifecycle.Options{
				Namespace: discoveryNamespace, Objects: objects.objects, Records: objects.records(), Identities: identities,
				EnvironmentRules: rules,
				PolicyReady: func() error {
					if unhealthy.Load() {
						return errors.New("policy unhealthy")
					}
					return nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, manager, objects.options(Options{
				Claims: environmentclaims.Disabled(),
			}))
			if err != nil {
				t.Fatal(err)
			}
			methods, err := (DirectServiceMethods{
				peertls.ActionsURI: {
					environmentpb.EnvironmentService_CreateStoragePool_FullMethodName,
					environmentpb.EnvironmentService_GetStoragePool_FullMethodName,
					environmentpb.EnvironmentService_ListStoragePools_FullMethodName,
					environmentpb.EnvironmentService_UpdateStoragePool_FullMethodName,
					environmentpb.EnvironmentService_DeleteStoragePool_FullMethodName,
				},
			}).Methods(policy.SVIDResolver(t, []string{discoveryNamespace}, identities))
			if err != nil {
				t.Fatal(err)
			}
			methods, err = methods.WithServiceDelegation([]string{environmentpb.EnvironmentService_ListStoragePools_FullMethodName, environmentpb.EnvironmentService_GetStoragePool_FullMethodName}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities)
			if err != nil {
				t.Fatal(err)
			}
			connection := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) }, uri, peertls.ActionsURI)
			rpc := environmentpb.NewEnvironmentServiceClient(connection)
			create := testPool("builds", nil)
			actor := grpcmethods.Caller(t.Context(), peertls.ActionsURI)
			created, err := rpc.CreateStoragePool(actor, create)
			if err != nil {
				t.Fatal(err)
			}
			direct := grpcmethods.Caller(t.Context(), uri)
			delegated := grpcmethods.WithActionDelegation(t, actor, identity)
			want := codes.OK
			if mode == "none" {
				want = codes.PermissionDenied
			}
			for _, ctx := range []context.Context{direct, delegated} {
				list, err := rpc.ListStoragePools(ctx, &environmentpb.ListStoragePoolsRequest{})
				if status.Code(err) != want || err == nil && (len(list.Pools) != 1 || !proto.Equal(created.Pool, list.Pools[0])) {
					t.Fatalf("list: %v, %v", list, err)
				}
				got, err := rpc.GetStoragePool(ctx, &environmentpb.GetStoragePoolRequest{Name: create.Name})
				if status.Code(err) != want || err == nil && !proto.Equal(created.Pool, got.Pool) {
					t.Fatalf("get: %v, %v", got, err)
				}
				if _, err := rpc.GetStoragePool(ctx, &environmentpb.GetStoragePoolRequest{Name: create.Name, CreateIdempotencyKey: create.IdempotencyKey}); status.Code(err) != codes.PermissionDenied {
					t.Fatalf("keyed recovery: %v", err)
				}
				if _, err := rpc.ListVolumes(ctx, &environmentpb.ListVolumesRequest{}); err == nil {
					t.Fatal("listed volumes")
				}
				if _, err := rpc.CreateStoragePool(ctx, create); err == nil {
					t.Fatal("created pool")
				}
			}
			unhealthy.Store(true)
			if _, err := rpc.ListStoragePools(direct, &environmentpb.ListStoragePoolsRequest{}); status.Code(err) != codes.Unavailable {
				t.Fatalf("unhealthy: %v", err)
			}
			unhealthy.Store(false)
			stale := grpcmethods.WithActionDelegation(t, actor, auth.Identity{Name: identity.Name, UID: "00000000-0000-4000-8000-000000000002"})
			if _, err := rpc.ListStoragePools(stale, &environmentpb.ListStoragePoolsRequest{}); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("stale: %v", err)
			}
		})
	}
}

func TestWorkloadSVIDInventoryAllowsZeroAndMultipleEnvironmentAttachments(t *testing.T) {
	const credentialID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, count := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("attachments=%d", count), func(t *testing.T) {
			objects := readerWithEnvironments(t)
			policyFixture := newPolicy(t)
			identity := policyFixture.CreateIdentityAndWait(t, "agent")
			uri := policyFixture.RegisterStandingWorkload(t, identity, workloadid.ID{
				Namespace: discoveryNamespace, Name: "standing-agent", CredentialID: credentialID,
			})
			unbound := environmentObject(environmentUID)
			objects.record(t, unbound)
			for i := range count {
				environment := environmentObject("")
				environment.Name = fmt.Sprintf("workspace-%d", i)
				environment.Spec.Identity = &environmentapi.IdentityRef{UID: identity.UID}
				objects.record(t, environment)
			}
			identities := policyFixture.View()
			service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, discoveryLifecycle(t, policyFixture, objects, nil), objects.options(Options{Claims: environmentclaims.Disabled()}))
			if err != nil {
				t.Fatal(err)
			}
			svids := policyFixture.SVIDResolver(t, []string{discoveryNamespace}, identities)
			methods, err := DirectServiceMethods{}.Methods(svids)
			if err != nil {
				t.Fatal(err)
			}
			connection := grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, func(server *grpc.Server) {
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
				namedResponse, err := rpc.GetEnvironmentByName(t.Context(), &environmentpb.GetEnvironmentByNameRequest{Name: item.GetName()})
				named := namedResponse.GetEnvironment()
				if err != nil || named.GetName() != item.GetName() || named.GetUid() != item.GetUid() {
					t.Fatalf("direct Identity lookup = %v, %v; want exact target", named, err)
				}
			}
			_, missing := rpc.GetEnvironmentByName(t.Context(), &environmentpb.GetEnvironmentByNameRequest{Name: "missing"})
			_, foreign := rpc.GetEnvironmentByName(t.Context(), &environmentpb.GetEnvironmentByNameRequest{Name: unbound.Name})
			if status.Code(missing) != codes.NotFound || !proto.Equal(status.Convert(foreign).Proto(), status.Convert(missing).Proto()) {
				t.Fatalf("direct Identity lookup of missing and unbound Environments = %v, %v; want same NotFound status", missing, foreign)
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
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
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
	stored := objects.environment(t, environmentName)
	if !stored.Spec.WakeOnSend {
		t.Fatal("authorized mutation was not applied")
	}
}

func TestManagementRejectsUnrepresentableDuration(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
	tooLarge := &durationpb.Duration{Seconds: 315576000000}
	_, err := rpc.SetEnvironmentIdleSuspend(serviceContext(t, peertls.ActionsURI), &environmentpb.SetEnvironmentIdleSuspendRequest{EnvironmentUid: target.GetUid(), IdleSuspendAfter: tooLarge})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unrepresentable duration: got %v", err)
	}
	_, err = rpc.CreateEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.CreateEnvironmentRequest{Name: "overflow", Spec: recordstoretesting.PodSpec(uuid.NewString(), uuid.NewString()), IdleSuspendAfter: tooLarge})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unrepresentable create duration: got %v", err)
	}
}

func TestDirectComponentReaderListAndGetWithoutAServiceAccount(t *testing.T) {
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
	if item.GetName() != environmentName || item.GetUid() != environmentUID {
		t.Fatalf("environment handle = %s/%s", item.GetName(), item.GetUid())
	}
	gotResponse, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: item.GetUid()})
	got := gotResponse.GetEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if got.GetUid() != environmentUID {
		t.Fatalf("GetEnvironment returned UID %q", got.GetUid())
	}
	if got.GetActions().GetResumeEligibility().GetState() != environmentlifecyclepb.ResumeEligibilityState_RESUME_ELIGIBILITY_STATE_DENIED ||
		got.GetActions().GetResumeEligibility().GetReason() != environmentlifecyclepb.ResumeEligibilityReason_RESUME_ELIGIBILITY_REASON_CALLER_NOT_EXECUTION_ACCOUNT ||
		got.GetActions().GetResumeToken() != "" {
		t.Fatalf("component reader inherited workload resume eligibility = %+v", got.GetActions().GetResumeEligibility())
	}
	if got.GetActions().GetWakeGeneration() != 0 {
		t.Fatalf("read-only component discovery changed wake generation: %d", got.GetActions().GetWakeGeneration())
	}
	unchanged := objects.environment(t, environmentName)
	if !unchanged.Spec.Running || unchanged.Spec.WakeGeneration != 0 {
		t.Fatalf("discovery changed Environment desired state: running=%t generation=%d", unchanged.Spec.Running, unchanged.Spec.WakeGeneration)
	}
}

func TestListAndGetEnvironmentFieldMask(t *testing.T) {
	first := environmentObject(environmentUID)
	first.Status.Conditions = []metav1.Condition{{
		Type: environmentapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "RuntimeReady",
		LastTransitionTime: metav1.NewTime(time.Unix(100, 0)),
	}}
	second := environmentObject(otherEnvironmentUID)
	second.Name = first.Name + "-second"
	objects := readerWithEnvironments(t, first, second)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	ctx := serviceContext(t, peertls.ActionsURI)
	mask := &fieldmaskpb.FieldMask{Paths: []string{"observed_state.readiness.state", "observed_state.conditions.type"}}
	read := func(uid string, m *fieldmaskpb.FieldMask) *environmentpb.EnvironmentDescriptor {
		t.Helper()
		got, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: uid, FieldMask: m})
		if err != nil {
			t.Fatal(err)
		}
		return got.GetEnvironment()
	}
	unmasked := read(environmentUID, nil)
	if unmasked.GetName() != first.Name || unmasked.GetConfiguration() == nil || unmasked.GetActions() == nil {
		t.Fatalf("omitted mask lost full details: %v", unmasked)
	}
	want := &environmentpb.EnvironmentDescriptor{
		Uid: environmentUID,
		ObservedState: &environmentpb.EnvironmentObservedState{
			Readiness:  &environmentpb.Readiness{State: unmasked.GetObservedState().GetReadiness().GetState()},
			Conditions: []*environmentpb.EnvironmentCondition{{Type: environmentapi.ConditionReady}},
		},
	}
	if got := read(environmentUID, mask); !proto.Equal(got, want) {
		t.Fatalf("masked Get = %v, want %v", got, want)
	}
	fullLookup, err := rpc.GetEnvironmentByName(ctx, &environmentpb.GetEnvironmentByNameRequest{Name: first.Name})
	if got := fullLookup.GetEnvironment(); err != nil || got.GetUid() != environmentUID ||
		got.GetName() != first.Name || got.GetConfiguration() == nil || got.GetActions() == nil {
		t.Fatalf("Get by name without a mask lost full details: %v, %v", got, err)
	}
	named, err := rpc.GetEnvironmentByName(ctx, &environmentpb.GetEnvironmentByNameRequest{Name: first.Name, FieldMask: mask})
	if got := named.GetEnvironment(); err != nil || !proto.Equal(got, want) {
		t.Fatalf("masked Get by name = %v, %v; want %v", got, err, want)
	}
	page, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 1, FieldMask: mask})
	if err != nil {
		t.Fatal(err)
	}
	if items := page.GetItems(); len(items) != 1 || !proto.Equal(items[0], want) || page.GetNextPageToken() == "" {
		t.Fatalf("masked first page = %v, want %v and a continuation", page, want)
	}
	next, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{
		Limit: 1, PageToken: page.GetNextPageToken(), FieldMask: mask,
	})
	if err != nil {
		t.Fatal(err)
	}
	if items := next.GetItems(); len(items) != 1 || items[0].GetUid() != otherEnvironmentUID || next.GetNextPageToken() != "" {
		t.Fatalf("masked next page = %v, want only the second Environment", next)
	}
	for _, invalid := range []*fieldmaskpb.FieldMask{
		{}, {Paths: []string{"configuration.no_such_field"}}, {Paths: []string{"configuration.configurations.reasoning_efforts.name"}},
	} {
		if _, err := rpc.ListEnvironments(ctx, &environmentpb.ListEnvironmentsRequest{Limit: 1, FieldMask: invalid}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("List invalid mask %v: %v, want InvalidArgument", invalid, err)
		}
		if _, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: environmentUID, FieldMask: invalid}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("Get invalid mask %v: %v, want InvalidArgument", invalid, err)
		}
		if _, err := rpc.GetEnvironmentByName(ctx, &environmentpb.GetEnvironmentByNameRequest{Name: first.Name, FieldMask: invalid}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("Get by name invalid mask %v: %v, want InvalidArgument", invalid, err)
		}
	}
}

func TestRevalidateDescriptorRefreshesIdentityAfterSameUIDChange(t *testing.T) {
	objects := baseReader(t)
	service := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{Claims: environmentclaims.Disabled()})
	descriptor := &environmentpb.EnvironmentDescriptor{
		Name:        environmentName,
		Uid:         environmentUID,
		IdentityUid: proto.String(uuid.NewString()),
	}
	resource := objects.environment(t, environmentName)
	rebound := uuid.NewString()
	resource.Spec.Identity = &environmentapi.IdentityRef{UID: rebound}
	objects.record(t, resource)
	if visible, err := service.revalidateDescriptor(t.Context(), descriptor, environmentCaller{}, true); err != nil || !visible || descriptor.GetIdentityUid() != rebound {
		t.Fatalf("revalidated identity = %q, visible %t, error %v; want %s", descriptor.GetIdentityUid(), visible, err, rebound)
	}
	resource = objects.environment(t, environmentName)
	resource.Spec.Identity = nil
	objects.record(t, resource)
	if visible, err := service.revalidateDescriptor(t.Context(), descriptor, environmentCaller{}, true); err != nil || !visible || descriptor.IdentityUid != nil {
		t.Fatalf("revalidated unbound identity = %q, visible %t, error %v; want absent", descriptor.GetIdentityUid(), visible, err)
	}
}

func TestSettingsGrantsDoNotGrantSuspend(t *testing.T) {
	objects := baseReader(t)
	methods, err := (DirectServiceMethods{
		peertls.ActionsURI: {
			environmentpb.EnvironmentService_SetEnvironmentWakeOnSend_FullMethodName,
			environmentpb.EnvironmentService_SetEnvironmentIdleSuspend_FullMethodName,
			environmentpb.EnvironmentService_ListStoragePools_FullMethodName,
		},
		peertls.GitHubObserverURI: {environmentpb.EnvironmentService_SuspendEnvironment_FullMethodName},
	}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	service := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{
		Claims: environmentclaims.Disabled(),
	})
	rpc := environmentpb.NewEnvironmentServiceClient(serveFixture(t, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}))
	operator, actions := serviceContext(t, peertls.GitHubObserverURI), serviceContext(t, peertls.ActionsURI)
	wake := &environmentpb.SetEnvironmentWakeOnSendRequest{EnvironmentUid: environmentUID, WakeOnSend: true}
	idle := &environmentpb.SetEnvironmentIdleSuspendRequest{EnvironmentUid: environmentUID, IdleSuspendAfter: durationpb.New(2 * time.Hour)}
	if _, err := rpc.SetEnvironmentWakeOnSend(operator, wake); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("other operator gained wake-on-send access: %v", err)
	}
	if _, err := rpc.SetEnvironmentIdleSuspend(operator, idle); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("other operator gained idle suspend access: %v", err)
	}
	if _, err := rpc.ListStoragePools(operator, &environmentpb.ListStoragePoolsRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("other operator gained pool listing: %v", err)
	}
	if _, err := rpc.SetEnvironmentWakeOnSend(actions, wake); err != nil {
		t.Fatalf("Actions wake-on-send: %v", err)
	}
	if _, err := rpc.SetEnvironmentIdleSuspend(actions, idle); err != nil {
		t.Fatalf("Actions idle suspend: %v", err)
	}
	if _, err := rpc.ListStoragePools(actions, &environmentpb.ListStoragePoolsRequest{}); err != nil {
		t.Fatalf("Actions pool listing: %v", err)
	}
	spec := objects.environment(t, environmentName).Spec
	if !spec.WakeOnSend || spec.IdleSuspendAfter == nil || spec.IdleSuspendAfter.Duration != 2*time.Hour {
		t.Fatalf("Action settings were not applied: %+v", spec)
	}
	suspend := &environmentpb.SuspendEnvironmentRequest{EnvironmentUid: environmentUID}
	if _, err := rpc.SuspendEnvironment(actions, suspend); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("settings writer without operator role gained suspend access: %v", err)
	}
	if _, err := rpc.SuspendEnvironment(operator, suspend); err != nil {
		t.Fatal(err)
	}
	if objects.environment(t, environmentName).Spec.Running {
		t.Fatal("operator suspend was not applied")
	}
}

func TestInventoryReaderDoesNotGrantServiceResumeAuthority(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.WakeGeneration = 7
	environment.Status.OperatingMode = environmentapi.OperatingModeSuspended
	environment.Status.StopStage = observedstate.StopStageStopped
	by := observedstate.SuspendedByIdle
	environment.Status.SuspendedBy = &by
	environment.Status.SuspendedAtWakeGeneration = proto.Int64(7)
	objects := readerWithEnvironments(t, environment)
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
			Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID,
		}, 7),
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service without operator role ResumeEnvironment = %v, want PermissionDenied", err)
	}
	currentResponse, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: descriptor.GetUid()})
	current := currentResponse.GetEnvironment()
	if err != nil || current.GetActions().GetWakeGeneration() != 7 || current.GetActions().GetResumeToken() != "" {
		t.Fatalf("GetEnvironment after refused resume = %+v, %v", current, err)
	}
	if current.GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_NOT_READY {
		t.Fatalf("resume acceptance invented readiness: %+v", current.GetObservedState().GetReadiness())
	}
}

func TestDiscoveryReportsResumeDenialAndReadinessFactsWithoutEffects(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.ResumePolicy = &environmentapi.ResumePolicy{AllowOwnServiceAccount: false}
	objects := readerWithEnvironments(t, environment)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
	gotResponse, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: target.GetUid(),
	})
	got := gotResponse.GetEnvironment()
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
	unchanged := objects.environment(t, environmentName)
	if !unchanged.Spec.Running || unchanged.Spec.WakeGeneration != 0 {
		t.Fatalf("discovery changed Environment desired state: running=%t generation=%d", unchanged.Spec.Running, unchanged.Spec.WakeGeneration)
	}
}

func TestComponentReaderDoesNotInheritOtherServiceWakeAuthority(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.WakeOnSend = true
	environment.Spec.ResumePolicy = &environmentapi.ResumePolicy{AllowOwnServiceAccount: false}
	environment.Status.OperatingMode = environmentapi.OperatingModeSuspended
	environment.Status.StopStage = observedstate.StopStageStopped
	objects := readerWithEnvironments(t, environment)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, []string{peertls.GitHubObserverURI})
	gotResponse, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: environmentUID,
	})
	got := gotResponse.GetEnvironment()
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
	unchanged := objects.environment(t, environmentName)
	if !unchanged.Spec.Running || unchanged.Spec.WakeGeneration != 0 {
		t.Fatalf("wake assessment changed Environment desired state: running=%t generation=%d", unchanged.Spec.Running, unchanged.Spec.WakeGeneration)
	}
}

func TestGetReturnsTheCanonicalEnvironmentAndCurrentPodProjection(t *testing.T) {
	environment := environmentObject(environmentUID)
	createdAt := metav1.NewTime(time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC))
	environment.CreationTimestamp = createdAt
	environment.Spec.WakeOnSend = true
	environment.Spec.IdleSuspendAfter = &metav1.Duration{Duration: 3 * time.Minute}
	environment.Preset = proto.String("gpu-workbench")
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: "vm-launcher", UID: "pod-uid-current"}
	environment.Status.Conditions = []metav1.Condition{{
		Type: environmentapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "RuntimeReady",
		Message: "Environment Runtime is accepting work", LastTransitionTime: createdAt,
	}}
	suspendedBy := observedstate.SuspendedByIdle
	environment.Status.SuspendedBy = &suspendedBy
	idleSuspendAt := metav1.NewTime(createdAt.Add(5 * time.Minute))
	environment.Status.IdleSuspendAt = &idleSuspendAt
	sessionID := "session-123"
	environment.Status.IdleSuspendBlockers = []environmentapi.AutosuspendBlocker{
		{Reason: environmentapi.AutosuspendBlockerActiveTurn, SessionID: &sessionID},
		{Reason: environmentapi.AutosuspendBlockerAdmission},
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
	objects := readerWithWorkloads(t, []*environmentapi.Environment{environment}, pod)
	rpc := serveDiscoveryWithComponentReader(t, objects, runtimeconfig.Catalog{}, nil)
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
	gotResponse, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
	got := gotResponse.GetEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if got.GetObservedState().GetCreatedAt().AsTime() != createdAt.Time || got.GetConfiguration().GetPreset() != "gpu-workbench" {
		t.Fatalf("creation/preset projection = %v / %q", got.GetObservedState().GetCreatedAt(), got.GetConfiguration().GetPreset())
	}
	if got.GetKubernetesDiagnostics().GetPod().GetUid() != "pod-uid-current" || got.GetKubernetesDiagnostics().GetPod().GetNodeName() != "worker-a" || got.GetKubernetesDiagnostics().GetPod().GetStatus().AsMap()["phase"] != "Running" ||
		len(got.GetKubernetesDiagnostics().GetPod().GetOwnerReferences()) != 1 || !got.GetKubernetesDiagnostics().GetPod().GetOwnerReferences()[0].GetController() {
		t.Fatalf("current Pod projection = %v", got.GetKubernetesDiagnostics().GetPod())
	}
	if state := got.GetObservedState(); state.GetRuntimeIncarnationName() != "vm-launcher" || state.GetRuntimeIncarnationUid() != "pod-uid-current" {
		t.Fatalf("reported incarnation = %v", state)
	}
	if got.GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_READY ||
		got.GetObservedState().GetPhase() != environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_RUNNING || got.GetObservedState().GetSuspendedBy() != "Idle" ||
		got.GetConfiguration().GetIdleSuspendAfter().AsDuration() != 3*time.Minute || got.GetObservedState().GetIdleSuspendAt().AsTime() != idleSuspendAt.Time {
		t.Fatalf("Environment status projection = %v", got)
	}
	if len(got.GetObservedState().GetAutosuspendBlockers()) != 2 || got.GetObservedState().GetAutosuspendBlockers()[0].GetSessionId() != sessionID {
		t.Fatalf("autosuspend blockers = %v", got.GetObservedState().GetAutosuspendBlockers())
	}
	if _, err := rpc.GetEnvironment(serviceContext(t, peertls.AppURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service without a get grant: %v; want PermissionDenied", err)
	}
}

func TestGetDoesNotProjectAReplacedPodWithTheSameName(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: "runner", UID: "pod-uid-expected"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-replacement",
	}}
	rpc := serveDiscoveryWithComponentReader(t, readerWithWorkloads(t, []*environmentapi.Environment{environment}, pod), runtimeconfig.Catalog{}, nil)
	gotResponse, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: environmentUID,
	})
	got := gotResponse.GetEnvironment()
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
	if len(listed.Items) != 1 || listed.Items[0].GetUid() != environmentUID {
		t.Fatalf("delegated ListEnvironments returned %+v, want the effective caller's current Environment", listed.Items)
	}
	gotResponse, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: listed.Items[0].GetUid()})
	got := gotResponse.GetEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if got.GetActions().GetResumeEligibility() != nil {
		t.Fatalf("Identity read inherited ServiceAccount lifecycle authority: %+v", got.GetActions().GetResumeEligibility())
	}

	for _, target := range []*identitypb.EnvironmentTarget{
		{Namespace: discoveryNamespace, Name: environmentName, Uid: "00000000-0000-4000-8000-000000000099"},
	} {
		if _, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.NotFound {
			t.Errorf("delegated GetEnvironment target %+v error = %v, want NotFound", target, err)
		}
	}

	// A service admitted to other methods does not inherit delegated inventory access.
	if _, err := rpc.GetEnvironment(serviceContext(t, peertls.AppURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: listed.Items[0].GetUid()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service without a get grant received environment access: %v", err)
	}
}

func TestDelegatedDiscoveryRejectsUntrustedActorAndReplacedCallerUID(t *testing.T) {
	rpc, effective := serveDiscoveryWithDelegation(t, baseReader(t), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	})
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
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
	target := &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}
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
	policy := newPolicy(t)
	rpc, _ := serveDiscoveryWithOptions(t, policy, baseReader(t), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	}, nil)
	unbound := policy.CreateIdentityAndWait(t, "test-unbound-reader")
	ctx := delegatedServiceContext(t, peertls.ActionsURI, unbound)
	var want *status.Status
	for _, test := range []struct {
		name   string
		target *identitypb.EnvironmentTarget
	}{
		{name: "missing name", target: &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: "missing", Uid: "00000000-0000-4000-8000-000000000099"}},
		{name: "foreign caller", target: &identitypb.EnvironmentTarget{Namespace: discoveryNamespace, Name: environmentName, Uid: environmentUID}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := rpc.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: test.target.GetUid()})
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

func TestGetRejectsStaleAndDeletingEnvironmentIncarnations(t *testing.T) {
	for _, test := range []struct {
		name        string
		environment *environmentapi.Environment
		requested   string
		wantListed  int
		wantGet     bool
	}{
		{name: "stale UID", environment: environmentObject(environmentUID), requested: "00000000-0000-4000-8000-000000000099", wantListed: 1},
		{name: "deleting Environment", environment: deletingEnvironment(), requested: environmentUID, wantListed: 1, wantGet: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			reader := readerWithEnvironments(t, test.environment)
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

func deletingEnvironment() *environmentapi.Environment {
	environment := environmentObject(environmentUID)
	deletionTime := metav1.NewTime(time.Now())
	environment.DeletionTimestamp = &deletionTime
	return environment
}

func TestDiscoveryValidatesLimitsAndExactHandles(t *testing.T) {
	rpc := serveDiscovery(t, baseReader(t), runtimeconfig.Catalog{})
	for _, limit := range []uint32{0, maxLimit + 1} {
		if _, err := rpc.ListEnvironments(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.ListEnvironmentsRequest{Limit: limit}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("limit %d error = %v, want InvalidArgument", limit, err)
		}
	}
	for _, target := range []*identitypb.EnvironmentTarget{
		nil,
		{Namespace: discoveryNamespace, Name: environmentName},
		{Uid: "invalid"},
	} {
		if _, err := rpc.GetEnvironment(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("target %+v error = %v, want InvalidArgument", target, err)
		}
	}
}

// failingPodReader fails each read of the Environment's Pod.
type failingPodReader struct{ client.WithWatch }

func (r failingPodReader) Get(ctx context.Context, key types.NamespacedName, object client.Object, options ...client.GetOption) error {
	if _, ok := object.(*corev1.Pod); ok && key.Name == environmentName {
		return apierrors.NewInternalError(errors.New("injected Pod API failure"))
	}
	return r.WithWatch.Get(ctx, key, object, options...)
}

func TestRecordAndKubernetesReadFailuresReturnUnavailable(t *testing.T) {
	for _, test := range []struct {
		name   string
		reader func(t *testing.T) testObjects
	}{
		{
			name: "Environment read",
			reader: func(t *testing.T) testObjects {
				objects := baseReader(t)
				if _, err := objects.db.ExecContext(t.Context(), `ALTER TABLE environment_record RENAME TO unreadable_environment_record`); err != nil {
					t.Fatal(err)
				}
				return objects
			},
		},
		{
			name: "Pod read",
			reader: func(t *testing.T) testObjects {
				objects := baseReader(t)
				environment := objects.environment(t, environmentName)
				environment.Status.Incarnation = &environmentapi.Incarnation{Name: environmentName, UID: "00000000-0000-4000-8000-000000000005"}
				objects.record(t, environment)
				return objects.reading(failingPodReader{objects.objects})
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
							EnvironmentUid: environmentUID,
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

func TestServiceInventoryRequiresAnRPCGrant(t *testing.T) {
	other := environmentObject(otherEnvironmentUID)
	other.Name = "other"
	terminating := environmentObject(deletingEnvironmentUID)
	terminating.Name = "deleting"
	deletion := metav1.Now()
	terminating.DeletionTimestamp = &deletion
	terminating.Status.OperatingMode = environmentapi.OperatingModeSuspended
	objects := readerWithEnvironments(t, environmentObject(environmentUID), other, terminating)
	service := newService(t, newPolicy(t), objects, runtimeconfig.Catalog{}, Options{Claims: environmentclaims.Disabled()})
	methods, err := (DirectServiceMethods{
		peertls.ActionsURI: {environmentpb.EnvironmentService_ListEnvironments_FullMethodName, environmentpb.EnvironmentService_GetEnvironment_FullMethodName},
	}).Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	connection := serveFixture(t, methods, func(server *grpc.Server) { environmentpb.RegisterEnvironmentServiceServer(server, service) })
	rpc := environmentpb.NewEnvironmentServiceClient(connection)
	_, err = rpc.ListEnvironments(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("service without a list grant: %v; want PermissionDenied", err)
	}
	all, err := rpc.ListEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.ListEnvironmentsRequest{Limit: 10})
	if err != nil || len(all.GetItems()) != 3 {
		t.Fatalf("reader list = %v, %v", all, err)
	}
	for _, target := range []*identitypb.EnvironmentTarget{
		{Namespace: discoveryNamespace, Name: "other", Uid: otherEnvironmentUID},
		{Namespace: discoveryNamespace, Name: "deleting", Uid: deletingEnvironmentUID},
	} {
		if _, err := rpc.GetEnvironment(serviceContext(t, peertls.GitHubObserverURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("service without a get grant: %v; want PermissionDenied", err)
		}
		gotResponse, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{EnvironmentUid: target.GetUid()})
		got := gotResponse.GetEnvironment()
		if err != nil || got.GetName() != target.Name || got.GetUid() != target.Uid {
			t.Fatalf("reader get = %v, %v", got, err)
		}
		if target.Name == "deleting" && (got.GetActions().GetResumeEligibility() != nil || got.GetActions().GetResumeToken() != "" || got.GetActions().GetAutomaticWake() != environmentpb.AutomaticWakeState_AUTOMATIC_WAKE_STATE_NOT_AVAILABLE) {
			t.Fatalf("deleting environment advertises resume: %v", got)
		}
	}
}

func TestDelegatedActorDoesNotLendInventoryReaderGrant(t *testing.T) {
	first := environmentObject(environmentUID)
	first.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	other := environmentObject(otherEnvironmentUID)
	other.Name = "other"
	other.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	objects := readerWithEnvironments(t, first, other)
	policy := newPolicy(t)
	ownedIdentity := policy.CreateIdentityAndWait(t, "owned-identity")
	otherIdentity := policy.CreateIdentityAndWait(t, "other-identity")
	first.Spec.Identity.UID, other.Spec.Identity.UID = ownedIdentity.UID, otherIdentity.UID
	objects.record(t, first)
	objects.record(t, other)
	identities := policy.View()
	service, err := New(discoveryNamespace, objects.objects, identities, runtimeconfig.Catalog{}, discoveryLifecycle(t, policy, objects, nil), objects.options(Options{Claims: environmentclaims.Disabled()}))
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
	environment := environmentObject(environmentUID)
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-current",
	}}
	base := readerWithWorkloads(t, []*environmentapi.Environment{environment}, pod)
	reader := &changeAfterPodRead{WithWatch: base.objects, change: func(context.Context) error {
		base.forget(t, environment.Name)
		return nil
	}}
	rpc := serveDiscoveryWithComponentReader(t, base.reading(reader), runtimeconfig.Catalog{}, nil)
	stream, err := rpc.WatchEnvironments(serviceContext(t, peertls.ActionsURI), &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if rows := grpcstream.Opening(t, stream); len(rows) != 0 {
		t.Fatalf("collection snapshot included the deleted Environment: %v", rows)
	}
	if !reader.changed {
		t.Fatal("test did not delete the Environment during projection")
	}
}

func TestGetFencesEnvironmentReplacementDuringProjection(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-current",
	}}
	base := readerWithWorkloads(t, []*environmentapi.Environment{environment}, pod)
	replacement := environmentObject(replacementEnvironmentUID)
	reader := &changeAfterPodRead{WithWatch: base.objects, change: func(context.Context) error {
		base.record(t, replacement)
		return nil
	}}
	rpc := serveDiscoveryWithComponentReader(t, base.reading(reader), runtimeconfig.Catalog{}, nil)
	_, err := rpc.GetEnvironment(serviceContext(t, peertls.ActionsURI), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: environmentUID,
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("GetEnvironment during same-name replacement = %v, want NotFound", err)
	}
	if !reader.changed {
		t.Fatal("test did not install the same-name Environment replacement during projection")
	}
	if current := base.environment(t, environmentName); current.UID != replacement.UID {
		t.Fatalf("current Environment UID = %q, want replacement UID %q", current.UID, replacement.UID)
	}
}

func TestGetUsesRevalidatedIdentityAfterPodProjection(t *testing.T) {
	environment := environmentObject(environmentUID)
	environment.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: discoveryNamespace, Name: "runner", UID: "pod-uid-current",
	}}
	base := readerWithWorkloads(t, []*environmentapi.Environment{environment}, pod)
	reader := &changeAfterPodRead{WithWatch: base.objects, change: func(context.Context) error {
		current := base.environment(t, environmentName)
		current.Spec.Identity = &environmentapi.IdentityRef{UID: uuid.NewString()}
		base.record(t, current)
		return nil
	}}
	rpc, delegated := serveDiscoveryWithDelegation(t, base.reading(reader), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
	})
	_, err := rpc.GetEnvironment(delegatedServiceContext(t, peertls.ActionsURI, delegated), &environmentpb.GetEnvironmentRequest{
		EnvironmentUid: environmentUID,
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("GetEnvironment after Identity binding changed during Pod projection = %v, want NotFound", err)
	}
	if !reader.changed {
		t.Fatal("test did not change Environment Identity during Pod projection")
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
