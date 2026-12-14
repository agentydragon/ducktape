package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/testscheme"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/environments/lifecycle"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubefault"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var (
	watchAPI        *kubeapiserver.Server
	watchNamespaces atomic.Int32
)

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int {
		return policyservicetesting.RunTests(func() int {
			return kubeapiserver.Run(m, func(server *kubeapiserver.Server) error {
				watchAPI = server
				return nil
			})
		})
	}))
}

type watchFixture struct {
	// objects serves every kind but Sandboxes, from the API server.
	objects      client.WithWatch
	db           *sql.DB
	rows         *recordstore.Store
	rpc          environmentpb.EnvironmentServiceClient
	target       *identitypb.EnvironmentTarget
	identityName string
	identityUID  string
	ctx          context.Context
	// lookups counts the Identity lookups the service made: each descriptor read of the Sandbox makes some.
	lookups    *atomic.Int64
	readerCtx  context.Context
	identities *switchableIdentities
	policy     *policyservicetesting.Fixture
}

type switchableIdentities struct {
	inner   auth.IdentityUIDReader
	revoked atomic.Bool
	calls   atomic.Int32
}

type observedPodWatch struct {
	watch.Interface
	selected chan struct{}
}

func (w *observedPodWatch) ResultChan() <-chan watch.Event {
	select {
	case w.selected <- struct{}{}:
	default:
	}
	return w.Interface.ResultChan()
}

func TestWatchEnvironmentDoesNotReadForUnrelatedPods(t *testing.T) {
	var reads atomic.Int32
	pods := watch.NewRaceFreeFake()
	selected := make(chan struct{}, 2)
	// Each re-read of the Sandbox reads its incarnation Pod from the API server.
	sandbox := sandboxObject(sandboxUID)
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	base := readerWithObjects(t, sandbox, executionAccountObject(sandbox.UID))
	objects := kubefault.New(base.objects, kubefault.Hooks{
		Get: func(ctx context.Context, source client.WithWatch, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
			reads.Add(1)
			return source.Get(ctx, key, object, options...)
		},
		Watch: func(_ context.Context, _ client.WithWatch, object client.ObjectList, _ ...client.ListOption) (watch.Interface, error) {
			if _, ok := object.(*corev1.PodList); ok {
				return &observedPodWatch{Interface: pods, selected: selected}, nil
			}
			return watch.NewRaceFreeFake(), nil
		},
	})
	rpc, delegated := serveDiscoveryWithDelegation(t, base.reading(objects), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
	})
	ctx, cancel := context.WithCancel(delegatedServiceContext(t, peertls.ActionsURI, delegated))
	defer cancel()
	stream, err := rpc.WatchEnvironment(ctx, &environmentpb.WatchEnvironmentRequest{
		Environment: &environmentpb.EnvironmentSelector{Uid: sandboxUID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-selected:
	case <-time.After(time.Second):
		t.Fatal("initial Pod watch select was not reached")
	}
	before := reads.Load()
	pods.Add(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: discoveryNamespace}})
	select {
	case <-selected:
	case <-time.After(time.Second):
		t.Fatal("unrelated Pod event was not consumed")
	}
	if got := reads.Load(); got != before {
		t.Fatalf("unrelated Pod event caused %d additional object reads", got-before)
	}
}

func (r *switchableIdentities) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	r.calls.Add(1)
	if r.revoked.Load() {
		return "", false, nil
	}
	return r.inner.GetIdentityUID(ctx, name)
}

func newWatchFixture(t *testing.T) watchFixture {
	t.Helper()
	return newWatchFixtureWith(t, watchFixtureOptions{authInterval: 50 * time.Millisecond})
}

type watchFixtureOptions struct {
	// afterLookup runs after each Identity lookup the service makes, which descriptor reads of a Sandbox make.
	afterLookup func(name string, policy *policyservicetesting.Fixture, identities *identitycache.Cache)
	// authInterval is how often idle watches revalidate their caller and re-read what they show.
	authInterval time.Duration
}

// observedIdentities is an Identity view that counts its lookups and runs afterLookup after each.
type observedIdentities struct {
	inner       auth.IdentityUIDReader
	lookups     atomic.Int64
	afterLookup func(name string)
}

func (r *observedIdentities) GetIdentityUID(ctx context.Context, name string) (string, bool, error) {
	uid, found, err := r.inner.GetIdentityUID(ctx, name)
	r.lookups.Add(1)
	if r.afterLookup != nil {
		r.afterLookup(name)
	}
	return uid, found, err
}

func newWatchFixtureWith(t *testing.T, setup watchFixtureOptions) watchFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	namespace := fmt.Sprintf("test-environment-watch-%d", watchNamespaces.Add(1))
	account, err := watchAPI.ServiceAccount(ctx, auth.Account{Namespace: namespace, Name: sandboxName})
	if err != nil {
		t.Fatal(err)
	}
	objects, err := client.NewWithWatch(watchAPI.Config, client.Options{Scheme: testscheme.New(t)})
	if err != nil {
		t.Fatal(err)
	}
	rows, db := recordstoretesting.Listening(t)
	sandbox := sandboxObject("")
	sandbox.Namespace = namespace
	sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: "watch-identity"}
	recordstoretesting.Record(t, db, sandbox)
	account.OwnerReferences = executionAccountObject(sandbox.UID).OwnerReferences
	if err := objects.Update(ctx, account); err != nil {
		t.Fatal(err)
	}
	policy := policyservicetesting.New(t, namespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, "watch-identity")
	sandbox.Spec.Identity.UID = identity.UID
	recordstoretesting.Record(t, db, sandbox)
	identities := policy.View()
	observed := &observedIdentities{inner: identities}
	if setup.afterLookup != nil {
		observed.afterLookup = func(name string) { setup.afterLookup(name, policy, identities) }
	}
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: namespace, Objects: objects, Records: recordstore.Records{Objects: objects, Store: rows},
		Identities: identities,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(namespace, objects, observed, runtimeconfig.Catalog{}, manager, Options{
		Claims: sandboxclaims.Disabled(), ServiceReaders: sets.New(peertls.CentralSamplerURI),
		Records: rows,
	})
	if err != nil {
		t.Fatal(err)
	}
	service.collectionAuthInterval = setup.authInterval
	revalidation := &switchableIdentities{inner: identities}
	methods, err := Callers{Readers: []string{peertls.CentralSamplerURI}}.Methods(nil)
	if err != nil {
		t.Fatal(err)
	}
	methods, err = methods.WithServiceDelegation([]string{
		environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
		environmentpb.EnvironmentService_WatchEnvironments_FullMethodName,
	}, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, revalidation)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLS(t, peertls.SandboxControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.ActionsURI, peertls.CentralSamplerURI)
	return watchFixture{
		identities: revalidation, policy: policy,
		readerCtx: grpcmethods.Caller(ctx, peertls.CentralSamplerURI),
		objects:   objects, db: db, rows: rows, rpc: environmentpb.NewEnvironmentServiceClient(connection),
		target:       &identitypb.EnvironmentTarget{Namespace: namespace, Name: sandboxName, Uid: string(sandbox.UID)},
		identityName: identity.Name, identityUID: identity.UID,
		ctx:     grpcmethods.WithActionDelegation(t, grpcmethods.Caller(ctx, peertls.ActionsURI), identity),
		lookups: &observed.lookups,
	}
}

// sandbox is the named Sandbox's row; the fixture's own when name is empty.
func (f watchFixture) sandbox(t *testing.T) *sandboxapi.Sandbox {
	t.Helper()
	sandbox, err := f.rows.Get(f.ctx, types.NamespacedName{Namespace: f.target.Namespace, Name: f.target.Name})
	if err != nil {
		t.Fatal(err)
	}
	return sandbox
}

// record writes sandbox as its row's next version, as another writer would, and sets its UID and resource version
// to the row's.
func (f watchFixture) record(t *testing.T, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	sandbox.ResourceVersion = ""
	recordstoretesting.Record(t, f.db, sandbox)
}

// forget deletes sandbox's row, as its removal does.
func (f watchFixture) forget(t *testing.T, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	recordstoretesting.Forget(t, f.db, client.ObjectKeyFromObject(sandbox))
}

// recordAndAwaitRead records sandbox, then waits until the service has read it again: until it has made more
// Identity lookups since than one descriptor read in flight at the write can account for.
func (f watchFixture) recordAndAwaitRead(t *testing.T, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	before := f.lookups.Load()
	f.record(t, sandbox)
	for f.lookups.Load() <= before+2 {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-f.ctx.Done():
			t.Fatal("the service did not read the Sandbox again")
		}
	}
}

func TestWatchEnvironmentSendsCurrentStateUpdatesAndFreshReconnectSnapshot(t *testing.T) {
	f := newWatchFixture(t)
	sandbox := f.sandbox(t)
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeSuspended
	f.record(t, sandbox)
	got, err := f.rpc.GetEnvironment(f.ctx, &environmentpb.GetEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: f.target.GetUid()}})
	if err != nil || got.GetObservedState().GetOperatingMode() != environmentpb.OperatingMode_OPERATING_MODE_SUSPENDED {
		t.Fatalf("GetEnvironment on a suspended target = %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	stream, err := f.rpc.WatchEnvironment(ctx, &environmentpb.WatchEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: f.target.GetUid()}})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	got.ObservedState.ObservedAt, initial.Environment.ObservedState.ObservedAt = nil, nil
	if !proto.Equal(got, initial.Environment) {
		t.Fatalf("initial watch snapshot = %v, want current Get snapshot %v", initial, got)
	}

	// A metadata-only change must not produce a duplicate snapshot just because observed_at changed.
	sandbox = f.sandbox(t)
	sandbox.Annotations = map[string]string{"test.example/ignored": "changed"}
	f.recordAndAwaitRead(t, sandbox)
	sandbox = f.sandbox(t)
	sandbox.Status.OperatingMode = sandboxapi.OperatingModeRunning
	sandbox.Status.Conditions = []metav1.Condition{{
		Type: sandboxapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "RuntimeReady", LastTransitionTime: metav1.Now(),
	}}
	f.record(t, sandbox)
	ready, err := stream.Recv()
	if err != nil || ready.GetEnvironment().GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_READY {
		t.Fatalf("next snapshot = %v, %v, want Ready without an unchanged intermediate snapshot", ready, err)
	}
	cancel()
	if _, err := stream.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("canceled watch = %v, want Canceled", err)
	}

	reconnected, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: f.target.GetUid()}})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := reconnected.Recv()
	if err != nil || fresh.GetEnvironment().GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_READY {
		t.Fatalf("reconnected initial snapshot = %v, %v, want current Ready state", fresh, err)
	}
}

func TestWatchEnvironmentCoalescesCurrentPodStatusAndFencesReplacement(t *testing.T) {
	f := newWatchFixture(t)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "vm-launcher", Namespace: f.target.Namespace},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "runner", Image: "test"}}},
	}
	if err := f.objects.Create(f.ctx, pod); err != nil {
		t.Fatal(err)
	}
	sandbox := f.sandbox(t)
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: pod.Name, UID: string(pod.UID)}
	f.record(t, sandbox)
	stream, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: f.target.GetUid()}})
	if err != nil {
		t.Fatal(err)
	}
	initial, err := stream.Recv()
	if err != nil || initial.GetEnvironment().GetKubernetesDiagnostics().GetPod().GetUid() != string(pod.UID) {
		t.Fatalf("initial Pod snapshot = %v, %v", initial, err)
	}
	pod.Status.Phase = corev1.PodRunning
	if err := f.objects.Status().Update(f.ctx, pod); err != nil {
		t.Fatal(err)
	}
	updated, err := stream.Recv()
	if err != nil || updated.GetEnvironment().GetKubernetesDiagnostics().GetPod().GetStatus().AsMap()["phase"] != "Running" {
		t.Fatalf("Pod status snapshot = %v, %v", updated, err)
	}
	if err := f.objects.Delete(f.ctx, pod); err != nil {
		t.Fatal(err)
	}
	// The API server may publish the deletion timestamp before removing the Pod; that snapshot reports
	// the same Pod as deleting, and coalescing may or may not fold it into the removal.
	removedPod, err := stream.Recv()
	for err == nil && removedPod.GetEnvironment().GetKubernetesDiagnostics().GetPod() != nil {
		if current := removedPod.GetEnvironment().GetKubernetesDiagnostics().GetPod(); current.GetUid() != string(pod.UID) || !current.GetDeleting() {
			t.Fatalf("snapshot before the Pod's removal = %v, want the same Pod marked deleting", removedPod)
		}
		t.Logf("Pod %s reported deleting before its removal", pod.UID)
		removedPod, err = stream.Recv()
	}
	if err != nil || removedPod.GetEnvironment().GetObservedState().GetRuntimeIncarnationUid() != string(pod.UID) {
		t.Fatalf("deleted current Pod snapshot = %v, %v", removedPod, err)
	}
	replacement := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace},
		Spec:       pod.Spec,
	}
	if err := f.objects.Create(f.ctx, replacement); err != nil {
		t.Fatal(err)
	}
	if replacement.UID == pod.UID {
		t.Fatal("replacement Pod reused the previous UID")
	}
	got, err := f.rpc.GetEnvironment(f.ctx, &environmentpb.GetEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: f.target.GetUid()}})
	if err != nil || got.GetKubernetesDiagnostics().GetPod() != nil {
		t.Fatalf("same-name replacement GetEnvironment = %v, %v, want no current Pod", got, err)
	}
}

func TestWatchEnvironmentEndsWhenTargetOrIdentityBindingIsNoLongerAccessible(t *testing.T) {
	for _, change := range []string{"replace target", "delete target", "replace Identity", "delete Identity", "remove Identity binding"} {
		t.Run(change, func(t *testing.T) {
			f := newWatchFixture(t)
			target := &identitypb.EnvironmentTarget{Name: f.target.GetName(), Uid: f.target.GetUid()}
			stream, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: target.GetUid()}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := stream.Recv(); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "replace target", "delete target":
				f.forget(t, f.sandbox(t))
				if change == "replace target" {
					replacement := sandboxObject("")
					replacement.Namespace = f.target.Namespace
					f.record(t, replacement)
				}
			case "replace Identity", "delete Identity":
				identity := auth.Identity{Name: f.identityName, UID: f.identityUID}
				if change == "replace Identity" {
					f.policy.ReplaceIdentityAndWait(t, identity)
				} else {
					f.policy.DeleteIdentityAndWait(t, identity)
				}
			case "remove Identity binding":
				sandbox := f.sandbox(t)
				sandbox.Spec.Identity = nil
				f.record(t, sandbox)
			}
			wantCode := codes.NotFound
			if change == "replace Identity" || change == "delete Identity" {
				wantCode = codes.PermissionDenied
			}
			if _, err := stream.Recv(); status.Code(err) != wantCode {
				t.Fatalf("watch after %s = %v, want %v", change, err, wantCode)
			}
		})
	}
}

func TestWatchEnvironmentIdentityRevokedDuringDescriptorRead(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replace=%t", replace), func(t *testing.T) {
			var armed atomic.Bool
			f := newWatchFixtureWith(t, watchFixtureOptions{authInterval: 50 * time.Millisecond, afterLookup: func(name string, policy *policyservicetesting.Fixture, identities *identitycache.Cache) {
				if !armed.CompareAndSwap(true, false) {
					return
				}
				// Revoke the admitted Identity after a descriptor read has started. This
				// also covers a change after the periodic credential check succeeded. The helpers return once
				// the PolicyService view has observed the revocation, as it was when Identities were read directly.
				admitted, _, err := identities.Lookup(name)
				if err != nil {
					t.Error(err)
					return
				}
				if replace {
					policy.ReplaceIdentityAndWait(t, admitted)
				} else {
					policy.DeleteIdentityAndWait(t, admitted)
				}
			}})
			stream, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{Environment: &environmentpb.EnvironmentSelector{Uid: f.target.GetUid()}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := stream.Recv(); err != nil {
				t.Fatal(err)
			}
			armed.Store(true)
			if _, err := stream.Recv(); status.Code(err) != codes.PermissionDenied {
				t.Fatalf("watch after Identity revocation during descriptor read = %v, want PermissionDenied", err)
			}
			if armed.Load() {
				t.Fatal("Identity was not revoked during a descriptor read")
			}
		})
	}
}

func TestWatchEnvironmentDelegationUsesTheEffectiveIdentity(t *testing.T) {
	rpc, effective := serveDiscoveryWithDelegation(t, baseReader(t), runtimeconfig.Catalog{}, []string{
		environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
	})
	ctx, cancel := context.WithTimeout(delegatedServiceContext(t, peertls.ActionsURI, effective), 5*time.Second)
	defer cancel()
	stream, err := rpc.WatchEnvironment(ctx, &environmentpb.WatchEnvironmentRequest{
		Environment: &environmentpb.EnvironmentSelector{Uid: sandboxUID},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := stream.Recv()
	if err != nil || got.GetEnvironment().GetIdentityName() != effective.Name || got.GetEnvironment().GetExecutionAccount() != nil {
		t.Fatalf("delegated watch = %v, %v, want the effective Identity without an account projection", got, err)
	}
	for _, denied := range []struct {
		name, actor, uid string
		want             codes.Code
	}{
		{name: "untrusted actor", actor: peertls.AppURI, uid: effective.UID, want: codes.PermissionDenied},
		{name: "recreated caller", actor: peertls.ActionsURI, uid: "replaced-uid", want: codes.PermissionDenied},
	} {
		t.Run(denied.name, func(t *testing.T) {
			identity := auth.Identity{Name: effective.Name, UID: denied.uid}
			ctx, cancel := context.WithTimeout(delegatedServiceContext(t, denied.actor, identity), 5*time.Second)
			defer cancel()
			refused, err := rpc.WatchEnvironment(ctx, &environmentpb.WatchEnvironmentRequest{
				Environment: &environmentpb.EnvironmentSelector{Uid: sandboxUID},
			})
			if err == nil {
				_, err = refused.Recv()
			}
			if status.Code(err) != denied.want {
				t.Fatalf("watch error = %v, want %v", err, denied.want)
			}
		})
	}
}

func TestWatchEnvironmentClosesItsPodWatchOnWatchLoss(t *testing.T) {
	for _, failure := range []string{"closed", "expired", "opening the Pod watch"} {
		t.Run(failure, func(t *testing.T) {
			sources := make(chan *watch.RaceFreeFakeWatcher, 3)
			base := baseReader(t)
			objects := kubefault.New(base.objects, kubefault.Hooks{
				Watch: func(_ context.Context, _ client.WithWatch, object client.ObjectList, _ ...client.ListOption) (watch.Interface, error) {
					if _, pods := object.(*corev1.PodList); pods && failure == "opening the Pod watch" {
						return nil, errors.New("injected source failure")
					}
					source := watch.NewRaceFreeFake()
					sources <- source
					return source, nil
				},
			})
			rpc, delegated := serveDiscoveryWithDelegation(t, base.reading(objects), runtimeconfig.Catalog{}, []string{
				environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
			})
			ctx, cancel := context.WithTimeout(delegatedServiceContext(t, peertls.ActionsURI, delegated), 5*time.Second)
			defer cancel()
			stream, err := rpc.WatchEnvironment(ctx, &environmentpb.WatchEnvironmentRequest{
				Environment: &environmentpb.EnvironmentSelector{Uid: sandboxUID},
			})
			if err != nil {
				t.Fatal(err)
			}
			if failure == "opening the Pod watch" {
				if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
					t.Fatalf("failed watch setup = %v, want Unavailable", err)
				}
				return
			}
			if _, err := stream.Recv(); err != nil {
				t.Fatal(err)
			}
			var pods *watch.RaceFreeFakeWatcher
			select {
			case pods = <-sources:
			case <-ctx.Done():
				t.Fatal("the Pod watch was not opened")
			}
			switch failure {
			case "closed":
				pods.Stop()
			case "expired":
				pods.Error(&metav1.Status{Status: metav1.StatusFailure, Reason: metav1.StatusReasonExpired, Code: 410})
			}
			if _, err := stream.Recv(); status.Code(err) != codes.Unavailable {
				t.Fatalf("lost watch = %v, want Unavailable", err)
			}
			if !pods.IsStopped() {
				t.Fatal("the Pod watch was not stopped when the watch ended")
			}
		})
	}
}

func receiveCollection(t *testing.T, stream grpc.ServerStreamingClient[environmentpb.WatchEnvironmentsResponse]) []*environmentpb.EnvironmentDescriptor {
	t.Helper()
	var found []*environmentpb.EnvironmentDescriptor
	for {
		frame, err := stream.Recv()
		if err != nil {
			t.Fatal(err)
		}
		switch value := frame.Frame.(type) {
		case *environmentpb.WatchEnvironmentsResponse_Snapshot:
			found = append(found, value.Snapshot.Environments...)
		case *environmentpb.WatchEnvironmentsResponse_SnapshotComplete:
			return found
		default:
			t.Fatalf("unexpected frame %v", frame)
		}
	}
}

func TestWatchEnvironmentsScopesAndIncludesSandboxesWithoutAccounts(t *testing.T) {
	f := newWatchFixture(t)
	other := sandboxObject("")
	other.Namespace = f.target.Namespace
	other.Name = "other"
	f.record(t, other)
	own, err := f.rpc.WatchEnvironments(f.ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	ownRows := receiveCollection(t, own)
	if len(ownRows) != 1 || ownRows[0].GetTarget().GetName() != sandboxName {
		t.Fatalf("own snapshot = %v", ownRows)
	}
	all, err := f.rpc.WatchEnvironments(f.readerCtx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	allRows := receiveCollection(t, all)
	if len(allRows) != 2 || allRows[0].GetTarget().GetName() != "other" || allRows[1].GetTarget().GetName() != sandboxName {
		t.Fatalf("reader snapshot = %v", allRows)
	}
	f.forget(t, other)
	after, err := all.Recv()
	if err != nil || after.GetRemoved().GetName() != other.Name || after.GetRemoved().GetUid() != string(other.UID) {
		t.Fatalf("after deletion = %v, %v; want UID-fenced removal", after, err)
	}
}

func TestCollectionWatchUpsertsAndRemovesOnIdentityBindingLoss(t *testing.T) {
	f := newWatchFixture(t)
	stream, err := f.rpc.WatchEnvironments(f.ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	initial := receiveCollection(t, stream)
	if len(initial) != 1 {
		t.Fatalf("initial = %v", initial)
	}
	metadataSandbox := f.sandbox(t)
	metadataSandbox.Annotations = map[string]string{"test.example/ignored": "changed"}
	f.recordAndAwaitRead(t, metadataSandbox)
	sandbox := f.sandbox(t)
	sandbox.Spec.WakeOnSend = true
	f.record(t, sandbox)
	changed, err := stream.Recv()
	if err != nil || !changed.GetUpsert().GetConfiguration().GetWakeOnSend() {
		t.Fatalf("upsert = %v, %v", changed, err)
	}
	sandbox = f.sandbox(t)
	sandbox.Spec.Identity = nil
	f.record(t, sandbox)
	removed, err := stream.Recv()
	if err != nil || removed.GetRemoved().GetUid() != f.target.Uid {
		t.Fatalf("Identity binding loss = %v, %v", removed, err)
	}
}

func TestCollectionIdentityWatchRevalidatesIdleReplacementAndDeletion(t *testing.T) {
	for _, change := range []string{"replace Identity", "delete Identity"} {
		t.Run(change, func(t *testing.T) {
			f := newWatchFixture(t)
			stream, err := f.rpc.WatchEnvironments(f.ctx, &emptypb.Empty{})
			if err != nil {
				t.Fatal(err)
			}
			initial := receiveCollection(t, stream)
			if len(initial) != 1 || initial[0].GetTarget().GetName() != f.target.Name {
				t.Fatalf("initial Identity inventory = %v", initial)
			}
			identity := auth.Identity{Name: f.identityName, UID: f.identityUID}
			if change == "replace Identity" {
				if replacement := f.policy.ReplaceIdentityAndWait(t, identity); replacement.UID == f.identityUID {
					t.Fatal("replacement Identity reused the previous UID")
				}
			} else {
				f.policy.DeleteIdentityAndWait(t, identity)
			}
			frame, err := stream.Recv()
			if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("idle collection after %s = %v, %v; want PermissionDenied after effective Identity UID changed", change, frame, err)
			}
		})
	}
}

func TestCollectionWatchTracksExecutionAccountChangesForBroadReaders(t *testing.T) {
	f := newWatchFixture(t)
	stream, err := f.rpc.WatchEnvironments(f.readerCtx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	initial := receiveCollection(t, stream)
	if len(initial) != 1 || initial[0].GetExecutionAccount().GetUid() == "" {
		t.Fatalf("initial broad-reader snapshot = %v", initial)
	}
	initialAccountUID := initial[0].GetExecutionAccount().GetUid()
	var account corev1.ServiceAccount
	key := types.NamespacedName{Namespace: f.target.Namespace, Name: f.target.Name}
	if err := f.objects.Get(f.ctx, key, &account); err != nil {
		t.Fatal(err)
	}
	account.OwnerReferences = nil
	if err := f.objects.Update(f.ctx, &account); err != nil {
		t.Fatal(err)
	}
	lost, err := stream.Recv()
	if err != nil || lost.GetUpsert() == nil || lost.GetUpsert().GetExecutionAccount() != nil {
		t.Fatalf("broad-reader account-loss update = %v, %v", lost, err)
	}
	if err := f.objects.Get(f.ctx, key, &account); err != nil {
		t.Fatal(err)
	}
	account.OwnerReferences = executionAccountObject(types.UID(f.target.Uid)).OwnerReferences
	if err := f.objects.Update(f.ctx, &account); err != nil {
		t.Fatal(err)
	}
	restored, err := stream.Recv()
	if err != nil || restored.GetUpsert().GetExecutionAccount().GetUid() != initialAccountUID {
		t.Fatalf("broad-reader account-restored update = %v, %v", restored, err)
	}
}

func TestCollectionWatchRevalidatesIdleDelegatedIdentity(t *testing.T) {
	f := newWatchFixture(t)
	stream, err := f.rpc.WatchEnvironments(f.ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	receiveCollection(t, stream)
	first := f.identities.calls.Load()
	for f.identities.calls.Load() < first+2 {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-f.ctx.Done():
			t.Fatal("idle credentials were not revalidated")
		}
	}
	other := sandboxObject("")
	other.Namespace, other.Name = f.target.Namespace, "created"
	other.Spec.Identity = &sandboxapi.IdentityRef{Name: f.identityName, UID: f.identityUID}
	f.record(t, other)
	frame, err := stream.Recv()
	if err != nil || frame.GetUpsert().GetTarget().GetUid() != string(other.UID) {
		t.Fatalf("stream did not remain open: %v, %v", frame, err)
	}
	f.identities.revoked.Store(true)
	_, err = stream.Recv()
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("revoked idle stream: %v, want PermissionDenied", err)
	}
}

func TestCollectionWatchTracksIncarnationPodChanges(t *testing.T) {
	f := newWatchFixture(t)
	stream, err := f.rpc.WatchEnvironments(f.readerCtx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	receiveCollection(t, stream)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "vm-launcher", Namespace: f.target.Namespace},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "runner", Image: "test"}}},
	}
	if err := f.objects.Create(f.ctx, pod); err != nil {
		t.Fatal(err)
	}
	sandbox := f.sandbox(t)
	sandbox.Status.Incarnation = &sandboxapi.Incarnation{Name: pod.Name, UID: string(pod.UID)}
	f.record(t, sandbox)
	frame, err := stream.Recv()
	if err != nil || frame.GetUpsert().GetKubernetesDiagnostics().GetPod().GetUid() != string(pod.UID) {
		t.Fatalf("incarnation upsert = %v, %v", frame, err)
	}
	pod.Status.Phase = corev1.PodRunning
	if err := f.objects.Status().Update(f.ctx, pod); err != nil {
		t.Fatal(err)
	}
	frame, err = stream.Recv()
	if err != nil || frame.GetUpsert().GetKubernetesDiagnostics().GetPod().GetStatus().AsMap()["phase"] != "Running" {
		t.Fatalf("Pod status upsert = %v, %v", frame, err)
	}
}

func TestCollectionWatchFencesSameNameReplacement(t *testing.T) {
	f := newWatchFixture(t)
	stream, err := f.rpc.WatchEnvironments(f.readerCtx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	receiveCollection(t, stream)
	old := f.sandbox(t)
	f.forget(t, old)
	removed, err := stream.Recv()
	if err != nil || removed.GetRemoved().GetUid() != string(old.UID) {
		t.Fatalf("removed = %v, %v", removed, err)
	}
	replacement := sandboxObject("")
	replacement.Namespace = f.target.Namespace
	f.record(t, replacement)
	updated, err := stream.Recv()
	if err != nil || updated.GetUpsert().GetTarget().GetUid() != string(replacement.UID) || replacement.UID == old.UID {
		t.Fatalf("replacement = %v, %v (old uid %s)", updated, err, old.UID)
	}
}
