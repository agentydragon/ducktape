package sandboxcontroller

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

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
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
	namespace    = "test-sandboxes"
	templateName = "test-template"
	sandboxName  = "test-sandbox"
	sandboxUID   = "00000000-0000-4000-8000-00000000005a"
	// defaultTestIdentity is the Identity the fixture Sandbox acts as.
	defaultTestIdentity = "test-agent"
)

var (
	testNow    = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	sandboxKey = client.ObjectKey{Namespace: namespace, Name: sandboxName}
	request    = reconcile.Request{NamespacedName: sandboxKey}
	pvcKey     = client.ObjectKey{Namespace: namespace, Name: StateVolumeName(sandboxName)}
	launchKey  = client.ObjectKey{Namespace: namespace, Name: LaunchConfigMapName(sandboxName)}
)

// replaceTemplate stores template under its name in r's template store, as a template writer would.
func replaceTemplate(t *testing.T, r *Reconciler, template *recordstore.Template) {
	t.Helper()
	templates := r.Templates.(testTemplates)
	if _, ok := templates[template.Name]; !ok {
		t.Fatalf("no template %s to replace", template.Name)
	}
	templates[template.Name] = recordstore.Template{Name: template.Name, UID: templates[template.Name].UID, Spec: *template.Spec.DeepCopy()}
}

func testClaim() corev1.PersistentVolumeClaimSpec {
	return corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
	}
}

func testTemplate(image string) *recordstore.Template {
	return &recordstore.Template{
		Name: templateName,
		UID:  uuid.MustParse("00000000-0000-4000-8000-000000000001"),
		Spec: templatespec.SandboxTemplateSpec{
			Pod: &corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app.kubernetes.io/name": "test-runner"}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name:         "environment-runtime",
					Image:        image,
					VolumeMounts: []corev1.VolumeMount{{Name: "state", MountPath: "/state"}},
				}}},
			},
			StateVolume:   templatespec.StateVolume{Name: "state", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}, Claim: testClaim()},
			RuntimeVolume: &templatespec.StateVolume{Name: "runtime", Layout: templatespec.VolumeLayout{Type: templatespec.DirectoryTree}, Claim: testClaim()},
		},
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

// refuseRecordWrites makes the database behind r's rows refuse each write of a Sandbox to an object satisfying
// condition until allow is called (recordstoretesting.RefuseWrites).
func refuseRecordWrites(t *testing.T, r *Reconciler, condition string) (allow func()) {
	t.Helper()
	return recordstoretesting.RefuseWrites(t, recordDatabase(t, r), condition)
}

// newReconciler is a controller over the fixture Sandbox, recorded as a row, which names template; nil stores no
// template. objects are the API server's.
func newReconciler(t *testing.T, running bool, template *recordstore.Template, objects ...client.Object) (*Reconciler, client.WithWatch) {
	t.Helper()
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
	policy := policyservicetesting.New(t, namespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, defaultTestIdentity)
	// The fixture Sandbox stores the exact Identity created through PolicyService.
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: sandboxName, UID: sandboxUID, Generation: 1, ResourceVersion: "1"},
		Spec:       sandboxapi.SandboxSpec{Template: templateName, Running: running, Identity: &sandboxapi.IdentityRef{Name: identity.Name, UID: identity.UID}},
	}
	if template != nil {
		sandbox.Spec.TemplateUID = template.UID.String()
	}
	recordstoretesting.Record(t, db, sandbox)
	r := &Reconciler{
		Ownership: Ownership{Holder: "first", Duration: 3 * time.Minute},
		Claims:    sandboxclaims.Disabled(),
		Kube:      NewKubernetesBackend(c, c, true, rows), Quiescer: &fakeQuiescer{},
		States:      NewRuntimeStates(nil, func() time.Time { return testNow }),
		Credentials: policy.WorkloadLifecycle(t), Identities: policy.View(), Now: func() time.Time { return testNow },
		Rows: rows, Namespace: namespace, Templates: testTemplates{},
	}
	if template != nil {
		r.Templates.(testTemplates)[template.Name] = recordstore.Template{Name: template.Name, UID: template.UID, Spec: *template.Spec.DeepCopy()}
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
		issueCredential(t, r, sandboxKey)
		if _, err := r.Reconcile(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		sandbox, err := r.Rows.Get(context.Background(), sandboxKey)
		if apierrors.IsNotFound(err) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		condition := meta.FindStatusCondition(sandbox.Status.Conditions, sandboxapi.ConditionRunning)
		credentialPending := condition != nil && slices.Contains([]string{"Requested", "CertificatePending", "CertificateSecretPending", "RunnerCredentialPending"}, condition.Reason)
		pod := getPod(t, r.Kube.client)
		incarnationPending := condition != nil && condition.Reason == "Starting" &&
			(sandbox.Spec.Running || !sandbox.DeletionTimestamp.IsZero()) && pod != nil &&
			(sandbox.Status.Incarnation == nil || sandbox.Status.Incarnation.UID != string(pod.UID))
		if !credentialPending && !incarnationPending {
			return
		}
	}
	t.Fatalf("Environment Runtime credential stayed pending after 5 fake-signer reconciles: %s", runningReason(t, r))
}

func getSandbox(t *testing.T, r *Reconciler) *sandboxapi.Sandbox {
	t.Helper()
	sandbox, err := r.Rows.Get(context.Background(), sandboxKey)
	if err != nil {
		t.Fatal(err)
	}
	return sandbox
}

// changeSpec writes what change makes of the fixture Sandbox's spec, as EnvironmentService does.
func changeSpec(t *testing.T, r *Reconciler, change func(*sandboxapi.SandboxSpec)) {
	t.Helper()
	sandbox := getSandbox(t, r)
	change(&sandbox.Spec)
	if err := r.Rows.WriteSpec(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
}

// recordLegacySpec bypasses current writer validation to model a historical row that predates exact Identity pins.
func recordLegacySpec(t *testing.T, r *Reconciler, change func(*sandboxapi.SandboxSpec)) {
	t.Helper()
	sandbox := getSandbox(t, r)
	change(&sandbox.Spec)
	recordLegacySandbox(t, r, sandbox)
}

func recordLegacySandbox(t *testing.T, r *Reconciler, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	recordstoretesting.Record(t, recordDatabase(t, r), sandbox)
}

func setRunning(t *testing.T, r *Reconciler, running bool) {
	t.Helper()
	changeSpec(t, r, func(spec *sandboxapi.SandboxSpec) { spec.Running = running })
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
	return getOrNil[corev1.Pod](t, c, sandboxKey)
}

func getPVC(t *testing.T, c client.Client) *corev1.PersistentVolumeClaim {
	t.Helper()
	return getOrNil[corev1.PersistentVolumeClaim](t, c, pvcKey)
}

func getRuntimePVC(t *testing.T, c client.Client) *corev1.PersistentVolumeClaim {
	t.Helper()
	return getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKey{Namespace: namespace, Name: RuntimeVolumeName(sandboxName)})
}

func runningReason(t *testing.T, r *Reconciler) string {
	t.Helper()
	condition := meta.FindStatusCondition(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionRunning)
	if condition == nil {
		t.Fatal("no Running condition")
	}
	return condition.Reason
}

func getReadyCondition(t *testing.T, r *Reconciler) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionReady)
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
	condition := meta.FindStatusCondition(getSandbox(t, r).Status.Conditions, conditionType)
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
	obs := r.States.active[sandboxKey]
	obs.snapshot.Target = obs.target
	reconcileOnce(t, r)
	a := getSandbox(t, r).Status.RuntimeAssignment
	if a == nil || a.Admission != sandboxapi.RuntimeServing {
		t.Fatalf("fixture expected serving, got %+v", a)
	}
	next := restartController(r, c, &fakeQuiescer{})
	next.Ownership.Holder = "next"
	reconcileOnce(t, next)
	b := getSandbox(t, next).Status.RuntimeAssignment
	reconcileOnce(t, r)
	d := getSandbox(t, r).Status.RuntimeAssignment
	if b.Admission != sandboxapi.RuntimeServing || a.Generation != d.Generation {
		t.Fatalf("unchanged Pod: %s(%d) -> %s(%d) -> %s(%d)", a.Admission, a.Generation, b.Admission, b.Generation, d.Admission, d.Generation)
	}
}

func TestSandboxIsReadyWhileItsPodIsReadyAndItsRuntimeConnected(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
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
	if got := getCondition(t, r, sandboxapi.ConditionWorkloadReady); got.Status != metav1.ConditionTrue {
		t.Errorf("WorkloadReady = %s/%s, want True", got.Status, got.Reason)
	}
}

func TestReadyWaitsForTheBootstrapAndStopsOnItsFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		bootstrap    BootstrapState
		bootstrapped bool
		ready        metav1.ConditionStatus
	}{
		{"none reported", "BootstrapNotReported", BootstrapNone, false, metav1.ConditionUnknown},
		{"running", "BootstrapRunning", BootstrapRunning, false, metav1.ConditionFalse},
		{"succeeded", "BootstrapSucceeded", BootstrapSucceeded, true, metav1.ConditionTrue},
		{"failed", "BootstrapFailed", BootstrapFailed, false, metav1.ConditionFalse},
		{"interrupted", "BootstrapFailed", BootstrapInterrupted, false, metav1.ConditionFalse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c := newReconciler(t, true, testTemplate("test-image:v1"))
			setBootstrap(t, r, "echo test-bootstrap")
			reconcileOnce(t, r)
			pod := getPod(t, c)
			pod.UID = "uid-pod"
			if err := c.Update(context.Background(), pod); err != nil {
				t.Fatal(err)
			}
			setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
			publishSnapshot(t, r, "uid-pod", EnvironmentRuntimeFacts{Bootstrap: tc.bootstrap})
			reconcileOnce(t, r)
			bootstrapped, ready := getCondition(t, r, sandboxapi.ConditionBootstrapped), getReadyCondition(t, r)
			if bootstrapped.Reason != tc.reason || (bootstrapped.Status == metav1.ConditionTrue) != tc.bootstrapped {
				t.Errorf("Bootstrapped = %s/%s, want %v/%s", bootstrapped.Status, bootstrapped.Reason, tc.bootstrapped, tc.reason)
			}
			if ready.Status != tc.ready || (tc.ready != metav1.ConditionTrue && ready.Reason != tc.reason) {
				t.Errorf("Ready = %s/%s, want %s with the bootstrap's reason", ready.Status, ready.Reason, tc.ready)
			}
		})
	}
}

func TestSandboxWithoutABootstrapIsBootstrapped(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	if got := getCondition(t, r, sandboxapi.ConditionBootstrapped); got.Status != metav1.ConditionTrue || got.Reason != "NoBootstrap" {
		t.Errorf("Bootstrapped = %s/%s, want True/NoBootstrap", got.Status, got.Reason)
	}
}

func TestStatusConditionsUseRuntimeStateSnapshot(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, true, testTemplate("test-image:v1"))
	setBootstrap(t, r, "echo test-bootstrap")
	sandbox := getSandbox(t, r)
	publishSnapshot(t, r, "uid-pod", EnvironmentRuntimeFacts{Bootstrap: BootstrapSucceeded})
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: sandboxName, UID: "uid-pod"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	if _, err := r.updateStatus(context.Background(), sandbox, workload{pod: pod, runtimeIncarnationPublished: true}, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, conditionType := range []string{sandboxapi.ConditionEnvironmentRuntimeConnected, sandboxapi.ConditionBootstrapped} {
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
	setBootstrap(t, r, "echo test-bootstrap")
	facts := EnvironmentRuntimeFacts{AutosuspendBlockers: []sandboxapi.AutosuspendBlocker{{
		Reason: sandboxapi.AutosuspendBlockerBootstrap,
	}}, Bootstrap: BootstrapRunning}
	publishSnapshot(t, r, "uid-pod", facts)
	reconcileOnce(t, r)
	sandbox := getSandbox(t, r)
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "BootstrapRunning" {
		t.Fatalf("Ready = %s/%s with a running bootstrap, want False/BootstrapRunning", got.Status, got.Reason)
	}
	if len(sandbox.Status.IdleSuspendBlockers) != 1 || sandbox.Status.IdleSuspendBlockers[0].Reason != sandboxapi.AutosuspendBlockerBootstrap {
		t.Fatalf("blockers = %+v while the current Environment Runtime is connected during bootstrap", sandbox.Status.IdleSuspendBlockers)
	}
	resourceVersion := sandbox.ResourceVersion
	reconcileOnce(t, r)
	if unchanged := getSandbox(t, r); unchanged.ResourceVersion != resourceVersion {
		t.Fatalf("identical blockers caused status churn: resourceVersion %q -> %q", resourceVersion, unchanged.ResourceVersion)
	}

	publishSnapshot(t, r, "uid-earlier-incarnation", facts)
	reconcileOnce(t, r)
	if got := getSandbox(t, r).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("blockers from an earlier incarnation were published: %+v", got)
	}
	if got := getCondition(t, r, sandboxapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Fatalf("EnvironmentRuntimeConnected = %s/%s without a current-incarnation snapshot", got.Status, got.Reason)
	}

	r.Now = func() time.Time { return testNow }
	publishSnapshot(t, r, "uid-pod", facts)
	r.Now = func() time.Time { return testNow.Add(2 * time.Minute) }
	reconcileOnce(t, r)
	if got := getSandbox(t, r).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("expired Environment Runtime facts were published: %+v", got)
	}
	if got := getCondition(t, r, sandboxapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "ConnectionLost" {
		t.Fatalf("EnvironmentRuntimeConnected = %s/%s after Runtime state expired", got.Status, got.Reason)
	}

	r.Now = func() time.Time { return testNow }
	setIdleSuspendAfter(t, r, nil)
	reconcileOnce(t, r)
	if got := getSandbox(t, r).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("disabled autosuspend published blockers: %+v", got)
	}
	resourceVersion = getSandbox(t, r).ResourceVersion
	r.Now = func() time.Time { return testNow }
	facts.AutosuspendBlockers = []sandboxapi.AutosuspendBlocker{{Reason: sandboxapi.AutosuspendBlockerAdmission}}
	publishSnapshot(t, r, "uid-pod", facts)
	reconcileOnce(t, r)
	if written := getSandbox(t, r).ResourceVersion; written != resourceVersion {
		t.Fatalf("a blocker-only change wrote the Sandbox record while autosuspend was disabled: resourceVersion %q -> %q", resourceVersion, written)
	}
}

func TestSandboxWhoseRuntimeNeverConnectedIsNotReady(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	result, err := r.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got := getCondition(t, r, sandboxapi.ConditionWorkloadReady); got.Status != metav1.ConditionTrue {
		t.Errorf("WorkloadReady = %s/%s with a Ready Pod, want True", got.Status, got.Reason)
	}
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Errorf("Ready = %s/%s, want False/NeverConnected", got.Status, got.Reason)
	}
	if result.RequeueAfter != r.Ownership.Duration/3 {
		t.Errorf("requeue = %s, want only ownership renewal until the Runtime connects", result.RequeueAfter)
	}
}

func TestRuntimeOfAnEarlierIncarnationDoesNotMakeTheSandboxReady(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.UID = "uid-pod"
	if err := c.Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	connect(t, r, "uid-earlier-pod")
	reconcileOnce(t, r)
	if got := getCondition(t, r, sandboxapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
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

func TestSandboxThatIsNotRunningIsNotReadyForTheSameReason(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	got := getReadyCondition(t, r)
	if got.Status != metav1.ConditionFalse || got.Reason != runningReason(t, r) {
		t.Errorf("Ready = %s/%s before the Pod runs, want False with the Running reason %s", got.Status, got.Reason, runningReason(t, r))
	}
}

func TestRunningSandboxGetsStateVolumeAndPod(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)

	pvc := getPVC(t, c)
	if pvc == nil {
		t.Fatal("no state PVC")
	}
	if len(pvc.OwnerReferences) != 0 {
		t.Errorf("state PVC owner references = %v, want none", pvc.OwnerReferences)
	}
	if pvc.Labels[reference.SandboxLabel] != sandboxName || pvc.Labels[reference.SandboxUIDLabel] != sandboxUID {
		t.Errorf("state PVC labels = %v", pvc.Labels)
	}
	if got := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; got.String() != "1Gi" {
		t.Errorf("state PVC request = %s, want the template's 1Gi", got.String())
	}

	pod := getPod(t, c)
	if pod == nil {
		t.Fatal("no Pod")
	}
	// A Sandbox need not be a Kubernetes object, so nothing it makes may depend on one for garbage collection.
	if len(pod.OwnerReferences) != 0 {
		t.Errorf("Pod owner references = %v, want none", pod.OwnerReferences)
	}
	if pod.Labels[reference.SandboxLabel] != sandboxName || pod.Labels[reference.SandboxUIDLabel] != sandboxUID ||
		pod.Labels["app.kubernetes.io/name"] != "test-runner" {
		t.Errorf("Pod labels = %v", pod.Labels)
	}
	var claim string
	for _, v := range pod.Spec.Volumes {
		if v.Name == "state" && v.PersistentVolumeClaim != nil {
			claim = v.PersistentVolumeClaim.ClaimName
		}
	}
	if claim != StateVolumeName(sandboxName) {
		t.Errorf("Pod state volume claims %q, want %q", claim, StateVolumeName(sandboxName))
	}
	// The Runtime claim is the Sandbox's own as well, beside a state claim that could move.
	runtime := getRuntimePVC(t, c)
	if runtime == nil || runtime.Labels[reference.SandboxUIDLabel] != sandboxUID || len(runtime.OwnerReferences) != 0 {
		t.Fatalf("Runtime PVC = %v, want one labelled for the Sandbox", runtime)
	}
	if !slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == "runtime" && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == runtime.Name
	}) {
		t.Errorf("Pod volumes = %v, want the Runtime PVC", pod.Spec.Volumes)
	}
	if volumes := getSandbox(t, r).Status.Volumes; volumes == nil || volumes.Runtime == nil || volumes.Runtime.UID != string(runtime.UID) {
		t.Errorf("volume bindings = %+v, want Runtime PVC %s", volumes, runtime.UID)
	}
	if status := getSandbox(t, r).Status; status.Incarnation == nil || status.Incarnation.Name != sandboxName {
		t.Errorf("status incarnation = %v", status.Incarnation)
	}
	if reason := runningReason(t, r); reason != "Starting" {
		t.Errorf("Running reason = %s, want Starting before the Pod runs", reason)
	}
}

func TestUnschedulablePodConditionReachesSandboxReady(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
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
	if got := getCondition(t, r, sandboxapi.ConditionRunning); got.Reason != "Unschedulable" || got.Message != "0/2 nodes are available: PVC is not bound" {
		t.Errorf("Running = %s: %q, want the PodScheduled failure", got.Reason, got.Message)
	}
	if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "Unschedulable" || got.Message != "0/2 nodes are available: PVC is not bound" {
		t.Errorf("Ready = %s/%s: %q, want the PodScheduled failure", got.Status, got.Reason, got.Message)
	}
}

func TestStartingPodReportsWhatItsLatestEventSaysItWaitsOn(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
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

func TestPodWithoutRuntimeVolume(t *testing.T) {
	t.Parallel()
	template := workspaceTemplate("pod", templatespec.DirectoryTree)
	template.Spec.RuntimeVolume = nil
	r, c := newReconciler(t, false, template)
	reconcileOnce(t, r)
	if getPVC(t, c) == nil || getRuntimePVC(t, c) != nil {
		t.Fatal("stopped Pod template should provision only the state claim")
	}
	setRunning(t, r, true)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil || getWorkspacePVC(t, c) == nil || getRuntimePVC(t, c) != nil ||
		getSandbox(t, r).Status.Volumes.Runtime != nil || slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == "runtime" || (v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == RuntimeVolumeName(sandboxName))
	}) {
		t.Fatalf("unexpected Pod or retained volumes: %v, %+v", pod, getSandbox(t, r).Status.Volumes)
	}
	connect(t, r, string(pod.UID))
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if r.Quiescer.(*fakeQuiescer).calls == 0 || getRuntimePVC(t, c) != nil || getPod(t, c) == nil {
		t.Fatal("deletion must quiesce without provisioning a Runtime claim")
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(t.Context(), sandboxKey); !apierrors.IsNotFound(err) || getPVC(t, c) != nil ||
		getRuntimePVC(t, c) != nil || getWorkspacePVC(t, c) != nil || getPod(t, c) != nil {
		t.Fatalf("teardown incomplete: %v", err)
	}
}

func TestPodOmittingRuntimeVolumeRetainsPriorClaimAndBinding(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	retained := getRuntimePVC(t, c)
	template := testTemplate("test-image:v2")
	template.Spec.RuntimeVolume = nil
	replaceTemplate(t, r, template)
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil || slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool { return v.Name == "runtime" }) {
		t.Fatalf("new incarnation still requires the Runtime PVC: %v", pod)
	}
	if claim, binding := getRuntimePVC(t, c), getSandbox(t, r).Status.Volumes.Runtime; claim == nil || claim.UID != retained.UID ||
		binding == nil || binding.UID != string(retained.UID) {
		t.Fatalf("lost retained Runtime claim or pin: %v, %+v", claim, binding)
	}

	// Losing an unused claim cannot block stopping the new Pod. A later declaration
	// must still respect the original UID pin and refuse to create a replacement.
	if err := c.Delete(t.Context(), retained); err != nil {
		t.Fatal(err)
	}
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil || getSandbox(t, r).Status.StopStage != observedstate.StopStageStopped {
		t.Fatalf("unused Runtime claim blocked suspension: %s", runningReason(t, r))
	}
	replaceTemplate(t, r, testTemplate("test-image:v3"))
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if getPod(t, c) != nil || getRuntimePVC(t, c) != nil || runningReason(t, r) != "VolumeLayoutMismatch" {
		t.Fatal("redeclaring the lost claim bypassed its recorded binding")
	}
}

func TestStoppedSandboxKeepsStateVolumeWithoutPod(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	if getPVC(t, c) == nil {
		t.Fatal("a stopped Sandbox still holds its state PVC")
	}
	if getPod(t, c) != nil {
		t.Fatal("a stopped Sandbox has a Pod")
	}
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageStopped {
		t.Errorf("stopStage = %q, want Stopped", stage)
	}
}

func TestStopDeletesPodAndKeepsStateVolume(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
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
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageStopped {
		t.Errorf("stopStage = %q, want Stopped", stage)
	}
	if incarnation := getSandbox(t, r).Status.Incarnation; incarnation != nil {
		t.Errorf("a stopped Sandbox reports incarnation %v", incarnation)
	}
}

func TestStartResolvesTheTemplateAsItIsThen(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)

	replaceTemplate(t, r, testTemplate("test-image:v2"))
	setRunning(t, r, true)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil || pod.Spec.Containers[0].Image != "test-image:v2" {
		t.Fatalf("restarted Pod = %v, want the updated template's image", pod)
	}
}

func TestResumeDoesNotUseASameNameTemplateSuccessor(t *testing.T) {
	t.Parallel()
	initial := testTemplate("test-image:v1")
	r, c := newReconciler(t, true, initial)
	reconcileOnce(t, r)
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)

	successor := testTemplate("test-image:v2")
	successor.UID = uuid.New()
	r.Templates.(testTemplates)[successor.Name] = *successor
	setRunning(t, r, true)
	reconcileOnce(t, r)

	if pod := getPod(t, c); pod != nil {
		t.Fatalf("resumed from the same-name successor: %v", pod)
	}
	if reason := runningReason(t, r); reason != "TemplateNotFound" {
		t.Fatalf("Running reason = %s, want TemplateNotFound", reason)
	}
	if got := getSandbox(t, r).Spec.TemplateUID; got != initial.UID.String() {
		t.Fatalf("stored template UID = %s, want %s", got, initial.UID)
	}
}

func TestCachedPodMissDoesNotReplaceRunningPod(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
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

func TestSuspendAfterTemplateDeletion(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	delete(r.Templates.(testTemplates), templateName)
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
	if getPod(t, c) != nil || runningReason(t, r) != "TemplateNotFound" {
		t.Fatal("resumed without the template")
	}
}

func TestPodGoneOnItsOwnIsReplaced(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	first := getPod(t, c)
	if err := c.Delete(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a running Sandbox whose Pod went away got no new one")
	}
	if pvc := getPVC(t, c); pvc == nil || !ownedBy(pvc, getSandbox(t, r)) {
		t.Fatal("the state PVC did not survive the Pod")
	}
}

func TestEndedPodIsDeleted(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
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

func TestSuspendedThenResumedPodRunsTheCurrentTemplateAndRecordsItsSpec(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	before := getPod(t, c)
	replaceTemplate(t, r, testTemplate("test-image:v2"))
	setRunning(t, r, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	after := getPod(t, c)
	if after == nil || after.Spec.Containers[0].Image != "test-image:v2" {
		t.Fatalf("the resumed Pod does not run the current template's image: %v", after)
	}
	if after.Annotations[RenderedSpecAnnotation] == before.Annotations[RenderedSpecAnnotation] {
		t.Error("the rendered spec was not recorded afresh for the new incarnation")
	}
}

// A Sandbox whose template, existing children or cluster the controller cannot use starts no
// workload, and its Running condition says why.
func TestUnrunnableSandboxStartsNoWorkload(t *testing.T) {
	t.Parallel()
	stateVolumeDefined := testTemplate("test-image:v1")
	stateVolumeDefined.Spec.Pod.Spec.Volumes = []corev1.Volume{{Name: "state", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
	noRuntimeContainer := testTemplate("test-image:v1")
	noRuntimeContainer.Spec.Pod.Spec.Containers[0].Name = "not-the-runner"
	vmWithoutRuntime := testVMTemplate("test-guest:v1")
	vmWithoutRuntime.Spec.RuntimeVolume = nil
	firecrackerWithoutRuntime := firecrackerTemplate()
	firecrackerWithoutRuntime.Spec.RuntimeVolume = nil
	bothKinds := testVMTemplate("test-guest:v1")
	bothKinds.Spec.Pod = testTemplate("test-image:v1").Spec.Pod
	workspaceVolumeDefined := testWorkspaceVMTemplate("test-guest:v1")
	workspaceVolumeDefined.Spec.VM.Template.Spec.Volumes = append(workspaceVolumeDefined.Spec.VM.Template.Spec.Volumes, kubevirtv1.Volume{
		Name:         workspaceVolume,
		VolumeSource: kubevirtv1.VolumeSource{EmptyDisk: &kubevirtv1.EmptyDiskSource{Capacity: resource.MustParse("1Gi")}},
	})
	podWithWorkspaceVolume := testTemplate("test-image:v1")
	podWithWorkspaceVolume.Spec.WorkspaceVolume = testWorkspaceVMTemplate("test-guest:v1").Spec.WorkspaceVolume

	for _, tc := range []struct {
		name, reason   string
		template       *recordstore.Template
		objects        []client.Object
		noKubeVirt     bool
		noStatePVC     bool
		noWorkspacePVC bool
	}{
		{name: "MissingTemplateBlocksStart", reason: "TemplateNotFound", noStatePVC: true},
		{name: "TemplateDefiningTheStateVolumeIsRefused", reason: "TemplateInvalid", template: stateVolumeDefined},
		{name: "StateVolumeTheSandboxDoesNotOwnIsNotUsed", reason: "StateVolumeConflict", template: testTemplate("test-image:v1"), objects: []client.Object{
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: StateVolumeName(sandboxName)}},
		}},
		{name: "ForeignLaunchConfigMapBlocksThePod", reason: "ConfigMapConflict", template: testTemplate("test-image:v1"), objects: []client.Object{
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: LaunchConfigMapName(sandboxName)}},
		}},
		{name: "TemplateWithoutAnEnvironmentRuntimeContainerIsRefused", reason: "TemplateInvalid", template: noRuntimeContainer},
		{name: "VMRequiresRuntimeVolume", reason: "VolumeLayoutMismatch", template: vmWithoutRuntime, noStatePVC: true},
		{name: "FirecrackerRequiresRuntimeVolume", reason: "VolumeLayoutMismatch", template: firecrackerWithoutRuntime, noStatePVC: true},
		{name: "TemplateWithBothKindsIsRefused", reason: "TemplateInvalid", template: bothKinds, noStatePVC: true},
		{name: "VMTemplateWithoutKubeVirtStaysUnreadyWithoutStartingWorkload", reason: "KubeVirtMissing", template: testVMTemplate("test-guest:v1"), noKubeVirt: true},
		{name: "WorkspaceVolumeTheSandboxDoesNotOwnIsNotUsed", reason: "VolumeLayoutMismatch", template: testWorkspaceVMTemplate("test-guest:v1"), objects: []client.Object{
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: WorkspaceVolumeName(sandboxName)}},
		}},
		{name: "TemplateDefiningTheWorkspaceVolumeItselfIsRefused", reason: "VolumeLayoutMismatch", template: workspaceVolumeDefined, noWorkspacePVC: true},
		{name: "PodTemplateWithAWorkspaceVolumeIsRefused", reason: "VolumeLayoutMismatch", template: podWithWorkspaceVolume},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c := newReconciler(t, true, tc.template, tc.objects...)
			r.Kube.kubeVirt = !tc.noKubeVirt
			reconcileOnce(t, r)
			if pod, vm := getPod(t, c), getVM(t, c); pod != nil || vm != nil {
				t.Fatalf("started a workload: Pod=%v VM=%v", pod, vm)
			}
			if tc.noStatePVC && getPVC(t, c) != nil {
				t.Fatal("created the state PVC")
			}
			if tc.noWorkspacePVC && getWorkspacePVC(t, c) != nil {
				t.Fatal("created the workspace PVC")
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

func (f *fakeQuiescer) Quiesce(_ context.Context, _ *sandboxapi.Sandbox, ifIdleSince *time.Time) (QuiesceResult, error) {
	f.calls++
	f.ifIdleSince = ifIdleSince
	if f.before != nil {
		f.before()
	}
	return f.result, f.err
}

// quiesceSessions is the Environment Runtime publishing its completed stage after a connected Sandbox was asked to seal.
func quiesceSessions(t *testing.T, r *Reconciler) {
	t.Helper()
	publishQuiesceStage(t, r, QuiesceQuiesced)
	reconcileOnce(t, r)
}

// publishSnapshot simulates a verified Runtime WatchState snapshot delivered to the
// leader-local Sandbox Controller state manager.
func publishSnapshot(t *testing.T, r *Reconciler, runtimeUID string, facts EnvironmentRuntimeFacts) {
	t.Helper()
	if r.States == nil {
		r.States = NewRuntimeStates(nil, r.Now)
	}
	sandbox := getSandbox(t, r)
	pod := getPod(t, r.Kube.client)
	if pod == nil {
		pod = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: sandbox.Namespace, Name: sandbox.Name}}
	}
	pod.UID = types.UID(runtimeUID)
	key := client.ObjectKeyFromObject(sandbox)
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
		target: runtimeTarget(sandbox, pod, pod.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey]),
		cancel: func() {}, generation: generation,
		snapshot: RuntimeSnapshot{
			SandboxUID: sandbox.UID, PodUID: runtimeUID, BootID: "test-runner-boot",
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
	sandbox := getSandbox(t, r)
	if sandbox.Status.Incarnation != nil {
		podUID := sandbox.Status.Incarnation.UID
		return podUID, r.States.Snapshot(sandbox, podUID).Facts
	}
	if pod := getPod(t, r.Kube.client); pod != nil {
		podUID := string(pod.UID)
		return podUID, r.States.Snapshot(sandbox, podUID).Facts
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
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	r.Quiescer.(*fakeQuiescer).err = errors.New("Environment Runtime unavailable after controller takeover")
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("deletion removed the Pod before sealing the accepted incarnation")
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 1 {
		t.Errorf("quiesce calls = %d without a local Runtime snapshot, want one conservative seal", calls)
	}
	if meta.IsStatusConditionTrue(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionQuiesced) {
		t.Error("an unreachable accepted incarnation was recorded as sealed")
	}
}

func TestDeletionWaitsForRuntimeToSealAndFlush(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	quiescer := r.Quiescer.(*fakeQuiescer)
	deleteSandbox(t, r)
	quiescer.err = errors.New("Environment Runtime unreachable")
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || result.RequeueAfter != quiesceDeadline || quiescer.calls != 1 {
		t.Fatalf("a failed quiesce schedules one bounded retry: calls=%d, %v, %v", quiescer.calls, result, err)
	}
	if getPod(t, c) == nil || meta.IsStatusConditionTrue(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionQuiesced) {
		t.Fatal("the Sandbox counted as sealed before the Environment Runtime reported it")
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

func deleteSandbox(t *testing.T, r *Reconciler) {
	t.Helper()
	if err := r.Rows.RequestDeletion(context.Background(), getSandbox(t, r)); err != nil {
		t.Fatal(err)
	}
}

func TestDeletionChecksLiveChildrenBeforeReleasingRecord(t *testing.T) {
	t.Parallel()
	r, live := newReconciler(t, false, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	if getPVC(t, live) == nil || getOrNil[corev1.ConfigMap](t, live, launchKey) == nil {
		t.Fatal("fixture: expected PVC and launch config")
	}
	deleteSandbox(t, r)
	// The informer has not delivered either add. The API reader and writer
	// still see the real objects.
	r.Kube.client = interceptor.NewClient(live, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return nil
		},
	})
	reconcileOnce(t, r)
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Fatalf("stop stage = %s; want Deleting until the live API confirms absence", stage)
	}
	if getPVC(t, live) != nil || getOrNil[corev1.ConfigMap](t, live, launchKey) != nil {
		t.Fatal("live children survived teardown")
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(t.Context(), sandboxKey); !apierrors.IsNotFound(err) {
		t.Fatalf("expected teardown to finish: %v", err)
	}
}

func TestDeletionWithUnresolvedTemplate(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, nil)
	reconcileOnce(t, r)
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if getOrNil[corev1.ConfigMap](t, c, launchKey) != nil {
		t.Fatal("launch ConfigMap survived teardown")
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(t.Context(), sandboxKey); !apierrors.IsNotFound(err) {
		t.Fatalf("unresolved reference prevented deletion: %v", err)
	}
}

func TestDeletionSealsThenRemovesPodThenStateVolume(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	if record := policyOf(t, r).Workload(t, namespace, sandboxName); record.Holder != (registration.Environment{Name: sandboxName, UID: types.UID(sandboxUID)}) {
		t.Fatalf("the running Sandbox's registration = %+v, want one held by the Sandbox", record)
	}
	r.Quiescer.(*fakeQuiescer).err = errors.New("Environment Runtime unreachable")
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil || getPVC(t, c) == nil || getRuntimePVC(t, c) == nil {
		t.Fatal("deletion removed the Pod or a retained PVC before the Sessions were sealed")
	}
	if incarnation := getSandbox(t, r).Status.Incarnation; incarnation == nil || incarnation.Name != sandboxName || incarnation.UID != "uid-pod" {
		t.Fatalf("deletion dropped the live Environment Runtime route before it sealed: incarnation=%v", incarnation)
	}
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageQuiescing {
		t.Errorf("stopStage = %q, want Quiescing", stage)
	}

	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("deletion left the Pod once the Sessions were sealed")
	}
	if getPVC(t, c) == nil {
		t.Fatal("the state PVC went in the same step as the Pod, while the Pod could still be writing")
	}
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Errorf("stopStage = %q while the sealed Sandbox's workload goes, want Deleting", stage)
	}
	reconcileOnce(t, r)
	if getPVC(t, c) != nil || getRuntimePVC(t, c) != nil || getOrNil[corev1.ConfigMap](t, c, launchKey) != nil {
		t.Fatal("a retained PVC or the launch ConfigMap outlived the Pod")
	}
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Errorf("stopStage = %q before the Sandbox saw its volumes go, want Deleting", stage)
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(context.Background(), sandboxKey); !apierrors.IsNotFound(err) {
		t.Fatalf("Sandbox still present after its finalizer's work: %v", err)
	}
	if registered(t, r, sandboxKey) {
		t.Fatal("the registration outlived its Sandbox's teardown")
	}
}

// Without the Sandbox CR its children carry no owner reference, so teardown finds them by the UID label alone.
func TestTeardownPreservesReplacementsOfPinnedClaims(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, workspaceTemplate("pod", templatespec.DirectoryTree))
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	reconcileOnce(t, r)

	// Recreate both claims with their original names, labels and annotations.
	claims := []*corev1.PersistentVolumeClaim{getPVC(t, c), getWorkspacePVC(t, c)}
	for _, pvc := range claims {
		if err := c.Delete(t.Context(), pvc); err != nil {
			t.Fatal(err)
		}
		pvc.ResourceVersion = ""
		pvc.UID += "-replacement"
		if err := c.Create(t.Context(), pvc); err != nil {
			t.Fatal(err)
		}
	}
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(t.Context(), sandboxKey); !apierrors.IsNotFound(err) {
		t.Fatalf("replacements blocked Sandbox deletion: %v", err)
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
		Labels: map[string]string{reference.SandboxLabel: sandboxName, reference.SandboxUIDLabel: sandboxUID},
	}}
	foreign := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "test-foreign-claim", UID: "uid-test-foreign-claim",
		Labels: map[string]string{reference.SandboxLabel: sandboxName},
	}}
	r, c := newReconciler(t, false, testTemplate("test-image:v1"), unowned, foreign)
	reconcileOnce(t, r)
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if held := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(unowned)); held == nil || held.DeletionTimestamp.IsZero() {
		t.Fatalf("PVC with the Sandbox's UID label and no owner reference = %v, want it being deleted", held)
	}
	if stage := getSandbox(t, r).Status.StopStage; stage != observedstate.StopStageDeleting {
		t.Errorf("stopStage = %q while a labelled PVC remains, want Deleting", stage)
	}
	held := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(unowned))
	held.Finalizers = nil
	if err := c.Update(context.Background(), held); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if _, err := r.Rows.Get(context.Background(), sandboxKey); !apierrors.IsNotFound(err) {
		t.Fatalf("Sandbox still present once its labelled PVC was gone: %v", err)
	}
	if getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(foreign)) == nil {
		t.Error("teardown deleted a PVC carrying only the Sandbox's name label")
	}
}

func TestDeletingAStoppedSandboxRunsItOnceMoreToQuiesce(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	pod := getPod(t, c)
	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if incarnation := getSandbox(t, r).Status.Incarnation; incarnation == nil || incarnation.UID != string(pod.UID) {
		t.Fatalf("lost Pod discarded its unsealed incarnation: %v", incarnation)
	}
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a stopped Sandbox got no Pod to seal its Sessions from")
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the sealing Pod outlived the seal")
	}
}

func TestDeletionLeavesAStateVolumeTheSandboxDoesNotOwn(t *testing.T) {
	t.Parallel()
	stale := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: StateVolumeName(sandboxName),
	}}
	r, c := newReconciler(t, false, testTemplate("test-image:v1"), stale)
	reconcileOnce(t, r)
	deleteSandbox(t, r)
	// One pass deletes the launch ConfigMap, the next lets the Sandbox go.
	for range 2 {
		reconcileOnce(t, r)
	}
	if getPVC(t, c) == nil {
		t.Fatal("deleting a Sandbox deleted a state PVC it never created")
	}
	// It never had a state PVC, so never an Environment Runtime or a Session to seal.
	if getPod(t, c) != nil {
		t.Error("a Sandbox that never ran was started to seal")
	}
	if _, err := r.Rows.Get(context.Background(), sandboxKey); !apierrors.IsNotFound(err) {
		t.Fatalf("a Sandbox with nothing to seal or delete is still present: %v", err)
	}
}

// runningWithRuntime is a running Sandbox whose Pod has a UID and whose Environment Runtime connected from it.
func runningWithRuntime(t *testing.T) (*Reconciler, client.Client) {
	t.Helper()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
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
	if getPod(t, c) == nil || getSandbox(t, r).Status.StopStage != observedstate.StopStageQuiescing {
		t.Fatal("the Pod stopped before its Environment Runtime sealed")
	}

	quiescer.err = nil
	quiesceSessions(t, r)
	if sealed := getSandbox(t, r).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
		t.Fatalf("sealed incarnation = %v, want uid-pod", sealed)
	}
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Pod outlived its seal")
	}
	if meta.IsStatusConditionTrue(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionQuiesced) {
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

func publishBootstrap(t *testing.T, r *Reconciler, state BootstrapState) {
	t.Helper()
	updateRuntimeFacts(t, r, func(facts *EnvironmentRuntimeFacts) {
		facts.Bootstrap = state
	})
}

func TestSuspensionWaitsForARunningBootstrapAndThenQuiesces(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		state BootstrapState
	}{
		{name: "succeeded", state: BootstrapSucceeded},
		{name: "failed", state: BootstrapFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c := runningWithRuntime(t)
			publishBootstrap(t, r, BootstrapRunning)
			setRunning(t, r, false)
			reconcileOnce(t, r)
			if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 || getPod(t, c) == nil || runningReason(t, r) != "SuspendPending" {
				t.Fatalf("quiesce calls = %d, Running reason = %s, want 0 and SuspendPending with the Pod kept", calls, runningReason(t, r))
			}
			if got := getReadyCondition(t, r); got.Status != metav1.ConditionFalse || got.Reason != "SuspendPending" {
				t.Errorf("Ready = %s/%s, want False/SuspendPending", got.Status, got.Reason)
			}
			quiescer := r.Quiescer.(*fakeQuiescer)
			quiescer.before = func() {
				persisted := getSandbox(t, r)
				if persisted.Status.OperatingMode != sandboxapi.OperatingModeSuspended || persisted.Status.StopStage != observedstate.StopStageQuiescing {
					t.Fatalf("Quiesce saw status %s/%s, want Suspended/Quiescing", persisted.Status.OperatingMode, persisted.Status.StopStage)
				}
				if attempt := persisted.Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" {
					t.Fatalf("Quiesce ran without a persisted attempt for uid-pod: %v", attempt)
				}
			}
			publishBootstrap(t, r, tc.state)
			reconcileOnce(t, r)
			if getSandbox(t, r).Status.StopStage != observedstate.StopStageQuiescing {
				t.Errorf("stopStage = %q once the bootstrap %s, want Quiescing", getSandbox(t, r).Status.StopStage, tc.name)
			}
		})
	}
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
	if getSandbox(t, r).Status.StopStage != observedstate.StopStageQuiescing {
		t.Errorf("stopStage = %q once the setup ended, want Quiescing", getSandbox(t, r).Status.StopStage)
	}
}

func TestDeletionDoesNotWaitForARunningBootstrap(t *testing.T) {
	t.Parallel()
	r, _ := runningWithRuntime(t)
	publishBootstrap(t, r, BootstrapRunning)
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls == 0 {
		t.Error("a delete waited for the bootstrap instead of quiescing")
	}
}

func TestAQuiescedStageSealsTheSandboxWithoutAskingRuntime(t *testing.T) {
	t.Parallel()
	r, _ := runningWithRuntime(t)
	publishQuiesceStage(t, r, QuiesceQuiesced)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	if sealed := getSandbox(t, r).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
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
	sandbox := getSandbox(t, r)
	if sandbox.Status.QuiescedIncarnation != nil || getPod(t, c) == nil || sandbox.Status.StopStage != observedstate.StopStageQuiescing ||
		meta.IsStatusConditionTrue(sandbox.Status.Conditions, sandboxapi.ConditionQuiesced) {
		t.Fatalf("stale Quiesced snapshot completed the seal: sealed=%v, stopStage=%q, ConditionQuiesced=%v, Pod present=%v",
			sandbox.Status.QuiescedIncarnation, sandbox.Status.StopStage,
			meta.IsStatusConditionTrue(sandbox.Status.Conditions, sandboxapi.ConditionQuiesced), getPod(t, c) != nil)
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
	if attempt := getSandbox(t, r).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" || !attempt.AttemptedAt.Time.Equal(now) {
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
		Claims:    sandboxclaims.Disabled(),
		Kube:      NewKubernetesBackend(c, c, true, r.Rows), Quiescer: q,
		States:      NewRuntimeStates(nil, r.Now),
		Credentials: r.Credentials, Identities: r.Identities, Now: r.Now,
		Rows: r.Rows, Namespace: r.Namespace, Templates: r.Templates,
	}
}

func TestSuspendedPassCannotRevokeSuccessor(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	stale := getSandbox(t, r)
	setRunning(t, r, true)
	reconcileOnce(t, r)
	if !registered(t, r, sandboxKey) || getPod(t, c) == nil {
		t.Fatal("expected issued credential and Pod")
	}
	if _, _, err := r.ensureRuntimeCredential(t.Context(), stale, workload{}, false); !errors.Is(err, recordstore.ErrChanged) {
		t.Fatal(err)
	}
	if !registered(t, r, sandboxKey) {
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
	if first.calls != 1 || getSandbox(t, r).Status.QuiesceAttempt == nil {
		t.Fatal("expected one outstanding quiesce attempt")
	}
	// Only the outgoing leader saw completion before losing leadership.
	publishQuiesceStage(t, r, QuiesceQuiesced)

	next := &fakeQuiescer{}
	successor := restartController(r, c, next)
	assertWaiting := func() {
		t.Helper()
		reconcileOnce(t, successor)
		status := getSandbox(t, successor).Status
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
	status := getSandbox(t, successor).Status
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
	sandbox := getSandbox(t, r)
	running := meta.FindStatusCondition(sandbox.Status.Conditions, sandboxapi.ConditionRunning)
	if running == nil || running.Status != metav1.ConditionFalse {
		t.Fatalf("Running before quiesce = %v, want an existing False condition", running)
	}
	running.LastTransitionTime = oldTransition
	if err := r.Rows.WriteStatus(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
	if got := meta.FindStatusCondition(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionRunning).LastTransitionTime; !got.Equal(&oldTransition) {
		t.Fatalf("test setup kept LastTransitionTime %s, want %s", got, oldTransition)
	}
	setRunning(t, r, false)

	first := r.Quiescer.(*fakeQuiescer)
	first.err = errors.New("ingress unavailable")
	first.before = func() {
		attempt := getSandbox(t, r).Status.QuiesceAttempt
		if attempt == nil || attempt.RunnerPodUID != "uid-pod" || !attempt.AttemptedAt.Time.Equal(now) {
			t.Fatalf("Quiesce ran before its attempt was persisted: %v", attempt)
		}
	}
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || first.calls != 1 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("the unavailable ingress gets one bounded attempt: calls=%d, %v, %v", first.calls, result, err)
	}
	if got := meta.FindStatusCondition(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionRunning).LastTransitionTime; !got.Equal(&oldTransition) {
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
	if attempt := getSandbox(t, r).Status.QuiesceAttempt; attempt != nil {
		t.Fatalf("completed quiesce retained retry state: %v", attempt)
	}
	if sealed := getSandbox(t, r).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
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
	if getSandbox(t, r).Status.QuiesceAttempt != nil || getPod(t, c) == nil || getPVC(t, c) == nil {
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
	deleteSandbox(t, r)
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
	sandbox := getSandbox(t, r)
	sandbox.Status.RunnerCredential = &sandboxapi.RunnerCredential{Kind: sandboxapi.RunnerCredentialKindPod, PodUID: "uid-next"}
	if err := r.Rows.WriteStatus(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
	credential := requestIssued(t, r, sandbox, nil)
	template, blocked, err := r.template(context.Background(), sandbox)
	if err != nil || blocked != nil {
		t.Fatalf("replacement template: blocked=%v err=%v", blocked, err)
	}
	replacement, blocked := render(sandbox, template, credential)
	if blocked != nil {
		t.Fatalf("render replacement Pod: %v", blocked)
	}
	replacement.UID = "uid-next"
	replacement.OwnerReferences = pod.OwnerReferences
	if err := c.Create(context.Background(), replacement); err != nil {
		t.Fatal(err)
	}
	requestIssued(t, r, sandbox, registration.Pod{Name: replacement.Name, UID: replacement.UID})
	publishSnapshot(t, r, "uid-next", EnvironmentRuntimeFacts{})
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatal("called replacement before publishing its accepted incarnation")
	}
	reconcileOnce(t, r)
	if quiescer.calls != 2 {
		t.Fatalf("new Environment Runtime was held to the old incarnation's deadline: calls=%d", quiescer.calls)
	}
	if attempt := getSandbox(t, r).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-next" {
		t.Fatalf("new Environment Runtime attempt = %v, want uid-next", attempt)
	}
	if incarnation := getSandbox(t, r).Status.Incarnation; incarnation == nil || incarnation.UID != "uid-next" {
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
		t.Fatal("a resumed Sandbox kept the Pod whose Environment Runtime sealed its Sessions")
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
	if meta.IsStatusConditionTrue(getSandbox(t, r).Status.Conditions, sandboxapi.ConditionReady) {
		t.Fatal("a Sandbox whose Environment Runtime refuses every Session read Ready while it was quiescing")
	}

	quiescer.result = QuiesceResult{}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if pod := getPod(t, c); pod != nil && string(pod.UID) == "uid-pod" {
		t.Fatal("the resumed Sandbox kept the incarnation whose Environment Runtime quiesced")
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
	if sealed := getSandbox(t, r).Status.QuiescedIncarnation; sealed != nil || getPod(t, c) == nil {
		t.Fatal("a quiesce that is still draining was recorded as final and the Pod removed")
	}
}

func TestDeletingASuspendedSealedSandboxAsksNoRuntime(t *testing.T) {
	t.Parallel()
	r, c := runningWithRuntime(t)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	calls := r.Quiescer.(*fakeQuiescer).calls
	deleteSandbox(t, r)
	reconcileOnce(t, r)
	if got := r.Quiescer.(*fakeQuiescer).calls; got != calls || getPod(t, c) != nil {
		t.Fatalf("seals %d -> %d, Pod present %v: the sealed Environment Runtime is not asked again nor run once more", calls, got, getPod(t, c) != nil)
	}
}

func TestAnIdleSuspendedSandboxStopsUntilItsWakeGenerationIsBumped(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	if got := getSandbox(t, r).Status.OperatingMode; got != sandboxapi.OperatingModeRunning {
		t.Fatalf("operating mode = %s, want Running", got)
	}
	suspended := getSandbox(t, r)
	idle, generation := observedstate.SuspendedByIdle, suspended.Spec.WakeGeneration
	suspended.Status.SuspendedBy, suspended.Status.SuspendedAtWakeGeneration = &idle, &generation
	if err := r.Rows.WriteStatus(context.Background(), suspended); err != nil {
		t.Fatal(err)
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("an idle-suspended Sandbox kept its Pod")
	}
	if got := getSandbox(t, r).Status.OperatingMode; got != sandboxapi.OperatingModeSuspended {
		t.Errorf("operating mode = %s, want Suspended", got)
	}
	woken := getSandbox(t, r)
	woken.Spec.WakeGeneration++
	if err := r.Rows.WriteSpec(context.Background(), woken); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a bumped wake generation did not start the Sandbox")
	}
	if got := getSandbox(t, r).Status.OperatingMode; got != sandboxapi.OperatingModeRunning {
		t.Errorf("operating mode = %s, want Running", got)
	}
}

func TestAStoppedSandboxIsSuspended(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, false, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	suspended := getSandbox(t, r)
	if suspended.Status.OperatingMode != sandboxapi.OperatingModeSuspended || suspended.Status.SuspendedBy == nil || *suspended.Status.SuspendedBy != observedstate.SuspendedByRequested {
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
		Claims:    sandboxclaims.Disabled(),
		Kube:      NewKubernetesBackend(c, c, true, r.Rows), Quiescer: quiescer,
		States:      NewRuntimeStates(nil, func() time.Time { return testNow }),
		Credentials: r.Credentials, Identities: r.Identities, Now: func() time.Time { return testNow },
		Rows: r.Rows, Namespace: r.Namespace, Templates: r.Templates,
	}
	setRunning(t, r, false)
	reconcileOnce(t, restarted)
	if quiescer.calls != 1 || getPod(t, c) == nil {
		t.Fatalf("takeover with no local snapshot made %d quiesce calls and left Pod present=%v; want one conservative attempt", quiescer.calls, getPod(t, c) != nil)
	}
	if attempt := getSandbox(t, r).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" {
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
	status := getSandbox(t, r).Status
	if quiescer.calls != 1 || status.QuiesceAttempt == nil || status.QuiescedIncarnation != nil || getPod(t, c) == nil {
		t.Fatalf("stale controller sealed a workload or lost the attempt: calls=%d status=%+v", quiescer.calls, status)
	}
}

func TestStaleEmptyWorkloadCannotUnbindSuccessor(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	old := restartController(r, c, &fakeQuiescer{})
	ran := false
	var prior *sandboxapi.Sandbox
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
		issueCredential(t, r, sandboxKey)
		prior = getSandbox(t, r)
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
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	sb := getSandbox(t, r)
	lost := errors.New("response lost")
	r.Kube.client = interceptor.NewClient(c, interceptor.Funcs{
		Create: func(ctx context.Context, api client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := api.Create(ctx, obj, opts...); err != nil {
				return err
			}
			return lost
		},
	})
	pod := &corev1.Pod{ObjectMeta: owned(sb)}
	if err := r.Kube.createChild(t.Context(), sb, "Pod", pod); !errors.Is(err, lost) {
		t.Fatalf("create: %v", err)
	}
	successor := restartController(r, c, &fakeQuiescer{})
	if err := successor.Kube.recoverCreate(t.Context(), sb); err != nil {
		t.Fatal(err)
	}
	if pending, err := r.Rows.PendingChildCreate(t.Context(), sb.UID); pending != nil || err != nil {
		t.Fatalf("pending=%v: %v", pending, err)
	}
	if got := getPod(t, c); got == nil || got.UID != pod.UID {
		t.Fatal("lost original Pod")
	}
}

func TestUnconfirmedCreateBlocksDeletionUntilLiveEvidence(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, false, testTemplate("test-image:v1"))
	sb := getSandbox(t, r)
	op := recordstore.ChildCreate{Kind: "Pod", Name: sb.Name, Attempt: uuid.New()}
	if err := r.Rows.BeginChildCreate(t.Context(), sb, op); err != nil {
		t.Fatal(err)
	}
	deleteSandbox(t, r)
	successor := restartController(r, c, &fakeQuiescer{})
	if _, err := successor.Reconcile(t.Context(), request); err == nil {
		t.Fatal("accepted missing Pod")
	}
	if reason := runningReason(t, r); reason != "ChildCreateUnconfirmed" {
		t.Fatalf("reason = %s", reason)
	}
	pod := &corev1.Pod{ObjectMeta: owned(sb)}
	if err := c.Create(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	if _, err := successor.Reconcile(t.Context(), request); err == nil {
		t.Fatal("accepted different create")
	}
	if err := r.Rows.Remove(t.Context(), getSandbox(t, r)); err == nil {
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
	if _, err := r.Rows.Get(t.Context(), sandboxKey); !apierrors.IsNotFound(err) {
		t.Fatalf("not removed: %v", err)
	}
}

func TestLauncherReceiptSurvivesFirstStatusConflict(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, firecrackerTemplate())
	r.Kube.client = interceptor.NewClient(c, interceptor.Funcs{Create: func(ctx context.Context, api client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if err := api.Create(ctx, obj, opts...); err != nil {
			return err
		}
		if _, ok := obj.(*corev1.Pod); ok {
			changeSpec(t, r, func(spec *sandboxapi.SandboxSpec) { spec.WakeGeneration++ })
		}
		return nil
	}})
	conflicted := false
	for range 5 {
		issueCredential(t, r, sandboxKey)
		_, err := r.Reconcile(t.Context(), request)
		if errors.Is(err, recordstore.ErrChanged) {
			conflicted = true
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	pod := getPod(t, c)
	if pod == nil || !conflicted {
		t.Fatal("expected created launcher and failed write")
	}
	pending, err := r.Rows.PendingChildCreate(t.Context(), getSandbox(t, r).UID)
	if err != nil {
		t.Fatal(err)
	}
	if pending == nil {
		t.Fatal("lost create receipt before launcher UID was durable")
	}
	restart := restartController(r, c, &fakeQuiescer{})
	if err := restart.Kube.recoverCreate(t.Context(), getSandbox(t, r)); err != nil {
		t.Fatal(err)
	}
	bound := getSandbox(t, r).Status.RunnerCredential
	if bound == nil || bound.PodUID != string(pod.UID) {
		t.Fatal("recovery did not pin launcher")
	}
	if err := c.Delete(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, restart)
	if getPod(t, c) != nil || runningReason(t, r) != "FirecrackerLauncherLost" {
		t.Fatal("restarted after launcher loss")
	}
}

func TestThrottleDoesNotStrandCreate(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	attempts := 0
	r.Kube.client = interceptor.NewClient(c, interceptor.Funcs{Create: func(ctx context.Context, api client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		attempts++
		if attempts == 1 {
			return apierrors.NewTooManyRequests("request rejected before dispatch", 1)
		}
		return api.Create(ctx, obj, opts...)
	}})
	for range 5 {
		issueCredential(t, r, sandboxKey)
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

func TestCheckpointWithMismatchedIdentityCannotWake(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, firecrackerTemplate())
	status := &testFirecrackerStatus{state: FirecrackerState{PodUID: "uid-pod", Phase: "running"}}
	r.FirecrackerStatus = status
	reconcileOnce(t, r)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	status.state.Phase = "suspended"
	reconcileOnce(t, r)
	if getSandbox(t, r).Status.StopStage != observedstate.StopStageStopped {
		t.Fatal("expected stopped checkpoint")
	}
	next := policyOf(t, r).CreateIdentityAndWait(t, "new-actor")
	changeSpec(t, r, func(spec *sandboxapi.SandboxSpec) {
		spec.Identity = &sandboxapi.IdentityRef{Name: next.Name, UID: next.UID}
	})
	setRunning(t, r, true)
	for range 3 {
		reconcileOnce(t, r)
	}
	p := getPod(t, c)
	if p == nil || p.Annotations[FirecrackerRunningAnnotation] != "false" {
		t.Errorf("credential mismatch did not block wake: status=%s", runningReason(t, r))
	}
	if runningReason(t, r) != "RunnerCredentialMismatch" {
		t.Fatal(runningReason(t, r))
	}
}
