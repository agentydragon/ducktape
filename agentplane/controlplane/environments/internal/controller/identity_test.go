package sandboxcontroller

import (
	"context"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/runtimecredentials"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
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

// identitiesOf is keyed by a test Reconciler's Rows, which a Reconciler standing for a controller restart shares.
var identitiesOf sync.Map // *recordstore.Store -> reconcilerIdentities

func registerIdentities(t *testing.T, r *Reconciler, policy *policyservicetesting.Fixture, identity auth.Identity) {
	t.Helper()
	identitiesOf.Store(r.Rows, reconcilerIdentities{policy: policy, identity: identity})
	t.Cleanup(func() { identitiesOf.Delete(r.Rows) })
}

func identitiesFor(t *testing.T, r *Reconciler) reconcilerIdentities {
	t.Helper()
	found, ok := identitiesOf.Load(r.Rows)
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
	r, c := newReconciler(t, true, testTemplate("test-image:v1"), objects...)
	if identity != "" && identity != defaultTestIdentity {
		recordLegacySpec(t, r, func(spec *sandboxapi.SandboxSpec) {
			spec.Identity = &sandboxapi.IdentityRef{Name: identity}
		})
	} else {
		changeSpec(t, r, func(spec *sandboxapi.SandboxSpec) {
			spec.Identity = nil
			if identity == defaultTestIdentity {
				spec.Identity = &sandboxapi.IdentityRef{Name: identity, UID: defaultIdentityOf(t, r).UID}
			}
		})
	}
	return r, c
}

func setIdentity(t *testing.T, r *Reconciler, name string) {
	t.Helper()
	identity, found, err := r.Identities.Snapshot().Lookup(name)
	if err != nil || !found {
		t.Fatalf("lookup Identity %s: found %v, err %v", name, found, err)
	}
	changeSpec(t, r, func(spec *sandboxapi.SandboxSpec) {
		spec.Identity = &sandboxapi.IdentityRef{Name: identity.Name, UID: identity.UID}
	})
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

func recordSubject(t *testing.T, r *Reconciler) workloadapi.Subject {
	t.Helper()
	return readRecord(t, r, getSandbox(t, r)).Spec.Subject
}

// registerAs registers the Sandbox's workload as acting as identity, bound to binding, as an earlier start under that
// Identity left it.
func registerAs(t *testing.T, r *Reconciler, sandbox *sandboxapi.Sandbox, identity auth.Identity, binding requester.Binding) {
	t.Helper()
	if _, err := r.Credentials.Ensure(t.Context(), requester.Request{
		Owner:   runtimecredentials.Owner(sandbox),
		Subject: requester.Identity{Name: identity.Name, UID: types.UID(identity.UID)},
		Binding: binding,
	}); err != nil {
		t.Fatal(err)
	}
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
			if registered(t, r, sandboxKey) {
				t.Error("a registration exists while nothing may start")
			}
			sandbox := getSandbox(t, r)
			if reason := runningReason(t, r); reason != "IdentityMissing" {
				t.Errorf("Running reason = %s, want IdentityMissing", reason)
			}
			// Nothing runs, which is what admission reads to let the Sandbox be bound.
			if sandbox.Status.StopStage != observedstate.StopStageStopped {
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
	setIdentity(t, r, "test-agent")
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatalf("no Pod: %s", runningReason(t, r))
	}
	if pod.Spec.ServiceAccountName != "default" || pod.Spec.AutomountServiceAccountToken == nil || *pod.Spec.AutomountServiceAccountToken {
		t.Errorf("Pod runs as %q with automount %v, want the default account with no token mounted",
			pod.Spec.ServiceAccountName, pod.Spec.AutomountServiceAccountToken)
	}
	assertNoAccountOrBinding(t, c)
	want := workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: "test-agent", UID: types.UID(defaultIdentityOf(t, r).UID)}}
	if subject := recordSubject(t, r); !equality.Semantic.DeepEqual(subject, want) {
		t.Errorf("WorkloadCredential subject = %+v, want %+v", subject, want)
	}
}

func TestSandboxRevokesACredentialOfAnotherIdentityBeforeStart(t *testing.T) {
	r, _ := newIdentityReconciler(t, "test-agent")
	registerAs(t, r, getSandbox(t, r), policyOf(t, r).CreateIdentityAndWait(t, "other-agent"), nil)

	requests, err := r.runtimeCredentialRequests(context.Background(), getSandbox(t, r))
	if err != nil {
		t.Fatal(err)
	}
	_, blocked, err := requests.RequestStart(context.Background(), getSandbox(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if blocked == nil || blocked.Reason != "IdentityChanged" {
		t.Fatalf("RequestStart blocked = %v, want IdentityChanged", blocked)
	}
	if registered(t, r, sandboxKey) {
		t.Error("the other Identity's registration was not revoked before the Identity is requested")
	}
}

func TestRunningSandboxReplacesACredentialOfAnotherIdentityWithoutRetargeting(t *testing.T) {
	r, _ := newIdentityReconciler(t, "test-agent")
	sandbox := getSandbox(t, r)
	earlier := requester.Pod{Name: sandboxName, UID: "earlier-pod-uid"}
	registerAs(t, r, sandbox, policyOf(t, r).CreateIdentityAndWait(t, "other-agent"), earlier)
	before := readRecord(t, r, sandbox).Spec

	requests, err := r.runtimeCredentialRequests(context.Background(), sandbox)
	if err != nil {
		t.Fatal(err)
	}
	_, changed, pending, err := requests.RequestIncarnation(context.Background(), sandbox, earlier)
	if err != nil || !changed || pending != nil {
		t.Fatalf("RequestIncarnation = changed %v, pending %v, error %v; want changed with no request", changed, pending, err)
	}
	if after := readRecord(t, r, sandbox).Spec; !equality.Semantic.DeepEqual(after, before) {
		t.Errorf("the registration was retargeted in place: before %+v, after %+v", before, after)
	}
}

func TestARunningPodWithAnUnpinnedIdentityIsNotRetargetedAndCannotRestart(t *testing.T) {
	r, c := newIdentityReconciler(t, "test-agent")
	identity := defaultIdentityOf(t, r)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatalf("no Pod: %s", runningReason(t, r))
	}
	// A missing pin does not recover identity from the current name or this Sandbox's registration.
	recordLegacySpec(t, r, func(spec *sandboxapi.SandboxSpec) { spec.Identity.UID = "" })
	reconcileOnce(t, r)
	if ref := getSandbox(t, r).Spec.Identity; ref == nil || ref.UID != "" {
		t.Fatalf("the controller recovered a missing binding: %+v", ref)
	}
	if current := getPod(t, c); current == nil || current.UID != pod.UID {
		t.Fatal("a missing pin replaced a running Pod")
	}

	deleteIdentity(t, r, identity)
	policyOf(t, r).CreateIdentityAndWait(t, identity.Name)
	reconcileOnce(t, r)
	if current := getPod(t, c); current == nil || current.UID != pod.UID {
		t.Fatalf("Pod = %v, want the running incarnation kept despite same-name replacement", current)
	}
	if subject := recordSubject(t, r); subject.Identity == nil || subject.Identity.UID != types.UID(identity.UID) {
		t.Errorf("WorkloadCredential subject = %+v, want the incarnation's own", subject)
	}

	if err := c.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if replacement := getPod(t, c); replacement != nil {
		t.Errorf("Pod %s replaced the ended one with no live identity", replacement.Name)
	}
	if reason := runningReason(t, r); reason != "IdentityMissing" {
		t.Errorf("Running reason = %s, want IdentityMissing", reason)
	}
}

func TestAPodActingAsAnIdentityItsSandboxNoLongerNamesIsReplaced(t *testing.T) {
	r, c := newIdentityReconciler(t, "test-agent")
	other := policyOf(t, r).CreateIdentityAndWait(t, "other-agent")
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatalf("no Pod: %s", runningReason(t, r))
	}

	// Admission refuses this while the Pod runs; a status report lagging a start can still let it in.
	setIdentity(t, r, "other-agent")
	reconcileOnce(t, r)
	if current := getPod(t, c); current != nil && current.UID == pod.UID && current.DeletionTimestamp.IsZero() {
		t.Fatal("the Pod acting as the earlier identity was kept")
	}
	reconcileOnce(t, r)
	reconcileOnce(t, r)
	if replacement := getPod(t, c); replacement == nil {
		t.Fatalf("no replacement Pod: %s", runningReason(t, r))
	}
	if subject := recordSubject(t, r); subject.Identity == nil || subject.Identity.UID != types.UID(other.UID) {
		t.Errorf("WorkloadCredential subject = %+v, want the newly named identity", subject)
	}
}
