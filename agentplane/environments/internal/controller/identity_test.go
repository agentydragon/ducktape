package sandboxcontroller

import (
	"context"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
)

// reconcilerIdentities is the PolicyService a test Reconciler's Identity view reads, and the Identity its Sandbox acts
// as (defaultTestIdentity, whose UID PolicyService assigned).
type reconcilerIdentities struct {
	policy   *policyservicetesting.Fixture
	identity auth.Identity
}

var identitiesOf sync.Map // *Reconciler -> reconcilerIdentities

func registerIdentities(t *testing.T, r *Reconciler, policy *policyservicetesting.Fixture, identity auth.Identity) {
	t.Helper()
	identitiesOf.Store(r, reconcilerIdentities{policy: policy, identity: identity})
	t.Cleanup(func() { identitiesOf.Delete(r) })
}

func identitiesFor(t *testing.T, r *Reconciler) reconcilerIdentities {
	t.Helper()
	found, ok := identitiesOf.Load(r)
	if !ok {
		t.Fatal("reconciler was not built by newReconciler or newCredentialReconciler")
	}
	return found.(reconcilerIdentities)
}

func policyOf(t *testing.T, r *Reconciler) *policyservicetesting.Fixture {
	t.Helper()
	return identitiesFor(t, r).policy
}

// defaultIdentityOf is the Identity r's fixture Sandbox acts as.
func defaultIdentityOf(t *testing.T, r *Reconciler) auth.Identity {
	t.Helper()
	return identitiesFor(t, r).identity
}

// newIdentityReconciler is a controller over a running Sandbox naming identity, or no identity when
// it is empty.
func newIdentityReconciler(t *testing.T, identity string, objects ...client.Object) (*Reconciler, client.WithWatch) {
	t.Helper()
	r, c := newReconciler(t, true, append(objects, testTemplate("test-image:v1"))...)
	sandbox := getSandbox(t, c)
	sandbox.Spec.Identity = nil
	if identity != "" {
		sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: identity}
	}
	if err := c.Update(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
	return r, c
}

func setIdentity(t *testing.T, c client.Client, name string) {
	t.Helper()
	sandbox := getSandbox(t, c)
	sandbox.Spec.Identity = &sandboxapi.IdentityRef{Name: name}
	if err := c.Update(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
}

// assertNoAccountOrBinding checks the Sandbox made no ServiceAccount in any namespace, the accounts
// namespace included, and no PolicyBinding of its own.
func assertNoAccountOrBinding(t *testing.T, c client.Client) {
	t.Helper()
	var accounts corev1.ServiceAccountList
	if err := c.List(context.Background(), &accounts); err != nil {
		t.Fatal(err)
	}
	if len(accounts.Items) != 0 {
		t.Errorf("ServiceAccounts = %v, want none", accounts.Items)
	}
	if binding := getOrNil[policyapi.PolicyBinding](t, c, sandboxKey); binding != nil {
		t.Errorf("PolicyBinding = %+v, want none", binding.Spec)
	}
}

func recordSubject(t *testing.T, c client.Client) workloadapi.Subject {
	t.Helper()
	return readRecord(t, c, getSandbox(t, c)).Spec.Subject
}

func TestASandboxActingAsNoLiveIdentityStartsNothingAndCreatesNothing(t *testing.T) {
	for name, identity := range map[string]string{"unbound": "", "naming a missing Identity": "missing-identity"} {
		t.Run(name, func(t *testing.T) {
			r, c := newIdentityReconciler(t, identity)
			reconcileOnce(t, r)
			if pod := getPod(t, c); pod != nil {
				t.Fatalf("Pod %s started with no live identity", pod.Name)
			}
			assertNoAccountOrBinding(t, c)
			if err := c.Get(context.Background(), sandboxKey, &workloadapi.WorkloadCredential{}); !apierrors.IsNotFound(err) {
				t.Errorf("WorkloadCredential: %v, want none while nothing may start", err)
			}
			sandbox := getSandbox(t, c)
			if reason := runningReason(t, c); reason != "IdentityMissing" {
				t.Errorf("Running reason = %s, want IdentityMissing", reason)
			}
			// Nothing runs, which is what admission reads to let the Sandbox be bound.
			if sandbox.Status.StopStage != sandboxapi.StopStageStopped {
				t.Errorf("stopStage = %q, want Stopped", sandbox.Status.StopStage)
			}
		})
	}
}

func TestASandboxActingAsALiveIdentityRunsOnTheDefaultAccountWithItsCredential(t *testing.T) {
	r, c := newIdentityReconciler(t, "")
	reconcileOnce(t, r)
	if getPod(t, c) != nil {
		t.Fatal("a Pod started before the Sandbox named its identity")
	}

	// Binding an unbound environment starts it; the Identity watch is what wakes it in a manager.
	setIdentity(t, c, "test-agent")
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatalf("no Pod: %s", runningReason(t, c))
	}
	if pod.Spec.ServiceAccountName != "default" || pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Errorf("Pod runs as %q with automount %v, want the default account with no token mounted",
			pod.Spec.ServiceAccountName, pod.Spec.AutomountServiceAccountToken)
	}
	assertNoAccountOrBinding(t, c)
	want := workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: "test-agent", UID: types.UID(defaultIdentityOf(t, r).UID)}}
	if subject := recordSubject(t, c); !equality.Semantic.DeepEqual(subject, want) {
		t.Errorf("WorkloadCredential subject = %+v, want %+v", subject, want)
	}
}

func TestSandboxRevokesALegacyCredentialWithoutIdentityBeforeStart(t *testing.T) {
	sandbox := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace,
		Name:      sandboxName,
		UID:       "uid-sandbox",
	}}
	legacy := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      sandboxName,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(
				sandbox, sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind),
			)},
		},
		Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{}},
	}
	r, c := newIdentityReconciler(t, "test-agent", legacy)

	requests, err := r.runtimeCredentialRequests(context.Background(), getSandbox(t, c))
	if err != nil {
		t.Fatal(err)
	}
	_, blocked, err := requests.RequestStart(context.Background(), getSandbox(t, c))
	if err != nil {
		t.Fatal(err)
	}
	if blocked == nil || blocked.Reason != "IdentityChanged" {
		t.Fatalf("RequestStart blocked = %v, want IdentityChanged", blocked)
	}
	if err := c.Get(context.Background(), sandboxKey, &workloadapi.WorkloadCredential{}); !apierrors.IsNotFound(err) {
		t.Errorf("legacy WorkloadCredential = %v, want revoked before the Identity is requested", err)
	}
}

func TestRunningSandboxReplacesLegacyCredentialWithoutIdentityWithoutRetargeting(t *testing.T) {
	sandbox := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace,
		Name:      sandboxName,
		UID:       "uid-sandbox",
	}}
	legacy := &workloadapi.WorkloadCredential{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      sandboxName,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(
				sandbox, sandboxapi.GroupVersion.WithKind(sandboxapi.SandboxKind),
			)},
		},
		Spec: workloadapi.WorkloadCredentialSpec{
			Subject: workloadapi.Subject{},
			Binding: &workloadapi.Binding{PodUID: "legacy-pod-uid"},
			Pod:     &workloadapi.PodRef{Name: sandboxName, UID: "legacy-pod-uid"},
		},
	}
	r, c := newIdentityReconciler(t, "test-agent", legacy)
	sandbox = getSandbox(t, c)
	before := readRecord(t, c, sandbox).Spec

	requests, err := r.runtimeCredentialRequests(context.Background(), sandbox)
	if err != nil {
		t.Fatal(err)
	}
	_, changed, pending, err := requests.RequestIncarnation(
		context.Background(), sandbox, requester.Pod{Name: sandboxName, UID: "legacy-pod-uid"},
	)
	if err != nil || !changed || pending != nil {
		t.Fatalf("RequestIncarnation = changed %v, pending %v, error %v; want changed with no request", changed, pending, err)
	}
	if after := readRecord(t, c, sandbox).Spec; !equality.Semantic.DeepEqual(after, before) {
		t.Errorf("legacy WorkloadCredential spec changed in place: before %+v, after %+v", before, after)
	}
}

func TestARunningPodOutlivesItsDeletedIdentityButNoNextStartDoes(t *testing.T) {
	r, c := newIdentityReconciler(t, "test-agent")
	identity := defaultIdentityOf(t, r)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatalf("no Pod: %s", runningReason(t, c))
	}

	deleteIdentity(t, r, identity)
	reconcileOnce(t, r)
	if current := getPod(t, c); current == nil || current.UID != pod.UID {
		t.Fatalf("Pod = %v, want the running incarnation kept", current)
	}
	if subject := recordSubject(t, c); subject.Identity == nil || subject.Identity.UID != types.UID(identity.UID) {
		t.Errorf("WorkloadCredential subject = %+v, want the incarnation's own", subject)
	}

	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if replacement := getPod(t, c); replacement != nil {
		t.Errorf("Pod %s replaced the ended one with no live identity", replacement.Name)
	}
	if reason := runningReason(t, c); reason != "IdentityMissing" {
		t.Errorf("Running reason = %s, want IdentityMissing", reason)
	}
}

func TestAPodActingAsAnIdentityItsSandboxNoLongerNamesIsReplaced(t *testing.T) {
	r, c := newIdentityReconciler(t, "test-agent")
	other := policyOf(t, r).CreateIdentityAndWait(t, "other-agent")
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatalf("no Pod: %s", runningReason(t, c))
	}

	// Admission refuses this while the Pod runs; a status report lagging a start can still let it in.
	setIdentity(t, c, "other-agent")
	reconcileOnce(t, r)
	if current := getPod(t, c); current != nil && current.UID == pod.UID && current.DeletionTimestamp.IsZero() {
		t.Fatal("the Pod acting as the earlier identity was kept")
	}
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if replacement := getPod(t, c); replacement == nil {
		t.Fatalf("no replacement Pod: %s", runningReason(t, c))
	}
	if subject := recordSubject(t, c); subject.Identity == nil || subject.Identity.UID != types.UID(other.UID) {
		t.Errorf("WorkloadCredential subject = %+v, want the newly named identity", subject)
	}
}
