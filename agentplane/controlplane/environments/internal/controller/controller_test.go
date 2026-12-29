package controller

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	namespace       = "test-environments"
	environmentName = "test-environment"
	environmentUID  = "00000000-0000-4000-8000-00000000005a"
	// defaultTestIdentity is the Identity the fixture Environment acts as.
	defaultTestIdentity = "test-agent"
)

var (
	testNow        = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	environmentKey = client.ObjectKey{Namespace: namespace, Name: environmentName}
	request        = reconcile.Request{NamespacedName: environmentKey}
	pvcKey         = client.ObjectKey{Namespace: namespace, Name: attachedState}
	launchKey      = client.ObjectKey{Namespace: namespace, Name: LaunchConfigMapName(environmentName)}
)

// replaceSetup stores setup over the ConfigMap of its name, as Flux would.
func replaceSetup(t *testing.T, c client.Client, setup *corev1.ConfigMap) {
	t.Helper()
	if err := c.Update(t.Context(), setup); err != nil {
		t.Fatal(err)
	}
}

// recordDatabases maps each test controller's rows (*recordstore.Store) to the database behind them.
var recordDatabases sync.Map

// rememberRecordDatabase records db as the database behind rows for the rest of the test.
func rememberRecordDatabase(t *testing.T, rows *recordstore.Store, db *sql.DB) {
	t.Helper()
	recordDatabases.Store(rows, db)
	t.Cleanup(func() { recordDatabases.Delete(rows) })
}

// recordDatabase is the database behind r's rows.
func recordDatabase(t *testing.T, r *Reconciler) *sql.DB {
	t.Helper()
	db, ok := recordDatabases.Load(r.Rows)
	if !ok {
		t.Fatal("reconciler was not built by newReconciler or newCredentialReconciler")
	}
	return db.(*sql.DB)
}

// refuseRecordWrites makes the database behind r's rows refuse each write of an Environment to an object satisfying
// condition until allow is called (recordstoretesting.RefuseWrites).
func refuseRecordWrites(t *testing.T, r *Reconciler, condition string) (allow func()) {
	t.Helper()
	return recordstoretesting.RefuseWrites(t, recordDatabase(t, r), condition)
}

// newReconciler is a controller over the fixture Environment, recorded as a row with both its Volumes attached. setup is the
// ConfigMap its workload starts from, and selects its backend; nil is a Pod whose setup is missing. objects are the API
// server's.
func newReconciler(t *testing.T, running bool, setup *corev1.ConfigMap, objects ...client.Object) (*Reconciler, client.WithWatch) {
	t.Helper()
	backend := podBackend()
	if setup != nil {
		objects = append(objects, setup)
		if setup.Name == testVMSetup {
			backend = &environmentapi.Backend{KubernetesVM: &environmentapi.KubernetesVM{}}
		}
	}
	objects = append(objects, attachedClaim(attachedState, backend.StateLayout()), attachedClaim(attachedWorkspace, backend.WorkspaceLayout()))
	scheme := testscheme.New(t)
	addCertificateKind(scheme)
	rows, db := recordstoretesting.Listening(t)
	rememberRecordDatabase(t, rows, db)
	// A tracker without managed fields: the fake client's default one cannot convert KubeVirt's
	// uint64 fields.
	tracker := clienttesting.NewObjectTracker(scheme, serializer.NewCodecFactory(scheme).UniversalDecoder())
	podCount := 0
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjectTracker(tracker).WithObjects(objects...).
		WithStatusSubresource(&kubevirtv1.VirtualMachineInstance{}).
		WithIndex(&corev1.Event{}, eventObjectUID, eventInvolvedUID).
		WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			// The API server assigns a PVC UID on creation; the fake tracker does not.
			if _, claim := obj.(*corev1.PersistentVolumeClaim); claim && obj.GetUID() == "" {
				obj.SetUID(types.UID("uid-" + obj.GetName()))
			}
			// A Pod needs its server-assigned UID before the next credential reconcile can bind
			// the issued URI identity to this workload incarnation. Replacements get a new
			// UID so they cannot inherit the predecessor's quiescence or observations.
			if _, pod := obj.(*corev1.Pod); pod && obj.GetUID() == "" {
				podCount++
				uid := "uid-pod"
				if podCount > 1 {
					uid = fmt.Sprintf("uid-pod-%d", podCount)
				}
				obj.SetUID(types.UID(uid))
			}
			return fakeCertManagerCreate(ctx, c, obj, opts...)
		}}).Build()
	policy := policyservicetesting.New(t, namespace, peertls.EnvironmentControllerURI)
	identity := policy.CreateIdentityAndWait(t, defaultTestIdentity)
	// The fixture Environment stores the exact Identity created through PolicyService.
	environment := &environmentapi.Environment{
		Namespace: namespace, Name: environmentName, UID: environmentUID, Generation: 1, Revision: "1",
		Spec: environmentapi.EnvironmentSpec{
			Running: running, Identity: &environmentapi.IdentityRef{Name: identity.Name, UID: identity.UID},
			Backend: backend, HarnessStoreUID: "store", WorkspaceVolumeUID: "workspace",
		},
		Status: environmentapi.EnvironmentStatus{Volumes: &environmentapi.EnvironmentVolumes{
			State:     &environmentapi.StateBinding{Name: attachedState, UID: attachedClaimUID, Layout: backend.StateLayout()},
			Workspace: &environmentapi.WorkspaceBinding{Name: attachedWorkspace, UID: attachedClaimUID, Layout: backend.WorkspaceLayout()},
		}},
	}
	recordstoretesting.Record(t, db, environment)
	r := &Reconciler{
		Ownership: Ownership{Holder: "first", Duration: 3 * time.Minute},
		Claims:    environmentclaims.Disabled(),
		Kube:      NewKubernetesBackend(c, c, true, rows), Quiescer: &fakeQuiescer{},
		States:      NewRuntimeStates(nil, func() time.Time { return testNow }),
		Credentials: policy.WorkloadLifecycle(t), Identities: policy.View(), Now: func() time.Time { return testNow },
		Rows: rows, Namespace: namespace, PodSetup: testPodSetup, VMSetup: testVMSetup,
	}
	registerIdentities(t, r, policy, identity)
	return r, c
}

func TestMain(m *testing.M) {
	os.Exit(recordstoretesting.RunTests(func() int { return policyservicetesting.RunTests(m.Run) }))
}

// deleteIdentity deletes identity as Flux pruning would and returns once r's view no longer holds it.
func deleteIdentity(t *testing.T, r *Reconciler, identity auth.Identity) {
	t.Helper()
	policyOf(t, r).DeleteOutOfBandAndWait(t, identity)
}

func reconcileOnce(t *testing.T, r *Reconciler) {
	t.Helper()
	for attempt := 0; attempt < 5; attempt++ {
		issueCredential(t, r, environmentKey)
		if _, err := r.Reconcile(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		environment, err := r.Rows.Get(context.Background(), environmentKey)
		if errors.Is(err, recordstore.ErrNotFound) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		condition := meta.FindStatusCondition(environment.Status.Conditions, environmentapi.ConditionRunning)
		credentialPending := condition != nil && slices.Contains([]string{"Requested", "CertificatePending", "CertificateSecretPending", "RunnerCredentialPending"}, condition.Reason)
		pod := getPod(t, r.Kube.client)
		incarnationPending := condition != nil && condition.Reason == "Starting" &&
			(environment.Spec.Running || !environment.DeletionTimestamp.IsZero()) && pod != nil &&
			(environment.Status.Incarnation == nil || environment.Status.Incarnation.UID != string(pod.UID))
		if !credentialPending && !incarnationPending {
			return
		}
	}
	t.Fatalf("Environment Runtime credential stayed pending after 5 fake-signer reconciles: %s", runningReason(t, r))
}

func getEnvironment(t *testing.T, r *Reconciler) *environmentapi.Environment {
	t.Helper()
	environment, err := r.Rows.Get(context.Background(), environmentKey)
	if err != nil {
		t.Fatal(err)
	}
	return environment
}

// changeSpec writes what change makes of the fixture Environment's spec, as EnvironmentService does.
func changeSpec(t *testing.T, r *Reconciler, change func(*environmentapi.EnvironmentSpec)) {
	t.Helper()
	environment := getEnvironment(t, r)
	change(&environment.Spec)
	if err := r.Rows.WriteSpec(context.Background(), environment); err != nil {
		t.Fatal(err)
	}
}

// recordLegacySpec bypasses current writer validation to model a historical row that predates exact Identity pins.
func recordLegacySpec(t *testing.T, r *Reconciler, change func(*environmentapi.EnvironmentSpec)) {
	t.Helper()
	environment := getEnvironment(t, r)
	change(&environment.Spec)
	recordLegacyEnvironment(t, r, environment)
}

func recordLegacyEnvironment(t *testing.T, r *Reconciler, environment *environmentapi.Environment) {
	t.Helper()
	recordstoretesting.Record(t, recordDatabase(t, r), environment)
}

// makeLegacy leaves the fixture Environment as one whose deletion began before specs existed: it names no backend or Volume,
// and owns the claims these bindings name.
func makeLegacy(t *testing.T, r *Reconciler, c client.Client) (state, workspace client.ObjectKey) {
	t.Helper()
	environment := getEnvironment(t, r)
	own := func(name string) client.ObjectKey {
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace, Name: name, UID: types.UID("uid-" + name), Labels: environmentLabels(environment),
		}}
		if err := c.Create(t.Context(), pvc); err != nil {
			t.Fatal(err)
		}
		return client.ObjectKeyFromObject(pvc)
	}
	state, workspace = own(StateVolumeName(environmentName)), own(environmentName+"-workspace")
	volumes := environment.Status.Volumes
	volumes.State.Name, volumes.State.UID = state.Name, "uid-"+state.Name
	volumes.Workspace.Name, volumes.Workspace.UID = workspace.Name, "uid-"+workspace.Name
	environment.Spec.Backend, environment.Spec.HarnessStoreUID, environment.Spec.WorkspaceVolumeUID = nil, "", ""
	recordLegacyEnvironment(t, r, environment)
	return state, workspace
}

func setRunning(t *testing.T, r *Reconciler, running bool) {
	t.Helper()
	changeSpec(t, r, func(spec *environmentapi.EnvironmentSpec) { spec.Running = running })
}

// getOrNil is the T at key, or nil when there is none.
func getOrNil[T any, PT interface {
	*T
	client.Object
}](t *testing.T, c client.Client, key client.ObjectKey) PT {
	t.Helper()
	object := PT(new(T))
	if err := c.Get(context.Background(), key, object); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		t.Fatal(err)
	}
	return object
}

func getPod(t *testing.T, c client.Client) *corev1.Pod {
	t.Helper()
	return getOrNil[corev1.Pod](t, c, environmentKey)
}

func getPVC(t *testing.T, c client.Client) *corev1.PersistentVolumeClaim {
	t.Helper()
	return getOrNil[corev1.PersistentVolumeClaim](t, c, pvcKey)
}

func getRuntimePVC(t *testing.T, c client.Client) *corev1.PersistentVolumeClaim {
	t.Helper()
	return getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKey{Namespace: namespace, Name: environmentName + "-runtime"})
}

func runningReason(t *testing.T, r *Reconciler) string {
	t.Helper()
	condition := meta.FindStatusCondition(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionRunning)
	if condition == nil {
		t.Fatal("no Running condition")
	}
	return condition.Reason
}

func getReadyCondition(t *testing.T, r *Reconciler) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionReady)
	if condition == nil {
		t.Fatal("no Ready condition")
	}
	return condition
}

func setPodReady(t *testing.T, c client.Client, pod *corev1.Pod, ready corev1.ConditionStatus) {
	t.Helper()
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}
	if err := c.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
}

func getCondition(t *testing.T, r *Reconciler, conditionType string) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(getEnvironment(t, r).Status.Conditions, conditionType)
	if condition == nil {
		t.Fatalf("no %s condition", conditionType)
	}
	return condition
}

func TestIncompleteOwnershipCannotEnterWriter(t *testing.T) {
	t.Parallel()
	for _, ownership := range []Ownership{{}, {Duration: 2 * time.Minute}, {Holder: "controller"}} {
		r := Reconciler{Ownership: ownership, WithWriter: func(context.Context, string, func(context.Context) error) error {
			t.Fatal("entered writer with incomplete ownership")
			return nil
		}}
		if _, err := r.Reconcile(t.Context(), request); err == nil {
			t.Fatalf("accepted incomplete ownership: %+v", ownership)
		}
	}
}

func TestColdReplicaCannotWithdrawOwnedRoute(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	r.Ownership.Duration = 2 * time.Minute
	reconcileOnce(t, r)
	p := getPod(t, c)
	p.Status.PodIP = "10.0.0.1"
	setPodReady(t, c, p, corev1.ConditionTrue)
	connect(t, r, string(p.UID))
	obs := r.States.active[environmentKey]
	obs.snapshot.Target = obs.target
	reconcileOnce(t, r)
	a := getEnvironment(t, r).Status.RuntimeAssignment
	if a == nil || a.Admission != environmentapi.RuntimeServing {
		t.Fatalf("fixture expected serving, got %+v", a)
	}
	next := restartController(r, c, &fakeQuiescer{})
	next.Ownership.Holder = "next"
	reconcileOnce(t, next)
	b := getEnvironment(t, next).Status.RuntimeAssignment
	reconcileOnce(t, r)
	d := getEnvironment(t, r).Status.RuntimeAssignment
	if b.Admission != environmentapi.RuntimeServing || a.Generation != d.Generation {
		t.Fatalf("unchanged Pod: %s(%d) -> %s(%d) -> %s(%d)", a.Admission, a.Generation, b.Admission, b.Generation, d.Admission, d.Generation)
	}
}

func TestEnvironmentIsReadyWhileItsPodIsReadyAndItsRuntimeConnected(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.UID = "uid-pod"
	if err := c.Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setPodReady(t, c, getPod(t, c), corev1.ConditionFalse)
	connect(t, r, "uid-pod")
	reconcileOnce(t, r)
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "PodNotReady" {
		t.Errorf("Ready = %s/%s with a running Pod that is not Ready, want False/PodNotReady", got.Status, got.Reason)
	}
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	reconcileOnce(t, r)
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionTrue {
		t.Errorf("Ready = %s/%s with a Ready Pod and a connected Environment Runtime, want True", got.Status, got.Reason)
	}
	if got := getCondition(t, r, environmentapi.ConditionWorkloadReady); got.Status != metav1.ConditionTrue {
		t.Errorf("WorkloadReady = %s/%s, want True", got.Status, got.Reason)
	}
}

func TestStatusConditionsUseRuntimeStateSnapshot(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	environment := getEnvironment(t, r)
	publishSnapshot(t, r, "uid-pod", EnvironmentRuntimeFacts{})
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: environmentName, UID: "uid-pod"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	if _, err := r.updateStatus(context.Background(), environment, workload{pod: pod, runtimeIncarnationPublished: true}, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, conditionType := range []string{environmentapi.ConditionEnvironmentRuntimeConnected, environmentapi.ConditionReady} {
		condition := getCondition(t, r, conditionType)
		if condition.Status != metav1.ConditionTrue {
			t.Errorf("%s = %s/%s, want True from the current Runtime snapshot", conditionType, condition.Status, condition.Reason)
		}
	}
}

func TestAutosuspendBlockersRequireTheCurrentConnectedIncarnationAndDoNotChurn(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	setIdleSuspendAfter(t, r, durationPtr(idleSuspendAfter))
	facts := EnvironmentRuntimeFacts{AutosuspendBlockers: []environmentapi.AutosuspendBlocker{{
		Reason: environmentapi.AutosuspendBlockerAdmission,
	}}}
	publishSnapshot(t, r, "uid-pod", facts)
	reconcileOnce(t, r)
	environment := getEnvironment(t, r)
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionTrue {
		t.Fatalf("Ready = %s/%s during command admission, want True", got.Status, got.Reason)
	}
	if len(environment.Status.IdleSuspendBlockers) != 1 || environment.Status.IdleSuspendBlockers[0].Reason != environmentapi.AutosuspendBlockerAdmission {
		t.Fatalf("blockers = %+v while the current Environment Runtime is connected during admission", environment.Status.IdleSuspendBlockers)
	}
	resourceVersion := environment.Revision
	reconcileOnce(t, r)
	if unchanged := getEnvironment(t, r); unchanged.Revision != resourceVersion {
		t.Fatalf("identical blockers caused status churn: resourceVersion %q -> %q", resourceVersion, unchanged.Revision)
	}

	publishSnapshot(t, r, "uid-earlier-incarnation", facts)
	reconcileOnce(t, r)
	if got := getEnvironment(t, r).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("blockers from an earlier incarnation were published: %+v", got)
	}
	if got := getCondition(t, r, environmentapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Fatalf("EnvironmentRuntimeConnected = %s/%s without a current-incarnation snapshot", got.Status, got.Reason)
	}

	r.Now = func() time.Time { return testNow }
	publishSnapshot(t, r, "uid-pod", facts)
	r.Now = func() time.Time { return testNow.Add(2 * time.Minute) }
	reconcileOnce(t, r)
	if got := getEnvironment(t, r).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("expired Environment Runtime facts were published: %+v", got)
	}
	if got := getCondition(t, r, environmentapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "ConnectionLost" {
		t.Fatalf("EnvironmentRuntimeConnected = %s/%s after Runtime state expired", got.Status, got.Reason)
	}

	r.Now = func() time.Time { return testNow }
	setIdleSuspendAfter(t, r, nil)
	reconcileOnce(t, r)
	if got := getEnvironment(t, r).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("disabled autosuspend published blockers: %+v", got)
	}
	resourceVersion = getEnvironment(t, r).Revision
	r.Now = func() time.Time { return testNow }
	facts.AutosuspendBlockers = []environmentapi.AutosuspendBlocker{{Reason: environmentapi.AutosuspendBlockerAdmission}}
	publishSnapshot(t, r, "uid-pod", facts)
	reconcileOnce(t, r)
	if written := getEnvironment(t, r).Revision; written != resourceVersion {
		t.Fatalf("a blocker-only change wrote the Environment record while autosuspend was disabled: resourceVersion %q -> %q", resourceVersion, written)
	}
}

func TestEnvironmentWhoseRuntimeNeverConnectedIsNotReady(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	result, err := r.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got := getCondition(t, r, environmentapi.ConditionWorkloadReady); got.Status != metav1.ConditionTrue {
		t.Errorf("WorkloadReady = %s/%s with a Ready Pod, want True", got.Status, got.Reason)
	}
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Errorf("Ready = %s/%s, want False/NeverConnected", got.Status, got.Reason)
	}
	if result.RequeueAfter != r.Ownership.Duration/3 {
		t.Errorf("requeue = %s, want only ownership renewal until the Runtime connects", result.RequeueAfter)
	}
}

func TestRuntimeOfAnEarlierIncarnationDoesNotMakeTheEnvironmentReady(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.UID = "uid-pod"
	if err := c.Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	connect(t, r, "uid-earlier-pod")
	reconcileOnce(t, r)
	if got := getCondition(t, r, environmentapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Errorf("EnvironmentRuntimeConnected = %s/%s without a current-incarnation snapshot, want False/NeverConnected", got.Status, got.Reason)
	}
}

func TestRuntimeObservationDropIsToleratedUntilTheGraceLapses(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	reconcileOnce(t, r)
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionTrue {
		t.Fatalf("Ready = %s/%s with a connected Environment Runtime, want True", got.Status, got.Reason)
	}
	// A lost stream remains connected through the one-minute reconnect grace.
	r.Now = func() time.Time { return testNow.Add(45 * time.Second) }
	result, err := r.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionTrue {
		t.Errorf("Ready = %s/%s inside the grace, want True", got.Status, got.Reason)
	}
	if want := runtimeStateTimeout + runtimeDisconnectGrace - 45*time.Second; result.RequeueAfter != want {
		t.Errorf("requeue = %s, want %s, when the observation grace expires", result.RequeueAfter, want)
	}
	r.Now = func() time.Time { return testNow.Add(2 * time.Minute) }
	if result := reconcileResult(t, r); result.RequeueAfter != r.Ownership.Duration/3 {
		t.Errorf("requeue = %s for a lapsed connection, want only ownership renewal until the next snapshot", result.RequeueAfter)
	}
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "ConnectionLost" {
		t.Errorf("Ready = %s/%s past the grace, want False/ConnectionLost", got.Status, got.Reason)
	}
	if pod := getPod(t, c); !pod.DeletionTimestamp.IsZero() {
		t.Error("the Pod is deleted because its connection lapsed; nothing is replaced for it")
	}
}

func TestEnvironmentThatIsNotRunningIsNotReadyForTheSameReason(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	got := getReadyCondition(t, r)
	if got.Status != metav1.ConditionFalse || got.Reason != runningReason(t, r) {
		t.Errorf("Ready = %s/%s before the Pod runs, want False with the Running reason %s", got.Status, got.Reason, runningReason(t, r))
	}
}

func TestRunningEnvironmentGetsAPod(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)

	pod := getPod(t, c)
	if pod == nil {
		t.Fatal("no Pod")
	}
	// An Environment need not be a Kubernetes object, so nothing it makes may depend on one for garbage collection.
	if len(pod.OwnerReferences) != 0 {
		t.Errorf("Pod owner references = %v, want none", pod.OwnerReferences)
	}
	if pod.Labels[reference.EnvironmentNameLabel] != environmentName || pod.Labels[reference.EnvironmentOwnerUIDLabel] != environmentUID ||
		pod.Labels[reference.EnvironmentLabel] != environmentName || pod.Labels[reference.EnvironmentUIDLabel] != environmentUID ||
		pod.Labels["app.kubernetes.io/name"] != "test-runner" {
		t.Errorf("Pod labels = %v", pod.Labels)
	}
	if status := getEnvironment(t, r).Status; status.Incarnation == nil || status.Incarnation.Name != environmentName {
		t.Errorf("status incarnation = %v", status.Incarnation)
	}
	if reason := runningReason(t, r); reason != "Starting" {
		t.Errorf("Running reason = %s, want Starting before the Pod runs", reason)
	}
}

func TestUnschedulablePodConditionReachesEnvironmentReady(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.Status.Phase = corev1.PodPending
	pod.Status.Conditions = []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
		Reason: "Unschedulable", Message: "0/2 nodes are available: PVC is not bound",
	}}
	if err := c.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}

	reconcileOnce(t, r)
	if got := getCondition(t, r, environmentapi.ConditionRunning); got.Reason != "Unschedulable" || got.Message != "0/2 nodes are available: PVC is not bound" {
		t.Errorf("Running = %s: %q, want the PodScheduled failure", got.Reason, got.Message)
	}
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "Unschedulable" || got.Message != "0/2 nodes are available: PVC is not bound" {
		t.Errorf("Ready = %s/%s: %q, want the PodScheduled failure", got.Status, got.Reason, got.Message)
	}
}

func TestStartingPodReportsWhatItsLatestEventSaysItWaitsOn(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.Status.Phase = corev1.PodPending
	if err := c.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	event := func(name, reason, message string, at time.Time, about types.UID) *corev1.Event {
		return &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Namespace: namespace, Name: name},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: namespace, Name: pod.Name, UID: about},
			Reason:         reason, Message: message, LastTimestamp: metav1.NewTime(at),
		}
	}
	for _, e := range []*corev1.Event{
		event("scheduled", "Scheduled", "Successfully assigned", testNow.Add(-3*time.Minute), pod.UID),
		event("pulling", "Pulling", `Pulling image "test-image:v1"`, testNow.Add(-2*time.Minute), pod.UID),
		// About an earlier Pod of the same name: not this incarnation's.
		event("earlier-pod", "Failed", "an earlier Pod's failure", testNow, "uid-earlier-pod"),
	} {
		if err := c.Create(context.Background(), e); err != nil {
			t.Fatal(err)
		}
	}

	reconcileOnce(t, r)
	if got := getReadyCondition(t, r); got.Reason != "PullingImage" || !strings.Contains(got.Message, `Pulling image "test-image:v1"`) {
		t.Errorf("Ready = %s: %q, want the image pull", got.Reason, got.Message)
	}

	if err := c.Create(context.Background(), event("mount", "FailedMount", "MountVolume.SetUp failed", testNow.Add(-time.Minute), pod.UID)); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if got := getReadyCondition(t, r); got.Reason != "Starting" || !strings.Contains(got.Message, "MountVolume.SetUp failed") {
		t.Errorf("Ready = %s: %q, want Starting with the latest event", got.Reason, got.Message)
	}
}

func TestStoppedEnvironmentKeepsStateVolumeWithoutPod(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	if getPVC(t, c) == nil {
		t.Fatal("a stopped Environment still holds its state PVC")
	}
	if getPod(t, c) != nil {
		t.Fatal("a stopped Environment has a Pod")
	}
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageStopped {
		t.Errorf("stopStage = %q, want Stopped", stage)
	}
}

func TestStopDeletesPodAndKeepsStateVolume(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("stopping left the Pod")
	}
	if getPVC(t, c) == nil {
		t.Fatal("stopping deleted the state PVC")
	}
	reconcileOnce(t, r)
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageStopped {
		t.Errorf("stopStage = %q, want Stopped", stage)
	}
	if incarnation := getEnvironment(t, r).Status.Incarnation; incarnation != nil {
		t.Errorf("a stopped Environment reports incarnation %v", incarnation)
	}
}

func TestStartReadsTheSetupAsItIsThen(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)

	replaceSetup(t, c, podSetupConfigMap("test-image:v2"))
	setRunning(t, r, true)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil || pod.Spec.Containers[0].Image != "test-image:v2" {
		t.Fatalf("restarted Pod = %v, want the updated setup's image", pod)
	}
}

func TestCachedPodMissDoesNotReplaceRunningPod(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	original := getPod(t, c)
	if original == nil {
		t.Fatal("expected Pod")
	}
	r.Kube.client = interceptor.NewClient(c, interceptor.Funcs{Get: func(ctx context.Context, api client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if _, pod := obj.(*corev1.Pod); pod {
			return apierrors.NewNotFound(corev1.Resource("pods"), key.Name)
		}
		return api.Get(ctx, key, obj, opts...)
	}})
	if _, err := r.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	r.Kube.client = c
	reconcileOnce(t, r)
	if pod := getPod(t, c); pod == nil || pod.UID != original.UID {
		t.Fatalf("cache miss caused replacement of %s", original.UID)
	}
}

func TestSuspendAfterSetupDeletion(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	if err := c.Delete(t.Context(), podSetupConfigMap("")); err != nil {
		t.Fatal(err)
	}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if getPod(t, c) == nil || r.Quiescer.(*fakeQuiescer).calls == 0 {
		t.Fatalf("expected quiescence before suspension: %s", runningReason(t, r))
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("sealed Pod did not stop")
	}
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if getPod(t, c) != nil || runningReason(t, r) != "SetupInvalid" {
		t.Fatal("resumed without the setup")
	}
}

func TestPodGoneOnItsOwnIsReplaced(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	first := getPod(t, c)
	if err := c.Delete(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a running Environment whose Pod went away got no new one")
	}
	if getPVC(t, c) == nil {
		t.Fatal("the state PVC did not survive the Pod")
	}
}

func TestEndedPodIsDeleted(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.Status.Phase = corev1.PodFailed
	if err := c.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if reason := runningReason(t, r); reason != "PodEnded" {
		t.Errorf("Running reason = %s, want PodEnded", reason)
	}
	if getPod(t, c) != nil {
		t.Fatal("the ended Pod was not deleted to make way for the next incarnation")
	}
}

func TestSuspendedThenResumedPodRunsTheCurrentSetupAndRecordsItsSpec(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	before := getPod(t, c)
	replaceSetup(t, c, podSetupConfigMap("test-image:v2"))
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	seedNamespaceLaunch(t, c)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	after := getPod(t, c)
	if after == nil || after.Spec.Containers[0].Image != "test-image:v2" {
		t.Fatalf("the resumed Pod does not run the current setup's image: %v", after)
	}
	_, launch := getLaunch(t, c)
	checkLaunchPin(t, launch, after.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey])
	if after.Annotations[RenderedSpecAnnotation] == before.Annotations[RenderedSpecAnnotation] {
		t.Error("the rendered spec was not recorded afresh for the new incarnation")
	}
}

// An Environment whose setup, existing children or cluster the controller cannot use starts no workload, and its Running
// condition says why.
func TestUnrunnableEnvironmentStartsNoWorkload(t *testing.T) {
	t.Parallel()
	const image = "test-image:v1"
	pod := func(podJSON string) *corev1.ConfigMap {
		setup := podSetupConfigMap(image)
		setup.Data["pod.json"] = podJSON
		return setup
	}
	vm := func(vmJSON string) *corev1.ConfigMap {
		setup := vmSetupConfigMap(image)
		setup.Data["vm.json"] = vmJSON
		return setup
	}
	for _, tc := range []struct {
		name, reason string
		setup        *corev1.ConfigMap
		objects      []client.Object
		noKubeVirt   bool
	}{
		{name: "missing setup", reason: "SetupInvalid"},
		{name: "setup without an image", reason: "SetupInvalid", setup: podSetupConfigMap("")},
		{name: "Pod setup without an Environment Runtime", reason: "SetupInvalid", setup: pod(`{"spec": {"containers": [
			{"name": "codex-executor", "image": "tools", "volumeMounts": [{"name": "workspace", "mountPath": "/workspace"}]}]}}`)},
		{name: "Pod setup without an executor", reason: "SetupInvalid", setup: pod(`{"spec": {"containers": [
			{"name": "environment-runtime", "image": "tools", "volumeMounts": [{"name": "workspace", "mountPath": "/workspace"}]}]}}`)},
		{name: "Pod setup that mounts no workspace", reason: "SetupInvalid", setup: pod(`{"spec": {"containers": [
			{"name": "environment-runtime", "image": "tools"}, {"name": "codex-executor", "image": "tools"}]}}`)},
		{name: "Pod setup defining the state volume", reason: "SetupInvalid", setup: pod(`{"spec": {
			"volumes": [{"name": "state", "emptyDir": {}}],
			"containers": [{"name": "environment-runtime", "image": "tools"},
				{"name": "codex-executor", "image": "tools", "volumeMounts": [{"name": "workspace", "mountPath": "/workspace"}]}]}}`)},
		{name: "VM setup without an instance", reason: "SetupInvalid", setup: vm(`{}`)},
		{name: "VM setup without a workspace disk", reason: "SetupInvalid", setup: vm(`{"template": {"spec": {"domain": {"devices": {}}}}}`)},
		{name: "VM setup defining the workspace volume", reason: "SetupInvalid", setup: vm(`{"template": {"spec": {
			"domain": {"devices": {"disks": [{"name": "workspace", "disk": {}}]}},
			"volumes": [{"name": "workspace", "emptyDisk": {"capacity": "1Gi"}}]}}}`)},
		{name: "foreign launch ConfigMap", reason: "ConfigMapConflict", setup: podSetupConfigMap(image), objects: []client.Object{
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: LaunchConfigMapName(environmentName)}},
		}},
		{name: "VM without KubeVirt", reason: "KubeVirtMissing", setup: vmSetupConfigMap(image), noKubeVirt: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c := newReconciler(t, true, tc.setup, tc.objects...)
			r.Kube.kubeVirt = !tc.noKubeVirt
			reconcileOnce(t, r)
			if pod, vm := getPod(t, c), getVM(t, c); pod != nil || vm != nil {
				t.Fatalf("started a workload: Pod=%v VM=%v", pod, vm)
			}
			if reason := runningReason(t, r); reason != tc.reason {
				t.Errorf("Running reason = %s, want %s", reason, tc.reason)
			}
		})
	}
}

// fakeQuiescer answers every seal with result, or err, and remembers the idle-since token of the last
// conditional request.
type fakeQuiescer struct {
	result      QuiesceResult
	err         error
	calls       int
	before      func()
	ifIdleSince *time.Time
}

func (f *fakeQuiescer) Quiesce(_ context.Context, _ *environmentapi.Environment, ifIdleSince *time.Time) (QuiesceResult, error) {
	f.calls++
	f.ifIdleSince = ifIdleSince
	if f.before != nil {
		f.before()
	}
	return f.result, f.err
}

// quiesceSessions is the Environment Runtime publishing its completed stage after a connected Environment was asked to seal.
func quiesceSessions(t *testing.T, r *Reconciler) {
	t.Helper()
	publishQuiesceStage(t, r, QuiesceQuiesced)
	reconcileOnce(t, r)
}

// publishSnapshot simulates a verified Runtime WatchState snapshot delivered to the
// leader-local Environment Controller state manager.
func publishSnapshot(t *testing.T, r *Reconciler, runtimeUID string, facts EnvironmentRuntimeFacts) {
	t.Helper()
	if r.States == nil {
		r.States = NewRuntimeStates(nil, r.Now)
	}
	environment := getEnvironment(t, r)
	pod := getPod(t, r.Kube.client)
	if pod == nil {
		pod = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: environment.Namespace, Name: environment.Name}}
	}
	pod.UID = types.UID(runtimeUID)
	key := environment.Key()
	r.States.mu.Lock()
	current := r.States.active[key]
	generation := uint64(0)
	if current != nil && current.snapshot.PodUID == runtimeUID && current.snapshot.BootID == "test-runner-boot" {
		generation = current.snapshot.Generation
	}
	if generation == 0 {
		r.States.nextGeneration++
		generation = r.States.nextGeneration
	}
	r.States.active[key] = &runtimeObservation{
		target: runtimeTarget(environment, pod, pod.Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey]),
		cancel: func() {}, generation: generation,
		snapshot: RuntimeSnapshot{
			EnvironmentUID: environment.UID, PodUID: runtimeUID, BootID: "test-runner-boot",
			LastSeen: r.Now(), Connected: true, Generation: generation, Facts: facts,
		},
	}
	r.States.mu.Unlock()
}

func connect(t *testing.T, r *Reconciler, runtimeUID string) {
	t.Helper()
	publishSnapshot(t, r, runtimeUID, EnvironmentRuntimeFacts{})
}

func currentRuntimeFacts(t *testing.T, r *Reconciler) (string, EnvironmentRuntimeFacts) {
	t.Helper()
	environment := getEnvironment(t, r)
	if environment.Status.Incarnation != nil {
		podUID := environment.Status.Incarnation.UID
		return podUID, r.States.Snapshot(environment, podUID).Facts
	}
	if pod := getPod(t, r.Kube.client); pod != nil {
		podUID := string(pod.UID)
		return podUID, r.States.Snapshot(environment, podUID).Facts
	}
	t.Fatal("cannot publish Runtime facts without a current incarnation")
	return "", EnvironmentRuntimeFacts{}
}

func updateRuntimeFacts(t *testing.T, r *Reconciler, update func(*EnvironmentRuntimeFacts)) {
	t.Helper()
	podUID, facts := currentRuntimeFacts(t, r)
	update(&facts)
	publishSnapshot(t, r, podUID, facts)
}

func TestDeletionSealsAnAcceptedIncarnationWithoutARuntimeSnapshot(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	r.Quiescer.(*fakeQuiescer).err = errors.New("Environment Runtime unavailable after controller takeover")
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("deletion removed the Pod before sealing the accepted incarnation")
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 1 {
		t.Errorf("quiesce calls = %d without a local Runtime snapshot, want one conservative seal", calls)
	}
	if meta.IsStatusConditionTrue(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionQuiesced) {
		t.Error("an unreachable accepted incarnation was recorded as sealed")
	}
}

func TestDeletionWaitsForRuntimeToSealAndFlush(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	quiescer := r.Quiescer.(*fakeQuiescer)
	deleteEnvironment(t, r)
	quiescer.err = errors.New("Environment Runtime unreachable")
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || result.RequeueAfter != quiesceDeadline || quiescer.calls != 1 {
		t.Fatalf("a failed quiesce schedules one bounded retry: calls=%d, %v, %v", quiescer.calls, result, err)
	}
	if getPod(t, c) == nil || meta.IsStatusConditionTrue(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionQuiesced) {
		t.Fatal("the Environment counted as sealed before the Environment Runtime reported it")
	}
	quiescer.err = nil
	quiescer.result = QuiesceResult{Quiescing: true}
	result, err = r.Reconcile(context.Background(), request)
	if err != nil || result.RequeueAfter != quiesceDeadline || quiescer.calls != 1 {
		t.Fatalf("a repeated reconcile is held to the saved deadline: calls=%d, %v, %v", quiescer.calls, result, err)
	}
	// The Runtime fact completes promptly without another Quiesce call.
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Pod outlived a quiesced Environment Runtime")
	}
}

func deleteEnvironment(t *testing.T, r *Reconciler) {
	t.Helper()
	if err := r.Rows.RequestDeletion(context.Background(), getEnvironment(t, r)); err != nil {
		t.Fatal(err)
	}
}

func TestDeletionChecksLiveChildrenBeforeReleasingRecord(t *testing.T) {
	t.Parallel()
	r, live := newReconciler(t, false, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	// A suspended Environment may retain the launch from a previous run.
	box := getEnvironment(t, r)
	if gate, err := r.Kube.ensureLaunch(t.Context(), box, requestIssued(t, r, box, nil)); gate != nil || err != nil {
		t.Fatalf("seed retained launch: %v, %v", gate, err)
	}
	stateKey, _ := makeLegacy(t, r, live)
	if getOrNil[corev1.ConfigMap](t, live, launchKey) == nil {
		t.Fatal("fixture: expected launch config")
	}
	deleteEnvironment(t, r)
	// The informer has not delivered either add. The API reader and writer
	// still see the real objects.
	r.Kube.client = interceptor.NewClient(live, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return nil
		},
	})
	reconcileOnce(t, r)
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Fatalf("stop stage = %s; want Deleting until the live API confirms absence", stage)
	}
	if getOrNil[corev1.PersistentVolumeClaim](t, live, stateKey) != nil || getOrNil[corev1.ConfigMap](t, live, launchKey) != nil {
		t.Fatal("live children survived teardown")
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(t.Context(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("expected teardown to finish: %v", err)
	}
}

// Such a row was already being deleted when its template became unusable, so it never got a spec or a Volume.
func TestDeletionWithoutASpec(t *testing.T) {
	t.Parallel()
	// Its name, but not its label: another writer's.
	foreign := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: StateVolumeName(environmentName)}}
	r, c := newReconciler(t, false, nil, foreign)
	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) {
		spec.Backend, spec.HarnessStoreUID, spec.WorkspaceVolumeUID = nil, "", ""
	})
	environment := getEnvironment(t, r)
	environment.Status.Volumes = nil
	recordLegacyEnvironment(t, r, environment)
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(t.Context(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("missing spec prevented deletion: %v", err)
	}
	if getPod(t, c) != nil {
		t.Error("an Environment that never ran was started to seal")
	}
	if getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(foreign)) == nil {
		t.Error("deleting an Environment deleted a state PVC it never created")
	}
}

func TestDeletionWithoutASpecCannotRestartALostRuntime(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	stateKey, _ := makeLegacy(t, r, c)
	if err := c.Delete(t.Context(), getPod(t, c)); err != nil {
		t.Fatal(err)
	}
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if reason := runningReason(t, r); reason != "SpecMissing" || getPod(t, c) != nil {
		t.Fatalf("Running reason = %s, Pod = %v; want SpecMissing and no Pod", reason, getPod(t, c))
	}
	if getOrNil[corev1.PersistentVolumeClaim](t, c, stateKey) == nil {
		t.Fatal("deleted the unsealed Sessions")
	}
}

func TestDeletionSealsThenRemovesPodThenStateVolume(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	if record := policyOf(t, r).Workload(t, namespace, environmentName); record.Holder != (registration.Environment{Name: environmentName, UID: types.UID(environmentUID)}) {
		t.Fatalf("the running Environment's registration = %+v, want one held by the Environment", record)
	}
	stateKey, workspaceKey := makeLegacy(t, r, c)
	owned := func(key client.ObjectKey) *corev1.PersistentVolumeClaim {
		return getOrNil[corev1.PersistentVolumeClaim](t, c, key)
	}
	r.Quiescer.(*fakeQuiescer).err = errors.New("Environment Runtime unreachable")
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil || owned(stateKey) == nil || owned(workspaceKey) == nil {
		t.Fatal("deletion removed the Pod or a retained PVC before the Sessions were sealed")
	}
	if incarnation := getEnvironment(t, r).Status.Incarnation; incarnation == nil || incarnation.Name != environmentName || incarnation.UID != "uid-pod" {
		t.Fatalf("deletion dropped the live Environment Runtime route before it sealed: incarnation=%v", incarnation)
	}
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageQuiescing {
		t.Errorf("stopStage = %q, want Quiescing", stage)
	}

	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("deletion left the Pod once the Sessions were sealed")
	}
	if owned(stateKey) == nil || owned(workspaceKey) == nil {
		t.Fatal("a retained PVC went in the same step as the Pod, while the Pod could still be writing")
	}
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Errorf("stopStage = %q while the sealed Environment's workload goes, want Deleting", stage)
	}
	reconcileOnce(t, r)
	if owned(stateKey) != nil || owned(workspaceKey) != nil || getOrNil[corev1.ConfigMap](t, c, launchKey) != nil {
		t.Fatal("a retained PVC or the launch ConfigMap outlived the Pod")
	}
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Errorf("stopStage = %q before the Environment saw its volumes go, want Deleting", stage)
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(context.Background(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("Environment still present after its finalizer's work: %v", err)
	}
	if registered(t, r, environmentKey) {
		t.Fatal("the registration outlived its Environment's teardown")
	}
}

// Without the Environment CR its children carry no owner reference, so teardown finds them by the UID label alone.
func TestTeardownPreservesReplacementsOfPinnedClaims(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	reconcileOnce(t, r)

	// Recreate both claims with their original names, labels and annotations.
	stateKey, workspaceKey := makeLegacy(t, r, c)
	var claims []*corev1.PersistentVolumeClaim
	for _, key := range []client.ObjectKey{stateKey, workspaceKey} {
		pvc := getOrNil[corev1.PersistentVolumeClaim](t, c, key)
		claims = append(claims, pvc)
		if err := c.Delete(t.Context(), pvc); err != nil {
			t.Fatal(err)
		}
		pvc.ResourceVersion = ""
		pvc.UID += "-replacement"
		if err := c.Create(t.Context(), pvc); err != nil {
			t.Fatal(err)
		}
	}
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(t.Context(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("replacements blocked Environment deletion: %v", err)
	}
	for _, pvc := range claims {
		got := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(pvc))
		if got == nil || got.UID != pvc.UID || !got.DeletionTimestamp.IsZero() {
			t.Errorf("teardown did not preserve replacement %s", pvc.Name)
		}
	}
}

func TestTeardownWaitsForEveryChildCarryingTheUIDLabel(t *testing.T) {
	t.Parallel()
	unowned := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "test-unowned-claim", UID: "uid-test-unowned-claim", Finalizers: []string{"test.example/hold"},
		Labels: map[string]string{reference.EnvironmentLabel: environmentName, reference.EnvironmentUIDLabel: environmentUID},
	}}
	foreign := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "test-foreign-claim", UID: "uid-test-foreign-claim",
		Labels: map[string]string{reference.EnvironmentLabel: environmentName},
	}}
	r, c := newReconciler(t, false, podSetupConfigMap("test-image:v1"), unowned, foreign)
	reconcileOnce(t, r)
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if held := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(unowned)); held == nil || held.DeletionTimestamp.IsZero() {
		t.Fatalf("PVC with the Environment's UID label and no owner reference = %v, want it being deleted", held)
	}
	if stage := getEnvironment(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Errorf("stopStage = %q while a labelled PVC remains, want Deleting", stage)
	}
	held := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(unowned))
	held.Finalizers = nil
	if err := c.Update(context.Background(), held); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(context.Background(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("Environment still present once its labelled PVC was gone: %v", err)
	}
	if getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(foreign)) == nil {
		t.Error("teardown deleted a PVC carrying only the Environment's name label")
	}
}

func TestDeletingAStoppedEnvironmentRunsItOnceMoreToQuiesce(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	pod := getPod(t, c)
	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if incarnation := getEnvironment(t, r).Status.Incarnation; incarnation == nil || incarnation.UID != string(pod.UID) {
		t.Fatalf("lost Pod discarded its unsealed incarnation: %v", incarnation)
	}
	seedNamespaceLaunch(t, c)
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a stopped Environment got no Pod to seal its Sessions from")
	}
	_, launch := getLaunch(t, c)
	checkLaunchPin(t, launch, getPod(t, c).Labels[environmentapi.EnvironmentRuntimeCredentialMetadataKey])
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the sealing Pod outlived the seal")
	}
}

// runningWithRuntime is a running Environment whose Pod has a UID and whose Environment Runtime connected from it.
func runningWithRuntime(t *testing.T) (*Reconciler, client.Client) {
	t.Helper()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.UID = "uid-pod"
	if err := c.Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	connect(t, r, "uid-pod")
	reconcileOnce(t, r)
	return r, c
}

func TestSuspensionWaitsForRuntimeToQuiesce(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = errors.New("Environment Runtime unreachable")
	setRunning(t, r, false)
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || result.RequeueAfter == 0 {
		t.Fatalf("a failed seal is asked again: %v, %v", result, err)
	}
	if getPod(t, c) == nil || getEnvironment(t, r).Status.StopStage != observedstate.StopStageQuiescing {
		t.Fatal("the Pod stopped before its Environment Runtime sealed")
	}

	quiescer.err = nil
	quiesceSessions(t, r)
	if sealed := getEnvironment(t, r).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
		t.Fatalf("sealed incarnation = %v, want uid-pod", sealed)
	}
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Pod outlived its seal")
	}
	if meta.IsStatusConditionTrue(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionQuiesced) {
		t.Fatal("suspension recorded the deletion-only Quiesced condition")
	}
}

// publishQuiesceStage simulates the Environment Runtime's current quiesce stage arriving in a Runtime snapshot.
func publishQuiesceStage(t *testing.T, r *Reconciler, stage QuiesceStage) {
	t.Helper()
	updateRuntimeFacts(t, r, func(facts *EnvironmentRuntimeFacts) {
		facts.Stage = stage
	})
}

func TestSuspensionWaitsForARunningSetup(t *testing.T) {
	t.Parallel()
	r, _ := runningWithRuntime(t)
	updateRuntimeFacts(t, r, func(facts *EnvironmentRuntimeFacts) {
		facts.SetupsRunning = true
	})
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 || runningReason(t, r) != "SuspendPending" {
		t.Fatalf("quiesce calls = %d, Running reason = %s, want 0 and SuspendPending", calls, runningReason(t, r))
	}
	updateRuntimeFacts(t, r, func(facts *EnvironmentRuntimeFacts) {
		facts.SetupsRunning = false
	})
	reconcileOnce(t, r)
	if getEnvironment(t, r).Status.StopStage != observedstate.StopStageQuiescing {
		t.Errorf("stopStage = %q once the setup ended, want Quiescing", getEnvironment(t, r).Status.StopStage)
	}
}

func TestAQuiescedStageSealsTheEnvironmentWithoutAskingRuntime(t *testing.T) {
	t.Parallel()
	r, _ := runningWithRuntime(t)
	publishQuiesceStage(t, r, QuiesceQuiesced)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if sealed := getEnvironment(t, r).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
		t.Fatalf("sealed incarnation = %v, want uid-pod", sealed)
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Errorf("asked an Environment Runtime that reported itself quiesced %d times", calls)
	}
}

func TestStaleQuiescedRuntimeSnapshotDoesNotCompleteSeal(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	publishQuiesceStage(t, r, QuiesceQuiesced)
	r.Now = func() time.Time { return testNow.Add(runtimeStateTimeout + time.Second) }
	r.Quiescer.(*fakeQuiescer).result = QuiesceResult{Quiescing: true}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 1 {
		t.Fatalf("stale Quiesced state made %d Quiesce calls, want one fresh attempt", calls)
	}
	environment := getEnvironment(t, r)
	if environment.Status.QuiescedIncarnation != nil || getPod(t, c) == nil || environment.Status.StopStage != observedstate.StopStageQuiescing ||
		meta.IsStatusConditionTrue(environment.Status.Conditions, environmentapi.ConditionQuiesced) {
		t.Fatalf("stale Quiesced snapshot completed the seal: sealed=%v, stopStage=%q, ConditionQuiesced=%v, Pod present=%v",
			environment.Status.QuiescedIncarnation, environment.Status.StopStage,
			meta.IsStatusConditionTrue(environment.Status.Conditions, environmentapi.ConditionQuiesced), getPod(t, c) != nil)
	}
}

func TestAQuiescingRuntimeIsAskedAgainOnlyAtTheDeadline(t *testing.T) {
	t.Parallel()
	r, _ := runningWithRuntime(t)
	now := testNow
	r.Now = func() time.Time { return now }
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatalf("asked %d times before the Environment Runtime reported a stage, want 1", quiescer.calls)
	}
	if attempt := getEnvironment(t, r).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" || !attempt.AttemptedAt.Time.Equal(now) {
		t.Fatalf("persisted quiesce attempt = %v, want uid-pod at %s", attempt, now)
	}

	publishQuiesceStage(t, r, QuiesceFlushing)
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || quiescer.calls != 1 || result.RequeueAfter <= 0 || result.RequeueAfter > quiesceDeadline {
		t.Fatalf("an Environment Runtime reporting a stage is left alone until the deadline: calls=%d, %v, %v", quiescer.calls, result, err)
	}

	now = now.Add(quiesceDeadline)
	reconcileOnce(t, r)
	if quiescer.calls != 2 {
		t.Errorf("asked %d times after the deadline, want 2", quiescer.calls)
	}
}

func restartController(r *Reconciler, c client.Client, q *fakeQuiescer) *Reconciler {
	return &Reconciler{
		Ownership: r.Ownership,
		Claims:    environmentclaims.Disabled(),
		Kube:      NewKubernetesBackend(c, c, true, r.Rows), Quiescer: q,
		States:      NewRuntimeStates(nil, r.Now),
		Credentials: r.Credentials, Identities: r.Identities, Now: r.Now,
		Rows: r.Rows, Namespace: r.Namespace, PodSetup: r.PodSetup, VMSetup: r.VMSetup,
	}
}

func TestSuspendedPassCannotRevokeSuccessor(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	stale := getEnvironment(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if !registered(t, r, environmentKey) || getPod(t, c) == nil {
		t.Fatal("expected issued credential and Pod")
	}
	if _, _, err := r.ensureRuntimeCredential(t.Context(), stale, workload{}, false); !errors.Is(err, recordstore.ErrChanged) {
		t.Fatal(err)
	}
	if !registered(t, r, environmentKey) {
		t.Fatal("old stopped pass revoked running successor credential")
	}
}

func TestLostQuiesceReplyAcrossLeaderChange(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	setRunning(t, r, false)
	first := r.Quiescer.(*fakeQuiescer)
	first.err = context.DeadlineExceeded
	reconcileOnce(t, r)
	if first.calls != 1 || getEnvironment(t, r).Status.QuiesceAttempt == nil {
		t.Fatal("expected one outstanding quiesce attempt")
	}
	// Only the outgoing leader saw completion before losing leadership.
	publishQuiesceStage(t, r, QuiesceQuiesced)

	next := &fakeQuiescer{}
	successor := restartController(r, c, next)
	assertWaiting := func() {
		t.Helper()
		reconcileOnce(t, successor)
		status := getEnvironment(t, successor).Status
		if status.QuiescedIncarnation != nil || status.QuiesceAttempt == nil || getPod(t, c) == nil {
			t.Fatal("expected the successor to keep waiting for uid-pod")
		}
	}
	assertWaiting()
	publishSnapshot(t, successor, "other-pod", EnvironmentRuntimeFacts{Stage: QuiesceQuiesced})
	assertWaiting()

	// The clock has not advanced to the retry deadline.
	publishSnapshot(t, successor, "uid-pod", EnvironmentRuntimeFacts{Stage: QuiesceQuiesced})
	reconcileOnce(t, successor)
	status := getEnvironment(t, successor).Status
	if sealed := status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" || status.QuiesceAttempt != nil {
		t.Fatal("fresh completion did not seal uid-pod and clear the attempt")
	}
	reconcileOnce(t, successor)
	if getPod(t, c) != nil || next.calls != 0 {
		t.Fatalf("expected Pod removal without replaying Quiesce, got %d successor calls", next.calls)
	}
}

func TestFailedQuiesceWaitsAcrossNoStageEventsAndControllerRestart(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	now := testNow
	r.Now = func() time.Time { return now }
	oldTransition := metav1.NewTime(now.Add(-5 * quiesceDeadline))
	environment := getEnvironment(t, r)
	running := meta.FindStatusCondition(environment.Status.Conditions, environmentapi.ConditionRunning)
	if running == nil || running.Status != metav1.ConditionFalse {
		t.Fatalf("Running before quiesce = %v, want an existing False condition", running)
	}
	running.LastTransitionTime = oldTransition
	if err := r.Rows.WriteStatus(context.Background(), environment); err != nil {
		t.Fatal(err)
	}
	if got := meta.FindStatusCondition(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionRunning).LastTransitionTime; !got.Equal(&oldTransition) {
		t.Fatalf("test setup kept LastTransitionTime %s, want %s", got, oldTransition)
	}
	setRunning(t, r, false)

	first := r.Quiescer.(*fakeQuiescer)
	first.err = errors.New("ingress unavailable")
	first.before = func() {
		attempt := getEnvironment(t, r).Status.QuiesceAttempt
		if attempt == nil || attempt.RunnerPodUID != "uid-pod" || !attempt.AttemptedAt.Time.Equal(now) {
			t.Fatalf("Quiesce ran before its attempt was persisted: %v", attempt)
		}
	}
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || first.calls != 1 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("the unavailable ingress gets one bounded attempt: calls=%d, %v, %v", first.calls, result, err)
	}
	if got := meta.FindStatusCondition(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionRunning).LastTransitionTime; !got.Equal(&oldTransition) {
		t.Fatalf("a False-to-False reason change reset Running.LastTransitionTime: got %s, want %s", got, oldTransition)
	}

	// A controller restart and the status event from the attempt write both see the persisted deadline.
	afterRestart := &fakeQuiescer{result: QuiesceResult{Quiescing: true}}
	restarted := restartController(r, c, afterRestart)
	// A resume followed by another suspend continues this same Environment Runtime's quiesce operation; it does not
	// make a new request intent that reopens the per-incarnation retry budget.
	setRunning(t, r, true)
	result, err = restarted.Reconcile(context.Background(), request)
	if err != nil || afterRestart.calls != 0 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("resume bypassed the Environment Runtime's saved deadline: calls=%d, %v, %v", afterRestart.calls, result, err)
	}
	setRunning(t, r, false)
	result, err = restarted.Reconcile(context.Background(), request)
	if err != nil || afterRestart.calls != 0 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("a repeated suspend reopened the Environment Runtime's retry budget: calls=%d, %v, %v", afterRestart.calls, result, err)
	}
	for _, event := range []string{"status update", "controller restart"} {
		result, err = restarted.Reconcile(context.Background(), request)
		if err != nil || afterRestart.calls != 0 || result.RequeueAfter != quiesceDeadline {
			t.Fatalf("%s bypassed the saved deadline: calls=%d, %v, %v", event, afterRestart.calls, result, err)
		}
	}

	// Even a Runtime stage event cannot turn the retry into a per-event RPC loop.
	publishQuiesceStage(t, restarted, QuiesceFlushing)
	result, err = restarted.Reconcile(context.Background(), request)
	if err != nil || afterRestart.calls != 0 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("the flushing event bypassed the saved deadline: calls=%d, %v, %v", afterRestart.calls, result, err)
	}

	// The existing deadline recovers a lost stage event without a periodic poll.
	now = now.Add(quiesceDeadline)
	result, err = restarted.Reconcile(context.Background(), request)
	if err != nil || afterRestart.calls != 1 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("the deadline did not recover the unfinished seal: calls=%d, %v, %v", afterRestart.calls, result, err)
	}

	// A final Runtime fact completes the suspend immediately, despite the newly recorded retry time.
	publishQuiesceStage(t, restarted, QuiesceQuiesced)
	reconcileOnce(t, restarted)
	if attempt := getEnvironment(t, r).Status.QuiesceAttempt; attempt != nil {
		t.Fatalf("completed quiesce retained retry state: %v", attempt)
	}
	if sealed := getEnvironment(t, r).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
		t.Fatalf("sealed incarnation = %v, want uid-pod", sealed)
	}
	reconcileOnce(t, restarted)
	if getPod(t, c) != nil {
		t.Fatal("the suspended Pod was removed before its Environment Runtime reported quiesced")
	}
}

func TestFailedQuiesceAttemptStatusWriteDoesNotCallRuntime(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	setRunning(t, r, false)
	refuseRecordWrites(t, r, `EXISTS (SELECT FROM environment_lifecycle WHERE environment_uid=NEW.environment_uid AND quiesce_target_uid IS NOT NULL)`)
	if _, err := r.Reconcile(context.Background(), request); !recordstoretesting.Refused(err) {
		t.Fatalf("attempt status write error = %v, want the refusal", err)
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Fatalf("called the Environment Runtime %d times without a persisted attempt", calls)
	}
	if getEnvironment(t, r).Status.QuiesceAttempt != nil || getPod(t, c) == nil || getPVC(t, c) == nil {
		t.Fatal("failed status write changed retry state or released deletion-protected state")
	}
}

func TestQuiesceAttemptDoesNotThrottleANewRuntimeIncarnationDuringDeletion(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	now := testNow
	r.Now = func() time.Time { return now }
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = errors.New("gateway unavailable")
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if quiescer.calls != 1 || getPod(t, c) == nil || getPVC(t, c) == nil {
		t.Fatal("deletion did not keep the Pod and state PVC behind the failed quiesce")
	}

	// A replacement Environment Runtime has a fresh credential, matching TLS Secret mount, and bound Pod UID; it
	// must be asked immediately, even within the old deadline.
	pod := getPod(t, c)
	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	environment := getEnvironment(t, r)
	environment.Status.RunnerCredential = &environmentapi.RunnerCredential{Kind: environmentapi.RunnerCredentialKindPod, PodUID: "uid-next"}
	if err := r.Rows.WriteStatus(context.Background(), environment); err != nil {
		t.Fatal(err)
	}
	credential := requestIssued(t, r, environment, nil)
	setup, blocked, err := r.podSetup(context.Background(), namespace, environment.Spec.Backend.KubernetesPod)
	if err != nil || blocked != nil {
		t.Fatalf("replacement setup: blocked=%v err=%v", blocked, err)
	}
	replacement, blocked := render(environment, setup, credential)
	if blocked != nil {
		t.Fatalf("render replacement Pod: %v", blocked)
	}
	replacement.UID = "uid-next"
	replacement.OwnerReferences = pod.OwnerReferences
	if err := c.Create(context.Background(), replacement); err != nil {
		t.Fatal(err)
	}
	requestIssued(t, r, environment, registration.Pod{Name: replacement.Name, UID: replacement.UID})
	publishSnapshot(t, r, "uid-next", EnvironmentRuntimeFacts{})
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatal("called replacement before publishing its accepted incarnation")
	}
	reconcileOnce(t, r)
	if quiescer.calls != 2 {
		t.Fatalf("new Environment Runtime was held to the old incarnation's deadline: calls=%d", quiescer.calls)
	}
	if attempt := getEnvironment(t, r).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-next" {
		t.Fatalf("new Environment Runtime attempt = %v, want uid-next", attempt)
	}
	if incarnation := getEnvironment(t, r).Status.Incarnation; incarnation == nil || incarnation.UID != "uid-next" {
		t.Fatalf("bound replacement Pod route = %v, want UID uid-next (Running reason = %s)", incarnation, runningReason(t, r))
	}
	if getPod(t, c) == nil || getPVC(t, c) == nil {
		t.Fatal("deletion removed state before the new Environment Runtime completed quiesce")
	}
}

func TestSuspensionOfAnUnconnectedIncarnationSealsNothing(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	pod := getPod(t, c)
	pod.UID = "uid-later-pod"
	if err := c.Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Pod was held for a seal it had none to make")
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Errorf("sealed %d times for an incarnation whose Environment Runtime never connected", calls)
	}
}

func TestResumingASealedIncarnationReplacesIt(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("a resumed Environment kept the Pod whose Environment Runtime sealed its Sessions")
	}
}

func TestResumingWhileTheRuntimeQuiescesFinishesTheQuiesceFirst(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if meta.IsStatusConditionTrue(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionReady) {
		t.Fatal("an Environment whose Environment Runtime refuses every Session read Ready while it was quiescing")
	}

	quiescer.result = QuiesceResult{}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if pod := getPod(t, c); pod != nil && string(pod.UID) == "uid-pod" {
		t.Fatal("the resumed Environment kept the incarnation whose Environment Runtime quiesced")
	}
}

func TestARuntimeThatHasNotFinishedQuiescingIsNotTakenForQuiesced(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	// The Running condition's transition time comes from the wall clock.
	r.Now = time.Now
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if sealed := getEnvironment(t, r).Status.QuiescedIncarnation; sealed != nil || getPod(t, c) == nil {
		t.Fatal("a quiesce that is still draining was recorded as final and the Pod removed")
	}
}

func TestDeletingASuspendedSealedEnvironmentAsksNoRuntime(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	calls := r.Quiescer.(*fakeQuiescer).calls
	deleteEnvironment(t, r)
	reconcileOnce(t, r)
	if got := r.Quiescer.(*fakeQuiescer).calls; got != calls || getPod(t, c) != nil {
		t.Fatalf("seals %d -> %d, Pod present %v: the sealed Environment Runtime is not asked again nor run once more", calls, got, getPod(t, c) != nil)
	}
}

func TestAnIdleSuspendedEnvironmentStopsUntilItsWakeGenerationIsBumped(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	if got := getEnvironment(t, r).Status.OperatingMode; got != environmentapi.OperatingModeRunning {
		t.Fatalf("operating mode = %s, want Running", got)
	}
	suspended := getEnvironment(t, r)
	idle, generation := observedstate.SuspendedByIdle, suspended.Spec.WakeGeneration
	suspended.Status.SuspendedBy, suspended.Status.SuspendedAtWakeGeneration = &idle, &generation
	if err := r.Rows.WriteStatus(context.Background(), suspended); err != nil {
		t.Fatal(err)
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("an idle-suspended Environment kept its Pod")
	}
	if got := getEnvironment(t, r).Status.OperatingMode; got != environmentapi.OperatingModeSuspended {
		t.Errorf("operating mode = %s, want Suspended", got)
	}
	woken := getEnvironment(t, r)
	woken.Spec.WakeGeneration++
	if err := r.Rows.WriteSpec(context.Background(), woken); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a bumped wake generation did not start the Environment")
	}
	if got := getEnvironment(t, r).Status.OperatingMode; got != environmentapi.OperatingModeRunning {
		t.Errorf("operating mode = %s, want Running", got)
	}
}

func TestAStoppedEnvironmentIsSuspended(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, false, podSetupConfigMap("test-image:v1"))
	reconcileOnce(t, r)
	suspended := getEnvironment(t, r)
	if suspended.Status.OperatingMode != environmentapi.OperatingModeSuspended || suspended.Status.SuspendedBy == nil || *suspended.Status.SuspendedBy != observedstate.SuspendedByRequested {
		t.Errorf("operating mode = %s, suspendedBy = %v, want Suspended by Requested", suspended.Status.OperatingMode, suspended.Status.SuspendedBy)
	}
}

func TestControllerTakeoverConservativelySealsAcceptedIncarnation(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = errors.New("Environment Runtime unavailable after controller takeover")
	restarted := &Reconciler{
		Ownership: r.Ownership,
		Claims:    environmentclaims.Disabled(),
		Kube:      NewKubernetesBackend(c, c, true, r.Rows), Quiescer: quiescer,
		States:      NewRuntimeStates(nil, func() time.Time { return testNow }),
		Credentials: r.Credentials, Identities: r.Identities, Now: func() time.Time { return testNow },
		Rows: r.Rows, Namespace: r.Namespace, PodSetup: r.PodSetup, VMSetup: r.VMSetup,
	}
	setRunning(t, r, false)
	reconcileOnce(t, restarted)
	if quiescer.calls != 1 || getPod(t, c) == nil {
		t.Fatalf("takeover with no local snapshot made %d quiesce calls and left Pod present=%v; want one conservative attempt", quiescer.calls, getPod(t, c) != nil)
	}
	if attempt := getEnvironment(t, r).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" {
		t.Fatalf("takeover attempt = %v, want accepted incarnation uid-pod", attempt)
	}
}

func TestQuiesceLosingOwnership(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	r.Ownership.Duration = 2 * time.Minute
	setRunning(t, r, false)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.before = func() {
		if err := r.ReleaseOwnership(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = r.Reconcile(t.Context(), request)
	status := getEnvironment(t, r).Status
	if quiescer.calls != 1 || status.QuiesceAttempt == nil || status.QuiescedIncarnation != nil || getPod(t, c) == nil {
		t.Fatalf("stale controller sealed a workload or lost the attempt: calls=%d status=%+v", quiescer.calls, status)
	}
}

func TestStaleEmptyWorkloadCannotUnbindSuccessor(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	old := restartController(r, c, &fakeQuiescer{})
	ran := false
	var prior *environmentapi.Environment
	r.Credentials = racingBind{Lifecycle: r.Credentials, race: func(ctx context.Context) error {
		ran = true
		_, _, err := old.ensureRuntimeCredential(ctx, prior, workload{}, true)
		if !errors.Is(err, recordstore.ErrChanged) {
			t.Fatalf("expected stale workload rejection, got %v", err)
		}
		pod := getPod(t, c)
		rec := readRecord(t, r, prior)
		if registration.IncarnationOf(rec.Binding) != (registration.PodIncarnation{UID: pod.UID}) {
			t.Errorf("old empty workload reset successor binding with Pod %s live", pod.UID)
		}
		return nil
	}}
	for range 5 {
		issueCredential(t, r, environmentKey)
		prior = getEnvironment(t, r)
		if getPod(t, c) != nil {
			t.Fatal("expected no Pod before create")
		}
		if _, err := r.Reconcile(t.Context(), request); err != nil {
			t.Fatal(err)
		}
		if ran {
			break
		}
	}
	if !ran {
		t.Fatal("binding hook not reached")
	}
	r.Credentials = old.Credentials
	original := getPod(t, c)
	reconcileOnce(t, r)
	if latest := getPod(t, c); latest == nil || latest.UID != original.UID {
		t.Fatalf("replaced successor Pod %s", original.UID)
	}
}

func TestLostPodCreateReplyAcrossRestart(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	environment := getEnvironment(t, r)
	lost := errors.New("response lost")
	r.Kube.client = interceptor.NewClient(c, interceptor.Funcs{
		Create: func(ctx context.Context, api client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := api.Create(ctx, obj, opts...); err != nil {
				return err
			}
			return lost
		},
	})
	pod := &corev1.Pod{ObjectMeta: owned(environment)}
	if err := r.Kube.createChild(t.Context(), environment, "Pod", pod); !errors.Is(err, lost) {
		t.Fatalf("create: %v", err)
	}
	successor := restartController(r, c, &fakeQuiescer{})
	if err := successor.Kube.recoverCreate(t.Context(), environment); err != nil {
		t.Fatal(err)
	}
	if pending, err := r.Rows.PendingChildCreate(t.Context(), environment.UID); pending != nil || err != nil {
		t.Fatalf("pending=%v: %v", pending, err)
	}
	if got := getPod(t, c); got == nil || got.UID != pod.UID {
		t.Fatal("lost original Pod")
	}
}

func TestUnconfirmedCreateBlocksDeletionUntilLiveEvidence(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, podSetupConfigMap("test-image:v1"))
	environment := getEnvironment(t, r)
	op := recordstore.ChildCreate{Kind: "Pod", Name: environment.Name, Attempt: uuid.New()}
	if err := r.Rows.BeginChildCreate(t.Context(), environment, op); err != nil {
		t.Fatal(err)
	}
	deleteEnvironment(t, r)
	successor := restartController(r, c, &fakeQuiescer{})
	if _, err := successor.Reconcile(t.Context(), request); err == nil {
		t.Fatal("accepted missing Pod")
	}
	if reason := runningReason(t, r); reason != "ChildCreateUnconfirmed" {
		t.Fatalf("reason = %s", reason)
	}
	pod := &corev1.Pod{ObjectMeta: owned(environment)}
	if err := c.Create(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	if _, err := successor.Reconcile(t.Context(), request); err == nil {
		t.Fatal("accepted different create")
	}
	if err := r.Rows.Remove(t.Context(), getEnvironment(t, r)); err == nil {
		t.Fatal("released outstanding reservation")
	}
	pod.Annotations = map[string]string{createAttempt: op.Attempt.String()}
	if err := c.Update(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, successor)
	if getPod(t, c) != nil {
		t.Fatal("delayed create was not cleaned up")
	}
	reconcileOnce(t, successor)
	if _, err := r.Rows.Get(t.Context(), environmentKey); !errors.Is(err, recordstore.ErrNotFound) {
		t.Fatalf("not removed: %v", err)
	}
}

func TestThrottleDoesNotStrandCreate(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, podSetupConfigMap("test-image:v1"))
	attempts := 0
	r.Kube.client = interceptor.NewClient(c, interceptor.Funcs{Create: func(ctx context.Context, api client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if _, pod := obj.(*corev1.Pod); pod {
			attempts++
			if attempts == 1 {
				return apierrors.NewTooManyRequests("request rejected before dispatch", 1)
			}
		}
		return api.Create(ctx, obj, opts...)
	}})
	for range 5 {
		issueCredential(t, r, environmentKey)
		if _, err := r.Reconcile(t.Context(), request); err != nil {
			break
		}
	}
	if attempts != 1 {
		t.Fatal("did not inject throttle")
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("did not recover from 429")
	}
}

// racingBind is a Lifecycle that runs race once an Ensure has bound the record to a new Pod.
type racingBind struct {
	requester.Lifecycle
	race func(context.Context) error
}

func (r racingBind) Ensure(ctx context.Context, request requester.Request) (requester.Credential, error) {
	before, err := r.Inspect(ctx, request.Owner)
	if err != nil {
		return nil, err
	}
	credential, err := r.Lifecycle.Ensure(ctx, request)
	if err != nil {
		return nil, err
	}
	after, err := r.Inspect(ctx, request.Owner)
	if err != nil {
		return nil, err
	}
	if before != nil && after != nil && after.RequestedPodUID != "" && after.RequestedPodUID != before.RequestedPodUID {
		return credential, r.race(ctx)
	}
	return credential, nil
}

func TestRetiredRuntimeClaimDeletionChecksOriginalUID(t *testing.T) {
	environment := &environmentapi.Environment{}
	environment.Status.Volumes = &environmentapi.EnvironmentVolumes{Runtime: &environmentapi.StateBinding{Name: "old-runtime", UID: "original"}}
	pvc := &corev1.PersistentVolumeClaim{}
	pvc.Name, pvc.UID = "old-runtime", "replacement"
	if !skipClaim(environment, pvc) {
		t.Fatal("would delete a replacement PVC")
	}
	pvc.UID = "original"
	if skipClaim(environment, pvc) {
		t.Fatal("would leak the original retired claim")
	}
}
