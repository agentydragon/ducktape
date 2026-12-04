package sandboxcontroller

import (
	"context"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	claimstesting "github.com/agentydragon/ducktape/agentplane/policy/identityclaims/testing"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const claimedSandboxKey = namespace + "/" + sandboxName + "/uid-sandbox"

// newClaimingReconciler is a reconciler over a running Sandbox naming the fixture's default Identity, whose claims go
// to a fake PolicyService. The Identity is live in the fake unless unknownToPolicyService.
func newClaimingReconciler(t *testing.T, unknownToPolicyService bool, objects ...client.Object) (*Reconciler, client.WithWatch, *claimstesting.Fake, auth.Identity) {
	t.Helper()
	r, c := newIdentityReconciler(t, defaultTestIdentity, objects...)
	r.Namespace = namespace
	identity := defaultIdentityOf(t, r)
	fake := claimstesting.New()
	if !unknownToPolicyService {
		fake.AddIdentity(identity)
	}
	owner, err := sandboxclaims.New(fake, 5*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r.Claims = owner
	return r, c, fake, identity
}

func TestAReconciledSandboxClaimsItsIdentityBeforeStartingAndReleasesItWhenGone(t *testing.T) {
	r, c, fake, identity := newClaimingReconciler(t, false)
	reconcileOnce(t, r)
	want := []identityclaims.Claim{{Identity: identity, Key: claimedSandboxKey}}
	if got := fake.Claims(); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("claims after the first reconcile = %+v, want %+v", got, want)
	}
	if getPod(t, c) == nil {
		t.Fatal("the claimed Sandbox did not start")
	}
	// Deleting the Identity is refused while the Sandbox names it, which is the point of the claim.
	if err := fake.DeleteIdentity(identity); err == nil {
		t.Fatal("the claimed Identity was deletable")
	}

	if err := c.Delete(context.Background(), getSandbox(t, c)); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if _, err := r.Reconcile(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		if getOrNil[sandboxapi.Sandbox](t, c, sandboxKey) == nil {
			break
		}
		if len(fake.Claims()) != 1 {
			t.Fatal("the claim went before the Sandbox did")
		}
	}
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("claims after the Sandbox is gone = %+v, want none", got)
	}
	if err := fake.DeleteIdentity(identity); err != nil {
		t.Fatalf("the Identity stayed claimed after its Sandbox was gone: %v", err)
	}
}

func TestChangingTheIdentityMovesTheClaim(t *testing.T) {
	r, c, fake, _ := newClaimingReconciler(t, false)
	second := policyOf(t, r).CreateIdentityAndWait(t, "second-agent")
	fake.AddIdentity(second)
	setRunning(t, c, false)
	reconcileOnce(t, r)
	setIdentity(t, c, "second-agent")
	reconcileOnce(t, r)
	got := fake.Claims()
	if len(got) != 1 || got[0].Identity != second || got[0].Key != claimedSandboxKey {
		t.Fatalf("claims after rebind = %+v, want only the second Identity", got)
	}

	sandbox := getSandbox(t, c)
	sandbox.Spec.Identity = nil
	if err := c.Update(context.Background(), sandbox); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("claims after the Sandbox names no Identity = %+v, want none", got)
	}
}

func TestAUnavailablePolicyServiceStartsNothingNewButStopsNothingRunning(t *testing.T) {
	r, c, fake, _ := newClaimingReconciler(t, false)
	fake.SetUnavailable(true)
	reconcileOnce(t, r)
	if reason := runningReason(t, c); reason != reasonIdentityClaimUnavailable {
		t.Fatalf("Running reason = %q, want %q", reason, reasonIdentityClaimUnavailable)
	}
	if getPod(t, c) != nil {
		t.Fatal("a Sandbox without its claim started")
	}

	fake.SetUnavailable(false)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("the Sandbox did not start once the claim was made")
	}
	// The workload is running and held; PolicyService going away again changes nothing for it, and the claim is not
	// asked for again.
	fake.SetUnavailable(true)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a running Sandbox was stopped because PolicyService was unavailable")
	}
}

func TestASandboxNamingAnIdentityWithoutALiveIncarnationMakesNoClaim(t *testing.T) {
	// PolicyService does not know the incarnation the view shows: the claim is refused as gone.
	r, c, fake, _ := newClaimingReconciler(t, true)
	reconcileOnce(t, r)
	if reason := runningReason(t, c); reason != "IdentityMissing" {
		t.Fatalf("Running reason = %q, want IdentityMissing", reason)
	}
	if getPod(t, c) != nil || len(fake.Claims()) != 0 {
		t.Fatal("a Sandbox on a dead Identity started or claimed it")
	}
}

func TestSyncDropsAClaimWhoseSandboxWasNeverCommittedAndRestoresALostOne(t *testing.T) {
	r, c, fake, identity := newClaimingReconciler(t, false)
	// A crash between a register and the write of the object naming it leaves a claim no Sandbox backs.
	if err := fake.Register(context.Background(), identity, namespace+"/never-created/uid-never"); err != nil {
		t.Fatal(err)
	}
	// A claim another replica's sync swept (or a restart lost) is missing for a Sandbox that exists.
	if err := r.Claims.Sync(context.Background(), r.listBindings); err != nil {
		t.Fatal(err)
	}
	got := fake.Claims()
	if len(got) != 1 || got[0].Key != claimedSandboxKey {
		t.Fatalf("claims after sync = %+v, want only the existing Sandbox's", got)
	}
	// The process now remembers it holds it, so the reconcile asks for nothing more and the Sandbox starts.
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("the Sandbox did not start")
	}
}

func TestSyncClaimsOnlyTheSandboxesInTheControllersNamespace(t *testing.T) {
	// The controller's Role is namespaced: a Sandbox elsewhere is not its own, even if it names the same Identity.
	elsewhere := &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: "test-other-sandboxes", Name: sandboxName, UID: "uid-elsewhere"},
		Spec:       sandboxapi.SandboxSpec{Template: templateName, Identity: &sandboxapi.IdentityRef{Name: defaultTestIdentity}},
	}
	r, _, fake, _ := newClaimingReconciler(t, false, elsewhere)
	if err := r.Claims.Sync(context.Background(), r.listBindings); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 1 || got[0].Key != claimedSandboxKey {
		t.Fatalf("claims after sync = %+v, want only %s", got, claimedSandboxKey)
	}
}

func TestAFailedSyncChangesNoClaim(t *testing.T) {
	r, _, fake, identity := newClaimingReconciler(t, false)
	if err := fake.Register(context.Background(), identity, claimedSandboxKey); err != nil {
		t.Fatal(err)
	}
	fake.SetUnavailable(true)
	if err := r.Claims.Sync(context.Background(), r.listBindings); err == nil {
		t.Fatal("a sync against an unavailable PolicyService succeeded")
	}
	fake.SetUnavailable(false)
	if got := fake.Claims(); len(got) != 1 {
		t.Fatalf("a failed sync changed the claims: %+v", got)
	}
}
