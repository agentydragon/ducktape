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

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resume"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/runtimeconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubefault"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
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
	// objects serves every kind but Environments, from the API server.
	objects      client.WithWatch
	db           *sql.DB
	rows         *recordstore.Store
	rpc          environmentpb.EnvironmentServiceClient
	target       *identitypb.EnvironmentTarget
	identityName string
	identityUID  string
	ctx          context.Context
	// lookups counts the Identity lookups the service made: each descriptor read of the Environment makes some.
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

func TestEnvironmentWatchWriteTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	files := transporttesting.NewCA(t).Issue(t, peertls.SessionsURI)
	rule, err := auth.Services([]string{peertls.SessionsURI})
	if err != nil {
		t.Fatal(err)
	}
	const method = environmentpb.EnvironmentService_WatchEnvironment_FullMethodName
	methods := auth.Methods{method: rule}
	ctx, err = methods.AdmitContext(transporttesting.PeerContext(t, ctx, files), method, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	block := func(*struct{}) error {
		<-ctx.Done()
		return ctx.Err()
	}
	err = sendEnvironmentWatch(ctx, 25*time.Millisecond, block, &struct{}{})
	if status.Code(err) != codes.DeadlineExceeded || ctx.Err() != nil {
		t.Fatalf("blocked watch write: %v, caller: %v", err, ctx.Err())
	}
}

func TestWatchEnvironmentDoesNotReadForUnrelatedPods(t *testing.T) {
	var reads atomic.Int32
	pods := watch.NewRaceFreeFake()
	selected := make(chan struct{}, 2)
	// Each re-read of the Environment reads its incarnation Pod from the API server.
	environment := environmentObject(environmentUID)
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: "runner", UID: "pod-uid-current"}
	base := readerWithEnvironments(t, environment)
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
		EnvironmentUid: environmentUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, time.Second, selected, "initial Pod watch selection")
	before := reads.Load()
	pods.Add(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "unrelated", Namespace: discoveryNamespace}})
	channeltest.ReceiveWithin(t, time.Second, selected, "unrelated Pod event consumption")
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

func (r *switchableIdentities) GetIdentityName(ctx context.Context, uid string) (string, bool, error) {
	r.calls.Add(1)
	if r.revoked.Load() {
		return "", false, nil
	}
	return r.inner.GetIdentityName(ctx, uid)
}

func newWatchFixture(t *testing.T) watchFixture {
	t.Helper()
	return newWatchFixtureWith(t, watchFixtureOptions{authInterval: 50 * time.Millisecond})
}

type watchFixtureOptions struct {
	// afterLookup runs after each Identity lookup the service makes, which descriptor reads of an Environment make.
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

func (r *observedIdentities) GetIdentityName(ctx context.Context, uid string) (string, bool, error) {
	name, found, err := r.inner.GetIdentityName(ctx, uid)
	r.lookups.Add(1)
	if r.afterLookup != nil {
		r.afterLookup(name)
	}
	return name, found, err
}

func newWatchFixtureWith(t *testing.T, setup watchFixtureOptions) watchFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	namespace := fmt.Sprintf("test-environment-watch-%d", watchNamespaces.Add(1))
	objects, err := client.NewWithWatch(watchAPI.Config, client.Options{Scheme: testscheme.New(t)})
	if err != nil {
		t.Fatal(err)
	}
	rows, db := recordstoretesting.Listening(t)
	environment := environmentObject("")
	environment.Namespace = namespace
	environment.Spec.Identity = &environmentapi.IdentityRef{}
	recordstoretesting.Record(t, db, environment)
	if err := objects.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}); err != nil {
		t.Fatal(err)
	}
	policy := policyservicetesting.New(t, namespace, peertls.EnvironmentControllerURI)
	identity := policy.CreateIdentityAndWait(t, "watch-identity")
	environment.Spec.Identity.UID = identity.UID
	recordstoretesting.Record(t, db, environment)
	identities := policy.View()
	observed := &observedIdentities{inner: identities}
	if setup.afterLookup != nil {
		observed.afterLookup = func(name string) { setup.afterLookup(name, policy, identities) }
	}
	manager, err := resume.NewManager(lifecycle.Options{
		Namespace: namespace, Objects: objects, Records: recordstore.Records{Store: rows},
		Identities: identities,
	})
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(namespace, objects, observed, runtimeconfig.Catalog{}, manager, Options{
		Claims: environmentclaims.Disabled(), ServiceReaders: sets.New(peertls.CentralSamplerURI),
		Records: rows, MinimumIdleSuspendAfter: time.Minute,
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
	connection := grpcmethods.ServeTLS(t, peertls.EnvironmentControllerURI, methods, func(server *grpc.Server) {
		environmentpb.RegisterEnvironmentServiceServer(server, service)
	}, peertls.ActionsURI, peertls.CentralSamplerURI)
	return watchFixture{
		identities: revalidation, policy: policy,
		readerCtx: grpcmethods.Caller(ctx, peertls.CentralSamplerURI),
		objects:   objects, db: db, rows: rows, rpc: environmentpb.NewEnvironmentServiceClient(connection),
		target:       &identitypb.EnvironmentTarget{Namespace: namespace, Name: environmentName, Uid: string(environment.UID)},
		identityName: identity.Name, identityUID: identity.UID,
		ctx:     grpcmethods.WithActionDelegation(t, grpcmethods.Caller(ctx, peertls.ActionsURI), identity),
		lookups: &observed.lookups,
	}
}

// environment is the named Environment's row; the fixture's own when name is empty.
func (f watchFixture) environment(t *testing.T) *environmentapi.Environment {
	t.Helper()
	environment, err := f.rows.Get(f.ctx, types.NamespacedName{Namespace: f.target.Namespace, Name: f.target.Name})
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

// record writes environment as its row's next version, as another writer would, and sets its UID and resource version
// to the row's.
func (f watchFixture) record(t *testing.T, environment *environmentapi.Environment) {
	t.Helper()
	environment.Revision = ""
	recordstoretesting.Record(t, f.db, environment)
}

// forget deletes environment's row, as its removal does.
func (f watchFixture) forget(t *testing.T, environment *environmentapi.Environment) {
	t.Helper()
	recordstoretesting.Forget(t, f.db, environment.Key())
}

// recordAndAwaitRead records environment, then waits until the service has read it again: until it has made more
// Identity lookups since than one descriptor read in flight at the write can account for.
func (f watchFixture) recordAndAwaitRead(t *testing.T, environment *environmentapi.Environment) {
	t.Helper()
	before := f.lookups.Load()
	f.record(t, environment)
	for f.lookups.Load() <= before+2 {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-f.ctx.Done():
			t.Fatal("the service did not read the Environment again")
		}
	}
}

func TestWatchEnvironmentSendsCurrentStateUpdatesAndFreshReconnectSnapshot(t *testing.T) {
	f := newWatchFixture(t)
	environment := f.environment(t)
	environment.Status.OperatingMode = environmentapi.OperatingModeSuspended
	f.record(t, environment)
	gotResponse, err := f.rpc.GetEnvironment(f.ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: f.target.GetUid()})
	got := gotResponse.GetEnvironment()
	if err != nil || got.GetObservedState().GetOperatingMode() != environmentpb.OperatingMode_OPERATING_MODE_SUSPENDED {
		t.Fatalf("GetEnvironment on a suspended target = %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	stream, err := f.rpc.WatchEnvironment(ctx, &environmentpb.WatchEnvironmentRequest{EnvironmentUid: f.target.GetUid()})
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

	// A change the API does not show must not produce a duplicate snapshot just because observed_at changed.
	environment = f.environment(t)
	environment.Status.QuiesceAttempt = &environmentapi.QuiesceAttempt{RunnerPodUID: "test-unshown-quiesce-target", AttemptedAt: metav1.Now()}
	f.recordAndAwaitRead(t, environment)
	environment = f.environment(t)
	environment.Status.OperatingMode = environmentapi.OperatingModeRunning
	environment.Status.Conditions = []metav1.Condition{{
		Type: environmentapi.ConditionReady, Status: metav1.ConditionTrue, Reason: "RuntimeReady", LastTransitionTime: metav1.Now(),
	}}
	f.record(t, environment)
	ready, err := stream.Recv()
	if err != nil || ready.GetEnvironment().GetObservedState().GetReadiness().GetState() != environmentpb.ReadinessState_READINESS_STATE_READY {
		t.Fatalf("next snapshot = %v, %v, want Ready without an unchanged intermediate snapshot", ready, err)
	}
	// A controller condition can change independently of readiness and the live Pod.
	environment = f.environment(t)
	environment.Status.Conditions = append(environment.Status.Conditions, metav1.Condition{
		Type: "WorkspaceReady", Status: metav1.ConditionFalse, Reason: "WaitingForClaim", LastTransitionTime: metav1.Now(),
	})
	f.record(t, environment)
	update, err := stream.Recv()
	if conditions := update.GetEnvironment().GetObservedState().GetConditions(); err != nil || len(conditions) != 2 || conditions[1].GetReason() != "WaitingForClaim" {
		t.Fatalf("condition-only update = %v, %v", update, err)
	}
	cancel()
	if _, err := stream.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("canceled watch = %v, want Canceled", err)
	}

	reconnected, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{EnvironmentUid: f.target.GetUid()})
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
	environment := f.environment(t)
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: pod.Name, UID: string(pod.UID)}
	f.record(t, environment)
	stream, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{EnvironmentUid: f.target.GetUid()})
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
	gotResponse, err := f.rpc.GetEnvironment(f.ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: f.target.GetUid()})
	got := gotResponse.GetEnvironment()
	if err != nil || got.GetKubernetesDiagnostics().GetPod() != nil {
		t.Fatalf("same-name replacement GetEnvironment = %v, %v, want no current Pod", got, err)
	}
}

func TestWatchEnvironmentEndsWhenTargetOrIdentityBindingIsNoLongerAccessible(t *testing.T) {
	for _, change := range []string{"replace target", "delete target", "replace Identity", "delete Identity", "remove Identity binding"} {
		t.Run(change, func(t *testing.T) {
			f := newWatchFixture(t)
			target := &identitypb.EnvironmentTarget{Name: f.target.GetName(), Uid: f.target.GetUid()}
			stream, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{EnvironmentUid: target.GetUid()})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := stream.Recv(); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "replace target", "delete target":
				f.forget(t, f.environment(t))
				if change == "replace target" {
					replacement := environmentObject("")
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
				environment := f.environment(t)
				environment.Spec.Identity = nil
				f.record(t, environment)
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
			stream, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{EnvironmentUid: f.target.GetUid()})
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
		EnvironmentUid: environmentUID,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := stream.Recv()
	if err != nil || got.GetEnvironment().GetIdentityUid() != effective.UID {
		t.Fatalf("delegated watch = %v, %v, want the effective Identity", got, err)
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
				EnvironmentUid: environmentUID,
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
				EnvironmentUid: environmentUID,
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

func TestWatchEnvironmentsScopesAndIncludesEnvironmentsWithoutAccounts(t *testing.T) {
	f := newWatchFixture(t)
	other := environmentObject("")
	other.Namespace = f.target.Namespace
	other.Name = "other"
	f.record(t, other)
	own, err := f.rpc.WatchEnvironments(f.ctx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	ownRows := grpcstream.Opening(t, own)
	if len(ownRows) != 1 || ownRows[0].GetName() != environmentName {
		t.Fatalf("own snapshot = %v", ownRows)
	}
	all, err := f.rpc.WatchEnvironments(f.readerCtx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	allRows := grpcstream.Opening(t, all)
	if len(allRows) != 2 || allRows[0].GetName() != "other" || allRows[1].GetName() != environmentName {
		t.Fatalf("reader snapshot = %v", allRows)
	}
	f.forget(t, other)
	after, err := all.Recv()
	if err != nil || after.GetRemoved().GetUid() != string(other.UID) {
		t.Fatalf("after deletion = %v, %v; want UID-fenced removal", after, err)
	}
}

func TestCollectionWatchUpsertsAndRemovesOnIdentityBindingLoss(t *testing.T) {
	f := newWatchFixture(t)
	stream, err := f.rpc.WatchEnvironments(f.ctx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	initial := grpcstream.Opening(t, stream)
	if len(initial) != 1 {
		t.Fatalf("initial = %v", initial)
	}
	unshown := f.environment(t)
	unshown.Status.QuiesceAttempt = &environmentapi.QuiesceAttempt{RunnerPodUID: "test-unshown-quiesce-target", AttemptedAt: metav1.Now()}
	f.recordAndAwaitRead(t, unshown)
	environment := f.environment(t)
	environment.Spec.WakeOnSend = true
	f.record(t, environment)
	changed, err := stream.Recv()
	if err != nil || !changed.GetUpsert().GetConfiguration().GetWakeOnSend() {
		t.Fatalf("upsert = %v, %v", changed, err)
	}
	environment = f.environment(t)
	environment.Spec.Identity = nil
	f.record(t, environment)
	removed, err := stream.Recv()
	if err != nil || removed.GetRemoved().GetUid() != f.target.Uid {
		t.Fatalf("Identity binding loss = %v, %v", removed, err)
	}
}

func TestCollectionIdentityWatchRevalidatesIdleReplacementAndDeletion(t *testing.T) {
	for _, change := range []string{"replace Identity", "delete Identity"} {
		t.Run(change, func(t *testing.T) {
			f := newWatchFixture(t)
			stream, err := f.rpc.WatchEnvironments(f.ctx, &environmentpb.WatchEnvironmentsRequest{})
			if err != nil {
				t.Fatal(err)
			}
			initial := grpcstream.Opening(t, stream)
			if len(initial) != 1 || initial[0].GetName() != f.target.Name {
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

func TestCollectionWatchRevalidatesIdleDelegatedIdentity(t *testing.T) {
	f := newWatchFixture(t)
	stream, err := f.rpc.WatchEnvironments(f.ctx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Opening(t, stream)
	first := f.identities.calls.Load()
	for f.identities.calls.Load() < first+2 {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-f.ctx.Done():
			t.Fatal("idle credentials were not revalidated")
		}
	}
	other := environmentObject("")
	other.Namespace, other.Name = f.target.Namespace, "created"
	other.Spec.Identity = &environmentapi.IdentityRef{UID: f.identityUID}
	f.record(t, other)
	frame, err := stream.Recv()
	if err != nil || frame.GetUpsert().GetUid() != string(other.UID) {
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
	stream, err := f.rpc.WatchEnvironments(f.readerCtx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Opening(t, stream)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "vm-launcher", Namespace: f.target.Namespace},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "runner", Image: "test"}}},
	}
	if err := f.objects.Create(f.ctx, pod); err != nil {
		t.Fatal(err)
	}
	environment := f.environment(t)
	environment.Status.Incarnation = &environmentapi.Incarnation{Name: pod.Name, UID: string(pod.UID)}
	f.record(t, environment)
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
	stream, err := f.rpc.WatchEnvironments(f.readerCtx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	grpcstream.Opening(t, stream)
	old := f.environment(t)
	f.forget(t, old)
	removed, err := stream.Recv()
	if err != nil || removed.GetRemoved().GetUid() != string(old.UID) {
		t.Fatalf("removed = %v, %v", removed, err)
	}
	replacement := environmentObject("")
	replacement.Namespace = f.target.Namespace
	f.record(t, replacement)
	updated, err := stream.Recv()
	if err != nil || updated.GetUpsert().GetUid() != string(replacement.UID) || replacement.UID == old.UID {
		t.Fatalf("replacement = %v, %v (old uid %s)", updated, err, old.UID)
	}
}
