package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	claimstesting "github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const claimedEnvironmentKey = namespace + "/" + environmentName + "/" + environmentUID

// newClaimingReconciler is a reconciler over a running Environment naming the fixture's default Identity, whose claims go
// to a fake PolicyService. The Identity is live in the fake unless unknownToPolicyService.
func newClaimingReconciler(t *testing.T, unknownToPolicyService bool, objects ...client.Object) (*Reconciler, client.WithWatch, *claimstesting.Fake, auth.Identity) {
	t.Helper()
	r, c := newIdentityReconciler(t, defaultTestIdentity, objects...)
	identity := defaultIdentityOf(t, r)
	fake := claimstesting.New()
	if !unknownToPolicyService {
		fake.AddIdentity(identity)
	}
	owner, err := environmentclaims.New(fake, 5*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	r.Claims = owner
	return r, c, fake, identity
}

func TestAReconciledEnvironmentClaimsItsIdentityBeforeStartingAndReleasesItWhenGone(t *testing.T) {
	t.Parallel()
	r, c, fake, identity := newClaimingReconciler(t, false)
	reconcileOnce(t, r)
	want := []identityclaims.Claim{{Identity: identity, Key: claimedEnvironmentKey}}
	if got := fake.Claims(); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("claims after the first reconcile = %+v, want %+v", got, want)
	}
	if getPod(t, c) == nil {
		t.Fatal("the claimed Environment did not start")
	}
	// Deleting the Identity is refused while the Environment names it, which is the point of the claim.
	if err := fake.DeleteIdentity(identity); err == nil {
		t.Fatal("the claimed Identity was deletable")
	}

	deleteEnvironment(t, r)
	for range 10 {
		if _, err := r.Reconcile(context.Background(), request); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Rows.Get(context.Background(), environmentKey); errors.Is(err, recordstore.ErrNotFound) {
			break
		}
		if len(fake.Claims()) != 1 {
			t.Fatal("the claim went before the Environment did")
		}
	}
	if _, err := r.Reconcile(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("claims after the Environment is gone = %+v, want none", got)
	}
	if err := fake.DeleteIdentity(identity); err != nil {
		t.Fatalf("the Identity stayed claimed after its Environment was gone: %v", err)
	}
}

func TestChangingTheIdentityMovesTheClaim(t *testing.T) {
	t.Parallel()
	r, _, fake, _ := newClaimingReconciler(t, false)
	second := policyOf(t, r).CreateIdentityAndWait(t, "second-agent")
	fake.AddIdentity(second)
	setRunning(t, r, false)
	reconcileOnce(t, r)
	setIdentity(t, r, "second-agent")
	reconcileOnce(t, r)
	got := fake.Claims()
	if len(got) != 1 || got[0].Identity != second || got[0].Key != claimedEnvironmentKey {
		t.Fatalf("claims after rebind = %+v, want only the second Identity", got)
	}

	changeSpec(t, r, func(spec *environmentapi.EnvironmentSpec) { spec.Identity = nil })
	reconcileOnce(t, r)
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("claims after the Environment names no Identity = %+v, want none", got)
	}
}

func TestAUnavailablePolicyServiceStartsNothingNewButStopsNothingRunning(t *testing.T) {
	t.Parallel()
	r, c, fake, _ := newClaimingReconciler(t, false)
	fake.SetUnavailable(true)
	reconcileOnce(t, r)
	if reason := runningReason(t, r); reason != reasonIdentityClaimUnavailable {
		t.Fatalf("Running reason = %q, want %q", reason, reasonIdentityClaimUnavailable)
	}
	if getPod(t, c) != nil {
		t.Fatal("an Environment without its claim started")
	}

	fake.SetUnavailable(false)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("the Environment did not start once the claim was made")
	}
	// The workload is running and held; PolicyService going away again changes nothing for it, and the claim is not
	// asked for again.
	fake.SetUnavailable(true)
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("a running Environment was stopped because PolicyService was unavailable")
	}
}

func TestAnEnvironmentNamingAnIdentityWithoutALiveIncarnationMakesNoClaim(t *testing.T) {
	t.Parallel()
	// PolicyService does not know the incarnation the view shows: the claim is refused as gone.
	r, c, fake, _ := newClaimingReconciler(t, true)
	reconcileOnce(t, r)
	if reason := runningReason(t, r); reason != "IdentityMissing" {
		t.Fatalf("Running reason = %q, want IdentityMissing", reason)
	}
	if getPod(t, c) != nil || len(fake.Claims()) != 0 {
		t.Fatal("an Environment on a dead Identity started or claimed it")
	}
}

func TestSyncDropsAClaimWhoseEnvironmentWasNeverCommittedAndRestoresALostOne(t *testing.T) {
	t.Parallel()
	r, c, fake, identity := newClaimingReconciler(t, false)
	// A crash between a register and the write of the object naming it leaves a claim no Environment backs.
	if err := fake.Register(context.Background(), identity, namespace+"/never-created/uid-never"); err != nil {
		t.Fatal(err)
	}
	// A claim another replica's sync swept (or a restart lost) is missing for an Environment that exists.
	if err := r.Claims.Sync(context.Background(), r.listBindings); err != nil {
		t.Fatal(err)
	}
	got := fake.Claims()
	if len(got) != 1 || got[0].Key != claimedEnvironmentKey {
		t.Fatalf("claims after sync = %+v, want only the existing Environment's", got)
	}
	// The process now remembers it holds it, so the reconcile asks for nothing more and the Environment starts.
	reconcileOnce(t, r)
	if getPod(t, c) == nil {
		t.Fatal("the Environment did not start")
	}
}

func TestNameOnlyEnvironmentDoesNotRecoverItsExistingClaim(t *testing.T) {
	t.Parallel()
	r, c, claims, identity := newClaimingReconciler(t, false)
	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) {
		spec.Running = false
		spec.Identity.UID = ""
	})
	if err := claims.Register(t.Context(), identity, claimedEnvironmentKey); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if ref := getEnvironment(t, r).Spec.Identity; ref == nil || ref.UID != "" {
		t.Fatalf("controller recovered a name-only binding: %+v", ref)
	}
	if getPod(t, c) != nil || runningReason(t, r) != "Stopped" {
		t.Fatalf("stopped Environment: Pod=%v reason=%s", getPod(t, c), runningReason(t, r))
	}
	// Model a start already requested by an old writer while the original claim still exists.
	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) { spec.Running = true })
	reconcileOnce(t, r)
	if getPod(t, c) != nil || runningReason(t, r) != "IdentityMissing" {
		t.Fatalf("name-only Environment: Pod=%v reason=%s", getPod(t, c), runningReason(t, r))
	}
	// Claim sync considers only exact stored pins and releases the unresolvable old claim.
	if err := r.Claims.Sync(t.Context(), r.listBindings); err != nil {
		t.Fatal(err)
	}
	if got := claims.Claims(); len(got) != 0 {
		t.Fatalf("name-only Environment kept claims: %v", got)
	}
}

func TestNameOnlyEnvironmentWithoutAClaimDoesNotAcquireTheLiveName(t *testing.T) {
	t.Parallel()
	r, c, claims, _ := newClaimingReconciler(t, false)
	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) { spec.Identity.UID = "" })
	if err := r.Claims.Sync(t.Context(), r.listBindings); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if getPod(t, c) != nil || len(claims.Claims()) != 0 || getEnvironment(t, r).Spec.Identity.UID != "" {
		t.Fatal("the name-only binding acquired an Identity without evidence")
	}
}

func TestSyncClaimsOnlyTheEnvironmentsInTheControllersNamespace(t *testing.T) {
	t.Parallel()
	// The controller's Role is namespaced: an Environment elsewhere is not its own, even if it names the same Identity.
	r, _, fake, _ := newClaimingReconciler(t, false)
	recordLegacyEnvironment(t, r, &environmentapi.Environment{
		Namespace: "test-other-environments", Name: environmentName,
		Spec: environmentapi.EnvironmentSpec{Template: templateName, Identity: &environmentapi.IdentityRef{Name: defaultTestIdentity}},
	})
	if err := r.Claims.Sync(context.Background(), r.listBindings); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 1 || got[0].Key != claimedEnvironmentKey {
		t.Fatalf("claims after sync = %+v, want only %s", got, claimedEnvironmentKey)
	}
}

func TestAFailedSyncChangesNoClaim(t *testing.T) {
	t.Parallel()
	r, _, fake, identity := newClaimingReconciler(t, false)
	if err := fake.Register(context.Background(), identity, claimedEnvironmentKey); err != nil {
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
