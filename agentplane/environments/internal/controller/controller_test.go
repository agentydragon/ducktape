package sandboxcontroller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	runtimeschema "k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	namespace    = "test-sandboxes"
	templateName = "test-template"
	sandboxName  = "test-sandbox"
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

func testTemplate(image string) *sandboxapi.SandboxTemplate {
	return &sandboxapi.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: templateName},
		Spec: sandboxapi.SandboxTemplateSpec{
			Pod: &corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app.kubernetes.io/name": "test-runner"}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name:         "environment-runtime",
					Image:        image,
					VolumeMounts: []corev1.VolumeMount{{Name: "state", MountPath: "/state"}},
				}}},
			},
			StateVolume: sandboxapi.StateVolume{Name: "state", Layout: sandboxapi.VolumeLayout{Type: sandboxapi.DirectoryTree}, Claim: corev1.PersistentVolumeClaimSpec{
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse("1Gi"),
				}},
			}},
		},
	}
}

func newReconciler(t *testing.T, running bool, objects ...client.Object) (*Reconciler, client.WithWatch) {
	t.Helper()
	scheme := testscheme.New(t)
	addCertificateKind(scheme)
	// A Sandbox acts as an Identity; the fixture's names a live one, created through PolicyService below.
	sandbox := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: sandboxName, UID: "uid-sandbox"},
		Spec:       sandboxapi.SandboxSpec{Template: templateName, Running: running, Identity: &sandboxapi.IdentityRef{Name: defaultTestIdentity}},
	}
	// A tracker without managed fields: the fake client's default one cannot convert KubeVirt's
	// uint64 fields.
	tracker := clienttesting.NewObjectTracker(scheme, serializer.NewCodecFactory(scheme).UniversalDecoder())
	podCount := 0
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjectTracker(tracker).WithObjects(append(objects, sandbox)...).
		WithStatusSubresource(&sandboxapi.Sandbox{}, &kubevirtv1.VirtualMachineInstance{}, &workloadapi.WorkloadCredential{}).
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
	policy := policyservicetesting.New(t, c, namespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, defaultTestIdentity)
	r := &Reconciler{
		Claims: sandboxclaims.Disabled(),
		Client: c, Objects: c, KubeVirt: true, Quiescer: &fakeQuiescer{},
		States:      NewRuntimeStates(nil, func() time.Time { return testNow }),
		Credentials: testRequester(t, c), Identities: policy.View(), Now: func() time.Time { return testNow },
	}
	registerIdentities(t, r, policy, identity)
	return r, c
}

func TestMain(m *testing.M) { os.Exit(policyservicetesting.RunTests(m.Run)) }

// deleteIdentity deletes identity as Flux pruning would and returns once r's view no longer holds it.
func deleteIdentity(t *testing.T, r *Reconciler, identity auth.Identity) {
	t.Helper()
	policyOf(t, r).DeleteOutOfBandAndWait(t, identity)
}

func reconcileOnce(t *testing.T, r *Reconciler) {
	t.Helper()
	for attempt := 0; attempt < 5; attempt++ {
		issueCredential(t, r.Client, sandboxKey)
		if _, err := r.Reconcile(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		var sandbox sandboxapi.Sandbox
		if err := r.Client.Get(context.Background(), sandboxKey, &sandbox); err != nil {
			if apierrors.IsNotFound(err) {
				return
			}
			t.Fatal(err)
		}
		condition := meta.FindStatusCondition(sandbox.Status.Conditions, sandboxapi.ConditionRunning)
		credentialPending := condition != nil && slices.Contains([]string{"Requested", "CertificatePending", "CertificateSecretPending", "RunnerCredentialPending"}, condition.Reason)
		pod := getPod(t, r.Client)
		incarnationPending := condition != nil && condition.Reason == "Starting" &&
			(sandbox.Spec.Running || !sandbox.DeletionTimestamp.IsZero()) && pod != nil &&
			(sandbox.Status.Incarnation == nil || sandbox.Status.Incarnation.UID != string(pod.UID))
		if !credentialPending && !incarnationPending {
			return
		}
	}
	t.Fatalf("Environment Runtime credential stayed pending after 5 fake-signer reconciles: %s", runningReason(t, r.Client))
}

func getSandbox(t *testing.T, c client.Client) *sandboxapi.Sandbox {
	t.Helper()
	var sandbox sandboxapi.Sandbox
	if err := c.Get(context.Background(), sandboxKey, &sandbox); err != nil {
		t.Fatal(err)
	}
	return &sandbox
}

func setRunning(t *testing.T, c client.Client, running bool) {
	t.Helper()
	sandbox := getSandbox(t, c)
	sandbox.Spec.Running = running
	if err := c.Update(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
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

func runningReason(t *testing.T, c client.Client) string {
	t.Helper()
	condition := meta.FindStatusCondition(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionRunning)
	if condition == nil {
		t.Fatal("no Running condition")
	}
	return condition.Reason
}

func getReadyCondition(t *testing.T, c client.Client) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionReady)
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

func getCondition(t *testing.T, c client.Client, conditionType string) *metav1.Condition {
	t.Helper()
	condition := meta.FindStatusCondition(getSandbox(t, c).Status.Conditions, conditionType)
	if condition == nil {
		t.Fatalf("no %s condition", conditionType)
	}
	return condition
}

func TestSandboxIsReadyWhileItsPodIsReadyAndItsRuntimeConnected(t *testing.T) {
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
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionFalse || got.Reason != "PodNotReady" {
		t.Errorf("Ready = %s/%s with a running Pod that is not Ready, want False/PodNotReady", got.Status, got.Reason)
	}
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	reconcileOnce(t, r)
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionTrue {
		t.Errorf("Ready = %s/%s with a Ready Pod and a connected Environment Runtime, want True", got.Status, got.Reason)
	}
	if got := getCondition(t, c, sandboxapi.ConditionWorkloadReady); got.Status != metav1.ConditionTrue {
		t.Errorf("WorkloadReady = %s/%s, want True", got.Status, got.Reason)
	}
}

func TestReadyWaitsForTheBootstrapAndStopsOnItsFailure(t *testing.T) {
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
			setBootstrap(t, c, "echo test-bootstrap")
			reconcileOnce(t, r)
			pod := getPod(t, c)
			pod.UID = "uid-pod"
			if err := c.Update(context.Background(), pod); err != nil {
				t.Fatal(err)
			}
			setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
			publishSnapshot(t, r, "uid-pod", EnvironmentRuntimeFacts{Bootstrap: tc.bootstrap})
			reconcileOnce(t, r)
			bootstrapped, ready := getCondition(t, c, sandboxapi.ConditionBootstrapped), getReadyCondition(t, c)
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
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	if got := getCondition(t, c, sandboxapi.ConditionBootstrapped); got.Status != metav1.ConditionTrue || got.Reason != "NoBootstrap" {
		t.Errorf("Bootstrapped = %s/%s, want True/NoBootstrap", got.Status, got.Reason)
	}
}

func TestStatusConditionsUseRuntimeStateSnapshot(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	setBootstrap(t, c, "echo test-bootstrap")
	sandbox := getSandbox(t, c)
	publishSnapshot(t, r, "uid-pod", EnvironmentRuntimeFacts{Bootstrap: BootstrapSucceeded})
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: sandboxName, UID: "uid-pod"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	if _, err := r.updateStatus(context.Background(), sandbox, workload{pod: pod, runtimeIncarnationPublished: true}, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, conditionType := range []string{sandboxapi.ConditionEnvironmentRuntimeConnected, sandboxapi.ConditionBootstrapped} {
		condition := getCondition(t, c, conditionType)
		if condition.Status != metav1.ConditionTrue {
			t.Errorf("%s = %s/%s, want True from the current Runtime snapshot", conditionType, condition.Status, condition.Reason)
		}
	}
}

func TestAutosuspendBlockersRequireTheCurrentConnectedIncarnationAndDoNotChurn(t *testing.T) {
	r, c := runningWithRuntime(t)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	setIdleSuspendAfter(t, c, durationPtr(idleSuspendAfter))
	setBootstrap(t, c, "echo test-bootstrap")
	statusClient := &countingStatusClient{Client: r.Client}
	r.Client = statusClient
	facts := EnvironmentRuntimeFacts{AutosuspendBlockers: []sandboxapi.AutosuspendBlocker{{
		Reason: sandboxapi.AutosuspendBlockerBootstrap,
	}}, Bootstrap: BootstrapRunning}
	publishSnapshot(t, r, "uid-pod", facts)
	reconcileOnce(t, r)
	sandbox := getSandbox(t, c)
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionFalse || got.Reason != "BootstrapRunning" {
		t.Fatalf("Ready = %s/%s with a running bootstrap, want False/BootstrapRunning", got.Status, got.Reason)
	}
	if len(sandbox.Status.IdleSuspendBlockers) != 1 || sandbox.Status.IdleSuspendBlockers[0].Reason != sandboxapi.AutosuspendBlockerBootstrap {
		t.Fatalf("blockers = %+v while the current Environment Runtime is connected during bootstrap", sandbox.Status.IdleSuspendBlockers)
	}
	writes, resourceVersion := statusClient.statusUpdates, sandbox.ResourceVersion
	reconcileOnce(t, r)
	if unchanged := getSandbox(t, c); statusClient.statusUpdates != writes || unchanged.ResourceVersion != resourceVersion {
		t.Fatalf("identical blockers caused status churn: updates %d -> %d, resourceVersion %q -> %q", writes, statusClient.statusUpdates, resourceVersion, unchanged.ResourceVersion)
	}

	publishSnapshot(t, r, "uid-earlier-incarnation", facts)
	reconcileOnce(t, r)
	if got := getSandbox(t, c).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("blockers from an earlier incarnation were published: %+v", got)
	}
	if got := getCondition(t, c, sandboxapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Fatalf("EnvironmentRuntimeConnected = %s/%s without a current-incarnation snapshot", got.Status, got.Reason)
	}

	r.Now = func() time.Time { return testNow }
	publishSnapshot(t, r, "uid-pod", facts)
	r.Now = func() time.Time { return testNow.Add(2 * time.Minute) }
	reconcileOnce(t, r)
	if got := getSandbox(t, c).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("expired Environment Runtime facts were published: %+v", got)
	}
	if got := getCondition(t, c, sandboxapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "ConnectionLost" {
		t.Fatalf("EnvironmentRuntimeConnected = %s/%s after Runtime state expired", got.Status, got.Reason)
	}

	r.Now = func() time.Time { return testNow }
	setIdleSuspendAfter(t, c, nil)
	reconcileOnce(t, r)
	if got := getSandbox(t, c).Status.IdleSuspendBlockers; len(got) != 0 {
		t.Fatalf("disabled autosuspend published blockers: %+v", got)
	}
	writes = statusClient.statusUpdates
	r.Now = func() time.Time { return testNow }
	facts.AutosuspendBlockers = []sandboxapi.AutosuspendBlocker{{Reason: sandboxapi.AutosuspendBlockerAdmission}}
	publishSnapshot(t, r, "uid-pod", facts)
	reconcileOnce(t, r)
	if statusClient.statusUpdates != writes {
		t.Fatal("a blocker-only change wrote Sandbox status while autosuspend was disabled")
	}
}

func TestSandboxWhoseRuntimeNeverConnectedIsNotReady(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	result, err := r.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got := getCondition(t, c, sandboxapi.ConditionWorkloadReady); got.Status != metav1.ConditionTrue {
		t.Errorf("WorkloadReady = %s/%s with a Ready Pod, want True", got.Status, got.Reason)
	}
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Errorf("Ready = %s/%s, want False/NeverConnected", got.Status, got.Reason)
	}
	if result.RequeueAfter != 0 {
		t.Errorf("requeue = %s, want none: the RuntimeStates watch enqueues when the Environment Runtime connects", result.RequeueAfter)
	}
}

func TestRuntimeOfAnEarlierIncarnationDoesNotMakeTheSandboxReady(t *testing.T) {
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
	if got := getCondition(t, c, sandboxapi.ConditionEnvironmentRuntimeConnected); got.Status != metav1.ConditionFalse || got.Reason != "NeverConnected" {
		t.Errorf("EnvironmentRuntimeConnected = %s/%s without a current-incarnation snapshot, want False/NeverConnected", got.Status, got.Reason)
	}
}

func TestRuntimeObservationDropIsToleratedUntilTheGraceLapses(t *testing.T) {
	r, c := runningWithRuntime(t)
	setPodReady(t, c, getPod(t, c), corev1.ConditionTrue)
	reconcileOnce(t, r)
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionTrue {
		t.Fatalf("Ready = %s/%s with a connected Environment Runtime, want True", got.Status, got.Reason)
	}
	// A lost stream remains connected through the one-minute reconnect grace.
	r.Now = func() time.Time { return testNow.Add(45 * time.Second) }
	result, err := r.Reconcile(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionTrue {
		t.Errorf("Ready = %s/%s inside the grace, want True", got.Status, got.Reason)
	}
	if want := runtimeStateTimeout + runtimeDisconnectGrace - 45*time.Second; result.RequeueAfter != want {
		t.Errorf("requeue = %s, want %s, when the observation grace expires", result.RequeueAfter, want)
	}
	r.Now = func() time.Time { return testNow.Add(2 * time.Minute) }
	if result := reconcileResult(t, r); result.RequeueAfter != 0 {
		t.Errorf("requeue = %s for a lapsed connection, want none: the next Runtime snapshot enqueues", result.RequeueAfter)
	}
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionFalse || got.Reason != "ConnectionLost" {
		t.Errorf("Ready = %s/%s past the grace, want False/ConnectionLost", got.Status, got.Reason)
	}
	if pod := getPod(t, c); !pod.DeletionTimestamp.IsZero() {
		t.Error("the Pod is deleted because its connection lapsed; nothing is replaced for it")
	}
}

func TestSandboxThatIsNotRunningIsNotReadyForTheSameReason(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	got := getReadyCondition(t, c)
	if got.Status != metav1.ConditionFalse || got.Reason != runningReason(t, c) {
		t.Errorf("Ready = %s/%s before the Pod runs, want False with the Running reason %s", got.Status, got.Reason, runningReason(t, c))
	}
}

func TestRunningSandboxGetsStateVolumeAndPod(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)

	pvc := getPVC(t, c)
	if pvc == nil {
		t.Fatal("no state PVC")
	}
	owner := metav1.GetControllerOf(pvc)
	if owner == nil || owner.UID != "uid-sandbox" || (owner.BlockOwnerDeletion != nil && *owner.BlockOwnerDeletion) {
		t.Errorf("state PVC owner = %v; want the Sandbox, without blocking its deletion so foreground deletion cannot remove the state before the seal", owner)
	}
	if pvc.Labels[sandboxapi.SandboxLabel] != sandboxName || pvc.Labels[sandboxapi.SandboxUIDLabel] != "uid-sandbox" {
		t.Errorf("state PVC labels = %v", pvc.Labels)
	}
	if got := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; got.String() != "1Gi" {
		t.Errorf("state PVC request = %s, want the template's 1Gi", got.String())
	}

	pod := getPod(t, c)
	if pod == nil {
		t.Fatal("no Pod")
	}
	if !metav1.IsControlledBy(pod, getSandbox(t, c)) {
		t.Errorf("Pod owner references = %v", pod.OwnerReferences)
	}
	if pod.Labels[sandboxapi.SandboxLabel] != sandboxName || pod.Labels[sandboxapi.SandboxUIDLabel] != "uid-sandbox" ||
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
	if status := getSandbox(t, c).Status; status.Incarnation == nil || status.Incarnation.Name != sandboxName {
		t.Errorf("status incarnation = %v", status.Incarnation)
	}
	if reason := runningReason(t, c); reason != "Starting" {
		t.Errorf("Running reason = %s, want Starting before the Pod runs", reason)
	}
}

func TestChildrenMadeWithoutTheUIDLabelGetIt(t *testing.T) {
	template := testTemplate("test-image:v1")
	r, c := newReconciler(t, false, template)
	sandbox := getSandbox(t, c)
	nameLabelOnly := map[string]string{sandboxapi.SandboxLabel: sandbox.Name}
	controlled := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: StateVolumeName(sandbox.Name), Labels: nameLabelOnly},
		Spec:       *template.Spec.StateVolume.Claim.DeepCopy(),
	}
	if err := controllerutil.SetControllerReference(sandbox, controlled, r.Scheme(), controllerutil.WithBlockOwnerDeletion(false)); err != nil {
		t.Fatal(err)
	}
	foreign := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "test-foreign-claim", Labels: nameLabelOnly},
		Spec:       *template.Spec.StateVolume.Claim.DeepCopy(),
	}
	for _, object := range []client.Object{controlled, foreign} {
		if err := c.Create(context.Background(), object); err != nil {
			t.Fatal(err)
		}
	}
	reconcileOnce(t, r)

	if labels := getPVC(t, c).Labels; labels[sandboxapi.SandboxLabel] != sandbox.Name || labels[sandboxapi.SandboxUIDLabel] != string(sandbox.UID) {
		t.Errorf("state PVC labels = %v, want the Sandbox's name and UID", labels)
	}
	if labels := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(foreign)).Labels; len(labels) != 1 {
		t.Errorf("a PVC the Sandbox does not control was labelled %v", labels)
	}
}

func TestUnschedulablePodConditionReachesSandboxReady(t *testing.T) {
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
	if got := getCondition(t, c, sandboxapi.ConditionRunning); got.Reason != "Unschedulable" || got.Message != "0/2 nodes are available: PVC is not bound" {
		t.Errorf("Running = %s: %q, want the PodScheduled failure", got.Reason, got.Message)
	}
	if got := getReadyCondition(t, c); got.Status != metav1.ConditionFalse || got.Reason != "Unschedulable" || got.Message != "0/2 nodes are available: PVC is not bound" {
		t.Errorf("Ready = %s/%s: %q, want the PodScheduled failure", got.Status, got.Reason, got.Message)
	}
}

func TestStartingPodReportsWhatItsLatestEventSaysItWaitsOn(t *testing.T) {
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
	if got := getReadyCondition(t, c); got.Reason != "PullingImage" || !strings.Contains(got.Message, `Pulling image "test-image:v1"`) {
		t.Errorf("Ready = %s: %q, want the image pull", got.Reason, got.Message)
	}

	if err := c.Create(context.Background(), event("mount", "FailedMount", "MountVolume.SetUp failed", testNow.Add(-time.Minute), pod.UID)); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if got := getReadyCondition(t, c); got.Reason != "Starting" || !strings.Contains(got.Message, "MountVolume.SetUp failed") {
		t.Errorf("Ready = %s: %q, want Starting with the latest event", got.Reason, got.Message)
	}
}

func TestStoppedSandboxKeepsStateVolumeWithoutPod(t *testing.T) {
	r, c := newReconciler(t, false, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	if getPVC(t, c) == nil {
		t.Fatal("a stopped Sandbox still holds its state PVC")
	}
	if getPod(t, c) != nil {
		t.Fatal("a stopped Sandbox has a Pod")
	}
	if stage := getSandbox(t, c).Status.StopStage; stage != sandboxapi.StopStageStopped {
		t.Errorf("stopStage = %q, want Stopped", stage)
	}
}

func TestStopDeletesPodAndKeepsStateVolume(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	setRunning(t, c, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("stopping left the Pod")
	}
	if getPVC(t, c) == nil {
		t.Fatal("stopping deleted the state PVC")
	}
	reconcileOnce(t, r)
	if stage := getSandbox(t, c).Status.StopStage; stage != sandboxapi.StopStageStopped {
		t.Errorf("stopStage = %q, want Stopped", stage)
	}
	if incarnation := getSandbox(t, c).Status.Incarnation; incarnation != nil {
		t.Errorf("a stopped Sandbox reports incarnation %v", incarnation)
	}
}

func TestStartResolvesTheTemplateAsItIsThen(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	setRunning(t, c, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)

	template := testTemplate("test-image:v2")
	var current sandboxapi.SandboxTemplate
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(template), &current); err != nil {
		t.Fatal(err)
	}
	current.Spec = template.Spec
	if err := c.Update(context.Background(), &current); err != nil {
		t.Fatal(err)
	}
	setRunning(t, c, true)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil || pod.Spec.Containers[0].Image != "test-image:v2" {
		t.Fatalf("restarted Pod = %v, want the updated template's image", pod)
	}
}

func TestPodGoneOnItsOwnIsReplaced(t *testing.T) {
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
	if pvc := getPVC(t, c); pvc == nil || !metav1.IsControlledBy(pvc, getSandbox(t, c)) {
		t.Fatal("the state PVC did not survive the Pod")
	}
}

func TestEndedPodIsDeleted(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	pod := getPod(t, c)
	pod.Status.Phase = corev1.PodFailed
	if err := c.Status().Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if reason := runningReason(t, c); reason != "PodEnded" {
		t.Errorf("Running reason = %s, want PodEnded", reason)
	}
	if getPod(t, c) != nil {
		t.Fatal("the ended Pod was not deleted to make way for the next incarnation")
	}
}

func TestSuspendedThenResumedPodRunsTheCurrentTemplateAndRecordsItsSpec(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	before := getPod(t, c)
	replaceTemplate(t, c, testTemplate("test-image:v2"))
	setRunning(t, c, false)
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	setRunning(t, c, true)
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
	stateVolumeDefined := testTemplate("test-image:v1")
	stateVolumeDefined.Spec.Pod.Spec.Volumes = []corev1.Volume{{Name: "state", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
	noRuntimeContainer := testTemplate("test-image:v1")
	noRuntimeContainer.Spec.Pod.Spec.Containers[0].Name = "not-the-runner"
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
		objects        []client.Object
		noKubeVirt     bool
		noStatePVC     bool
		noWorkspacePVC bool
	}{
		{name: "MissingTemplateBlocksStart", reason: "TemplateNotFound", noStatePVC: true},
		{name: "TemplateDefiningTheStateVolumeIsRefused", reason: "TemplateInvalid", objects: []client.Object{stateVolumeDefined}},
		{name: "StateVolumeTheSandboxDoesNotOwnIsNotUsed", reason: "StateVolumeConflict", objects: []client.Object{
			testTemplate("test-image:v1"),
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: StateVolumeName(sandboxName)}},
		}},
		{name: "ForeignLaunchConfigMapBlocksThePod", reason: "ConfigMapConflict", objects: []client.Object{
			testTemplate("test-image:v1"),
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: LaunchConfigMapName(sandboxName)}},
		}},
		{name: "TemplateWithoutAnEnvironmentRuntimeContainerIsRefused", reason: "TemplateInvalid", objects: []client.Object{noRuntimeContainer}},
		{name: "TemplateWithBothKindsIsRefused", reason: "TemplateInvalid", objects: []client.Object{bothKinds}, noStatePVC: true},
		{name: "VMTemplateWithoutKubeVirtStaysUnreadyWithoutStartingWorkload", reason: "KubeVirtMissing", objects: []client.Object{testVMTemplate("test-guest:v1")}, noKubeVirt: true},
		{name: "WorkspaceVolumeTheSandboxDoesNotOwnIsNotUsed", reason: "VolumeLayoutMismatch", objects: []client.Object{
			testWorkspaceVMTemplate("test-guest:v1"),
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: WorkspaceVolumeName(sandboxName)}},
		}},
		{name: "TemplateDefiningTheWorkspaceVolumeItselfIsRefused", reason: "VolumeLayoutMismatch", objects: []client.Object{workspaceVolumeDefined}, noWorkspacePVC: true},
		{name: "PodTemplateWithAWorkspaceVolumeIsRefused", reason: "VolumeLayoutMismatch", objects: []client.Object{podWithWorkspaceVolume}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, c := newReconciler(t, true, tc.objects...)
			r.KubeVirt = !tc.noKubeVirt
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
			if reason := runningReason(t, c); reason != tc.reason {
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
	sandbox := getSandbox(t, r.Client)
	pod := getPod(t, r.Client)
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
		sandbox: sandbox.DeepCopy(), pod: pod.DeepCopy(), credentialID: pod.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey],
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
	sandbox := getSandbox(t, r.Client)
	if sandbox.Status.Incarnation != nil {
		podUID := sandbox.Status.Incarnation.UID
		return podUID, r.States.Snapshot(sandbox, podUID).Facts
	}
	if pod := getPod(t, r.Client); pod != nil {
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
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	r.Quiescer.(*fakeQuiescer).err = errors.New("Environment Runtime unavailable after controller takeover")
	deleteSandbox(t, c)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("deletion removed the Pod before sealing the accepted incarnation")
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 1 {
		t.Errorf("quiesce calls = %d without a local Runtime snapshot, want one conservative seal", calls)
	}
	if meta.IsStatusConditionTrue(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionQuiesced) {
		t.Error("an unreachable accepted incarnation was recorded as sealed")
	}
}

func TestDeletionWaitsForRuntimeToSealAndFlush(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	quiescer := r.Quiescer.(*fakeQuiescer)
	deleteSandbox(t, c)
	quiescer.err = errors.New("Environment Runtime unreachable")
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || result.RequeueAfter != quiesceDeadline || quiescer.calls != 1 {
		t.Fatalf("a failed quiesce schedules one bounded retry: calls=%d, %v, %v", quiescer.calls, result, err)
	}
	if getPod(t, c) == nil || meta.IsStatusConditionTrue(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionQuiesced) {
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

func deleteSandbox(t *testing.T, c client.Client) {
	t.Helper()
	if err := c.Delete(context.Background(), getSandbox(t, c)); err != nil {
		t.Fatal(err)
	}
}

func TestDeletionSealsThenRemovesPodThenStateVolume(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	connect(t, r, string(getPod(t, c).UID))
	r.Quiescer.(*fakeQuiescer).err = errors.New("Environment Runtime unreachable")
	deleteSandbox(t, c)
	reconcileOnce(t, r)
	if getPod(t, c) == nil || getPVC(t, c) == nil {
		t.Fatal("deletion removed the Pod or the state PVC before the Sessions were sealed")
	}
	if incarnation := getSandbox(t, c).Status.Incarnation; incarnation == nil || incarnation.Name != sandboxName || incarnation.UID != "uid-pod" {
		t.Fatalf("deletion dropped the live Environment Runtime route before it sealed: incarnation=%v", incarnation)
	}
	if stage := getSandbox(t, c).Status.StopStage; stage != sandboxapi.StopStageQuiescing {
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
	if stage := getSandbox(t, c).Status.StopStage; stage != sandboxapi.StopStageDeleting {
		t.Errorf("stopStage = %q while the sealed Sandbox's workload goes, want Deleting", stage)
	}
	reconcileOnce(t, r)
	if getPVC(t, c) != nil || getOrNil[corev1.ConfigMap](t, c, launchKey) != nil {
		t.Fatal("the state PVC or the launch ConfigMap outlived the Pod")
	}
	if stage := getSandbox(t, c).Status.StopStage; stage != sandboxapi.StopStageDeleting {
		t.Errorf("stopStage = %q before the Sandbox saw its volumes go, want Deleting", stage)
	}
	reconcileOnce(t, r)
	var sandbox sandboxapi.Sandbox
	if err := c.Get(context.Background(), sandboxKey, &sandbox); !apierrors.IsNotFound(err) {
		t.Fatalf("Sandbox still present after its finalizer's work: %v", err)
	}
}

// Without the Sandbox CR its children carry no owner reference, so teardown finds them by the UID label alone.
func TestTeardownWaitsForEveryChildCarryingTheUIDLabel(t *testing.T) {
	unowned := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "test-unowned-claim", UID: "uid-test-unowned-claim", Finalizers: []string{"test.example/hold"},
		Labels: map[string]string{sandboxapi.SandboxLabel: sandboxName, sandboxapi.SandboxUIDLabel: "uid-sandbox"},
	}}
	foreign := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "test-foreign-claim", UID: "uid-test-foreign-claim",
		Labels: map[string]string{sandboxapi.SandboxLabel: sandboxName},
	}}
	r, c := newReconciler(t, false, testTemplate("test-image:v1"), unowned, foreign)
	reconcileOnce(t, r)
	deleteSandbox(t, c)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if held := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(unowned)); held == nil || held.DeletionTimestamp.IsZero() {
		t.Fatalf("PVC with the Sandbox's UID label and no owner reference = %v, want it being deleted", held)
	}
	if stage := getSandbox(t, c).Status.StopStage; stage != sandboxapi.StopStageDeleting {
		t.Errorf("stopStage = %q while a labelled PVC remains, want Deleting", stage)
	}
	held := getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(unowned))
	held.Finalizers = nil
	if err := c.Update(context.Background(), held); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if err := c.Get(context.Background(), sandboxKey, &sandboxapi.Sandbox{}); !apierrors.IsNotFound(err) {
		t.Fatalf("Sandbox still present once its labelled PVC was gone: %v", err)
	}
	if getOrNil[corev1.PersistentVolumeClaim](t, c, client.ObjectKeyFromObject(foreign)) == nil {
		t.Error("teardown deleted a PVC carrying only the Sandbox's name label")
	}
}

func TestDeletingAStoppedSandboxRunsItOnceMoreToQuiesce(t *testing.T) {
	r, c := runningWithRuntime(t)
	pod := getPod(t, c)
	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setRunning(t, c, false)
	reconcileOnce(t, r)
	if incarnation := getSandbox(t, c).Status.Incarnation; incarnation == nil || incarnation.UID != string(pod.UID) {
		t.Fatalf("lost Pod discarded its unsealed incarnation: %v", incarnation)
	}
	deleteSandbox(t, c)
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
	stale := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: StateVolumeName(sandboxName),
	}}
	r, c := newReconciler(t, false, testTemplate("test-image:v1"), stale)
	reconcileOnce(t, r)
	deleteSandbox(t, c)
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
	var sandbox sandboxapi.Sandbox
	if err := c.Get(context.Background(), sandboxKey, &sandbox); !apierrors.IsNotFound(err) {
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
	r, c := runningWithRuntime(t)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = errors.New("Environment Runtime unreachable")
	setRunning(t, c, false)
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || result.RequeueAfter == 0 {
		t.Fatalf("a failed seal is asked again: %v, %v", result, err)
	}
	if getPod(t, c) == nil || getSandbox(t, c).Status.StopStage != sandboxapi.StopStageQuiescing {
		t.Fatal("the Pod stopped before its Environment Runtime sealed")
	}

	quiescer.err = nil
	quiesceSessions(t, r)
	if sealed := getSandbox(t, c).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
		t.Fatalf("sealed incarnation = %v, want uid-pod", sealed)
	}
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Pod outlived its seal")
	}
	if meta.IsStatusConditionTrue(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionQuiesced) {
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
			setRunning(t, c, false)
			reconcileOnce(t, r)
			if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 || getPod(t, c) == nil || runningReason(t, c) != "SuspendPending" {
				t.Fatalf("quiesce calls = %d, Running reason = %s, want 0 and SuspendPending with the Pod kept", calls, runningReason(t, c))
			}
			if got := getReadyCondition(t, c); got.Status != metav1.ConditionFalse || got.Reason != "SuspendPending" {
				t.Errorf("Ready = %s/%s, want False/SuspendPending", got.Status, got.Reason)
			}
			quiescer := r.Quiescer.(*fakeQuiescer)
			quiescer.before = func() {
				persisted := getSandbox(t, c)
				if persisted.Status.OperatingMode != sandboxapi.OperatingModeSuspended || persisted.Status.StopStage != sandboxapi.StopStageQuiescing {
					t.Fatalf("Quiesce saw status %s/%s, want Suspended/Quiescing", persisted.Status.OperatingMode, persisted.Status.StopStage)
				}
				if attempt := persisted.Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" {
					t.Fatalf("Quiesce ran without a persisted attempt for uid-pod: %v", attempt)
				}
			}
			publishBootstrap(t, r, tc.state)
			reconcileOnce(t, r)
			if getSandbox(t, c).Status.StopStage != sandboxapi.StopStageQuiescing {
				t.Errorf("stopStage = %q once the bootstrap %s, want Quiescing", getSandbox(t, c).Status.StopStage, tc.name)
			}
		})
	}
}

func TestSuspensionWaitsForARunningSetup(t *testing.T) {
	r, c := runningWithRuntime(t)
	updateRuntimeFacts(t, r, func(facts *EnvironmentRuntimeFacts) {
		facts.SetupsRunning = true
	})
	setRunning(t, c, false)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 || runningReason(t, c) != "SuspendPending" {
		t.Fatalf("quiesce calls = %d, Running reason = %s, want 0 and SuspendPending", calls, runningReason(t, c))
	}
	updateRuntimeFacts(t, r, func(facts *EnvironmentRuntimeFacts) {
		facts.SetupsRunning = false
	})
	reconcileOnce(t, r)
	if getSandbox(t, c).Status.StopStage != sandboxapi.StopStageQuiescing {
		t.Errorf("stopStage = %q once the setup ended, want Quiescing", getSandbox(t, c).Status.StopStage)
	}
}

func TestDeletionDoesNotWaitForARunningBootstrap(t *testing.T) {
	r, c := runningWithRuntime(t)
	publishBootstrap(t, r, BootstrapRunning)
	deleteSandbox(t, c)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls == 0 {
		t.Error("a delete waited for the bootstrap instead of quiescing")
	}
}

func TestAQuiescedStageSealsTheSandboxWithoutAskingRuntime(t *testing.T) {
	r, c := runningWithRuntime(t)
	publishQuiesceStage(t, r, QuiesceQuiesced)
	setRunning(t, c, false)
	reconcileOnce(t, r)
	if sealed := getSandbox(t, c).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
		t.Fatalf("sealed incarnation = %v, want uid-pod", sealed)
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Errorf("asked an Environment Runtime that reported itself quiesced %d times", calls)
	}
}

func TestStaleQuiescedRuntimeSnapshotDoesNotCompleteSeal(t *testing.T) {
	r, c := runningWithRuntime(t)
	publishQuiesceStage(t, r, QuiesceQuiesced)
	r.Now = func() time.Time { return testNow.Add(runtimeStateTimeout + time.Second) }
	r.Quiescer.(*fakeQuiescer).result = QuiesceResult{Quiescing: true}
	setRunning(t, c, false)
	reconcileOnce(t, r)
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 1 {
		t.Fatalf("stale Quiesced state made %d Quiesce calls, want one fresh attempt", calls)
	}
	sandbox := getSandbox(t, c)
	if sandbox.Status.QuiescedIncarnation != nil || getPod(t, c) == nil || sandbox.Status.StopStage != sandboxapi.StopStageQuiescing ||
		meta.IsStatusConditionTrue(sandbox.Status.Conditions, sandboxapi.ConditionQuiesced) {
		t.Fatalf("stale Quiesced snapshot completed the seal: sealed=%v, stopStage=%q, ConditionQuiesced=%v, Pod present=%v",
			sandbox.Status.QuiescedIncarnation, sandbox.Status.StopStage,
			meta.IsStatusConditionTrue(sandbox.Status.Conditions, sandboxapi.ConditionQuiesced), getPod(t, c) != nil)
	}
}

func TestAQuiescingRuntimeIsAskedAgainOnlyAtTheDeadline(t *testing.T) {
	r, c := runningWithRuntime(t)
	now := testNow
	r.Now = func() time.Time { return now }
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}
	setRunning(t, c, false)
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatalf("asked %d times before the Environment Runtime reported a stage, want 1", quiescer.calls)
	}
	if attempt := getSandbox(t, c).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" || !attempt.AttemptedAt.Time.Equal(now) {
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

func TestFailedQuiesceWaitsAcrossNoStageEventsAndControllerRestart(t *testing.T) {
	r, c := runningWithRuntime(t)
	now := testNow
	r.Now = func() time.Time { return now }
	oldTransition := metav1.NewTime(now.Add(-5 * quiesceDeadline))
	sandbox := getSandbox(t, c)
	running := meta.FindStatusCondition(sandbox.Status.Conditions, sandboxapi.ConditionRunning)
	if running == nil || running.Status != metav1.ConditionFalse {
		t.Fatalf("Running before quiesce = %v, want an existing False condition", running)
	}
	running.LastTransitionTime = oldTransition
	if err := c.Status().Update(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
	if got := meta.FindStatusCondition(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionRunning).LastTransitionTime; !got.Equal(&oldTransition) {
		t.Fatalf("test setup kept LastTransitionTime %s, want %s", got, oldTransition)
	}
	setRunning(t, c, false)

	first := r.Quiescer.(*fakeQuiescer)
	first.err = errors.New("ingress unavailable")
	first.before = func() {
		attempt := getSandbox(t, c).Status.QuiesceAttempt
		if attempt == nil || attempt.RunnerPodUID != "uid-pod" || !attempt.AttemptedAt.Time.Equal(now) {
			t.Fatalf("Quiesce ran before its attempt was persisted: %v", attempt)
		}
	}
	result, err := r.Reconcile(context.Background(), request)
	if err != nil || first.calls != 1 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("the unavailable ingress gets one bounded attempt: calls=%d, %v, %v", first.calls, result, err)
	}
	if got := meta.FindStatusCondition(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionRunning).LastTransitionTime; !got.Equal(&oldTransition) {
		t.Fatalf("a False-to-False reason change reset Running.LastTransitionTime: got %s, want %s", got, oldTransition)
	}

	// A controller restart and the status event from the attempt write both see the persisted deadline.
	afterRestart := &fakeQuiescer{result: QuiesceResult{Quiescing: true}}
	restarted := &Reconciler{
		Claims: sandboxclaims.Disabled(),
		Client: c, Objects: c, KubeVirt: true, Quiescer: afterRestart,
		States:      NewRuntimeStates(nil, func() time.Time { return now }),
		Credentials: r.Credentials, Identities: r.Identities, Now: func() time.Time { return now },
	}
	// A resume followed by another suspend continues this same Environment Runtime's quiesce operation; it does not
	// make a new request intent that reopens the per-incarnation retry budget.
	setRunning(t, c, true)
	result, err = restarted.Reconcile(context.Background(), request)
	if err != nil || afterRestart.calls != 0 || result.RequeueAfter != quiesceDeadline {
		t.Fatalf("resume bypassed the Environment Runtime's saved deadline: calls=%d, %v, %v", afterRestart.calls, result, err)
	}
	setRunning(t, c, false)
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
	if attempt := getSandbox(t, c).Status.QuiesceAttempt; attempt != nil {
		t.Fatalf("completed quiesce retained retry state: %v", attempt)
	}
	if sealed := getSandbox(t, c).Status.QuiescedIncarnation; sealed == nil || *sealed != "uid-pod" {
		t.Fatalf("sealed incarnation = %v, want uid-pod", sealed)
	}
	reconcileOnce(t, restarted)
	if getPod(t, c) != nil {
		t.Fatal("the suspended Pod was removed before its Environment Runtime reported quiesced")
	}
}

func TestFailedQuiesceAttemptStatusWriteDoesNotCallRuntime(t *testing.T) {
	r, c := runningWithRuntime(t)
	setRunning(t, c, false)
	conflict := apierrors.NewConflict(runtimeschema.GroupResource{Group: "agentplane.allegedly.works", Resource: "sandboxes"}, sandboxName, errors.New("stale resource version"))
	r.Client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		SubResourceUpdate: func(ctx context.Context, c client.Client, name string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
			if sandbox, ok := obj.(*sandboxapi.Sandbox); ok && sandbox.Status.QuiesceAttempt != nil {
				return conflict
			}
			return c.SubResource(name).Update(ctx, obj, opts...)
		},
	})

	_, err := r.Reconcile(context.Background(), request)
	if !apierrors.IsConflict(err) {
		t.Fatalf("attempt status write error = %v, want conflict", err)
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Fatalf("called the Environment Runtime %d times without a persisted attempt", calls)
	}
	if getSandbox(t, c).Status.QuiesceAttempt != nil || getPod(t, c) == nil || getPVC(t, c) == nil {
		t.Fatal("failed status write changed retry state or released deletion-protected state")
	}
}

func TestQuiesceAttemptDoesNotThrottleANewRuntimeIncarnationDuringDeletion(t *testing.T) {
	r, c := runningWithRuntime(t)
	now := testNow
	r.Now = func() time.Time { return now }
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = errors.New("gateway unavailable")
	deleteSandbox(t, c)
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
	sandbox := getSandbox(t, c)
	sandbox.Status.RunnerCredential = &sandboxapi.RunnerCredential{Kind: sandboxapi.RunnerCredentialKindPod, PodUID: "uid-next"}
	if err := c.Status().Update(context.Background(), sandbox); err != nil {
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
	requestIssued(t, r, sandbox, requester.Pod{Name: replacement.Name, UID: replacement.UID})
	publishSnapshot(t, r, "uid-next", EnvironmentRuntimeFacts{})
	reconcileOnce(t, r)
	if quiescer.calls != 1 {
		t.Fatal("called replacement before publishing its accepted incarnation")
	}
	reconcileOnce(t, r)
	if quiescer.calls != 2 {
		t.Fatalf("new Environment Runtime was held to the old incarnation's deadline: calls=%d", quiescer.calls)
	}
	if attempt := getSandbox(t, c).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-next" {
		t.Fatalf("new Environment Runtime attempt = %v, want uid-next", attempt)
	}
	if incarnation := getSandbox(t, c).Status.Incarnation; incarnation == nil || incarnation.UID != "uid-next" {
		t.Fatalf("bound replacement Pod route = %v, want UID uid-next (Running reason = %s)", incarnation, runningReason(t, c))
	}
	if getPod(t, c) == nil || getPVC(t, c) == nil {
		t.Fatal("deletion removed state before the new Environment Runtime completed quiesce")
	}
}

func TestSuspensionOfAnUnconnectedIncarnationSealsNothing(t *testing.T) {
	r, c := runningWithRuntime(t)
	pod := getPod(t, c)
	pod.UID = "uid-later-pod"
	if err := c.Update(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	setRunning(t, c, false)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("the Pod was held for a seal it had none to make")
	}
	if calls := r.Quiescer.(*fakeQuiescer).calls; calls != 0 {
		t.Errorf("sealed %d times for an incarnation whose Environment Runtime never connected", calls)
	}
}

func TestResumingASealedIncarnationReplacesIt(t *testing.T) {
	r, c := runningWithRuntime(t)
	setRunning(t, c, false)
	reconcileOnce(t, r)
	setRunning(t, c, true)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("a resumed Sandbox kept the Pod whose Environment Runtime sealed its Sessions")
	}
}

func TestResumingWhileTheRuntimeQuiescesFinishesTheQuiesceFirst(t *testing.T) {
	r, c := runningWithRuntime(t)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}
	setRunning(t, c, false)
	reconcileOnce(t, r)
	setRunning(t, c, true)
	reconcileOnce(t, r)
	if meta.IsStatusConditionTrue(getSandbox(t, c).Status.Conditions, sandboxapi.ConditionReady) {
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
	r, c := runningWithRuntime(t)
	// The Running condition's transition time comes from the wall clock.
	r.Now = time.Now
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.result = QuiesceResult{Quiescing: true}
	setRunning(t, c, false)
	reconcileOnce(t, r)
	if sealed := getSandbox(t, c).Status.QuiescedIncarnation; sealed != nil || getPod(t, c) == nil {
		t.Fatal("a quiesce that is still draining was recorded as final and the Pod removed")
	}
}

func TestDeletingASuspendedSealedSandboxAsksNoRuntime(t *testing.T) {
	r, c := runningWithRuntime(t)
	setRunning(t, c, false)
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	calls := r.Quiescer.(*fakeQuiescer).calls
	deleteSandbox(t, c)
	reconcileOnce(t, r)
	if got := r.Quiescer.(*fakeQuiescer).calls; got != calls || getPod(t, c) != nil {
		t.Fatalf("seals %d -> %d, Pod present %v: the sealed Environment Runtime is not asked again nor run once more", calls, got, getPod(t, c) != nil)
	}
}

func TestAnIdleSuspendedSandboxStopsUntilItsWakeGenerationIsBumped(t *testing.T) {
	r, c := newReconciler(t, true, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	if got := getSandbox(t, c).Status.OperatingMode; got != sandboxapi.OperatingModeRunning {
		t.Fatalf("operating mode = %s, want Running", got)
	}
	suspended := getSandbox(t, c)
	idle, generation := sandboxapi.SuspendedByIdle, suspended.Spec.WakeGeneration
	suspended.Status.SuspendedBy, suspended.Status.SuspendedAtWakeGeneration = &idle, &generation
	if err := c.Status().Update(context.Background(), suspended); err != nil {
		t.Fatal(err)
	}
	quiesceSessions(t, r)
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("an idle-suspended Sandbox kept its Pod")
	}
	if got := getSandbox(t, c).Status.OperatingMode; got != sandboxapi.OperatingModeSuspended {
		t.Errorf("operating mode = %s, want Suspended", got)
	}
	woken := getSandbox(t, c)
	woken.Spec.WakeGeneration++
	if err := c.Update(context.Background(), woken); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a bumped wake generation did not start the Sandbox")
	}
	if got := getSandbox(t, c).Status.OperatingMode; got != sandboxapi.OperatingModeRunning {
		t.Errorf("operating mode = %s, want Running", got)
	}
}

func TestAStoppedSandboxIsSuspended(t *testing.T) {
	r, c := newReconciler(t, false, testTemplate("test-image:v1"))
	reconcileOnce(t, r)
	suspended := getSandbox(t, c)
	if suspended.Status.OperatingMode != sandboxapi.OperatingModeSuspended || suspended.Status.SuspendedBy == nil || *suspended.Status.SuspendedBy != sandboxapi.SuspendedByRequested {
		t.Errorf("operating mode = %s, suspendedBy = %v, want Suspended by Requested", suspended.Status.OperatingMode, suspended.Status.SuspendedBy)
	}
}

func TestControllerTakeoverConservativelySealsAcceptedIncarnation(t *testing.T) {
	r, c := runningWithRuntime(t)
	quiescer := r.Quiescer.(*fakeQuiescer)
	quiescer.err = errors.New("Environment Runtime unavailable after controller takeover")
	restarted := &Reconciler{
		Claims: sandboxclaims.Disabled(),
		Client: c, Objects: c, KubeVirt: true, Quiescer: quiescer,
		States:      NewRuntimeStates(nil, func() time.Time { return testNow }),
		Credentials: r.Credentials, Identities: r.Identities, Now: func() time.Time { return testNow },
	}
	setRunning(t, c, false)
	reconcileOnce(t, restarted)
	if quiescer.calls != 1 || getPod(t, c) == nil {
		t.Fatalf("takeover with no local snapshot made %d quiesce calls and left Pod present=%v; want one conservative attempt", quiescer.calls, getPod(t, c) != nil)
	}
	if attempt := getSandbox(t, c).Status.QuiesceAttempt; attempt == nil || attempt.RunnerPodUID != "uid-pod" {
		t.Fatalf("takeover attempt = %v, want accepted incarnation uid-pod", attempt)
	}
}
