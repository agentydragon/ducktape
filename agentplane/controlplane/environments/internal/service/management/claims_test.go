package management

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	claimstesting "github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims/testing"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"k8s.io/apimachinery/pkg/types"
)

// claimingAccess is Access over Environment rows, a fake PolicyService and an Identity view in which each name in
// identityNames is live, with the UID PolicyService gave it and the fake knows.
func claimingAccess(t *testing.T, identityNames ...string) (*Access, environmentRows, *claimstesting.Fake, map[string]auth.Identity) {
	t.Helper()
	rows := newEnvironmentRows(t)
	policy := policyservicetesting.New(t, namespace, peertls.EnvironmentControllerURI)
	fake := claimstesting.New()
	identities := map[string]auth.Identity{}
	for _, name := range identityNames {
		identities[name] = policy.CreateIdentityAndWait(t, name)
		fake.AddIdentity(identities[name])
	}
	owner, err := environmentclaims.New(fake, 5*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	access, err := New(namespace, rows.records(), policy.View(), owner, Actor{ServiceSPIFFEID: "spiffe://agentplane/app"}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return access, rows, fake, identities
}

func createRequest(t *testing.T, rows environmentRows, identity auth.Identity) *environmentpb.CreateEnvironmentRequest {
	t.Helper()
	return &environmentpb.CreateEnvironmentRequest{
		Name: "claimed", Spec: recordstoretesting.NewPodSpec(t, rows.store, namespace), ActingIdentityUid: identity.UID,
	}
}

func TestConcurrentRebindDoesNotReleaseWinningClaim(t *testing.T) {
	winner, rows, fake, identities := claimingAccess(t, "former", "next")
	resource := rebindable(t, rows, identities["former"])
	desired := &identitypb.Identity{Name: "next", Uid: identities["next"].UID}
	calls := 0
	records := bindingRace{Records: rows.records(), before: func(ctx context.Context, environment *environmentapi.Environment) error {
		calls++
		if calls == 1 {
			return winner.SetIdentity(ctx, resource.Name, string(resource.UID), desired)
		}
		return nil
	}}
	owner, err := environmentclaims.New(fake, 5*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	loser, err := New(namespace, records, winner.identities, owner, winner.actor, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := loser.SetIdentity(t.Context(), resource.Name, string(resource.UID), desired); err != nil {
		t.Fatal(err)
	}
	if !rows.read(t, resource.Name).Spec.Identity.Matches("next", desired.GetUid()) {
		t.Fatal("rebind failed")
	}
	if err := fake.DeleteIdentity(identities["next"]); err == nil {
		t.Fatal("both requests succeeded but the newly bound identity was deletable")
	}
}

func TestCreateClaimsTheIdentityUnderTheNewEnvironmentKey(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "agent")
	target, err := access.Create(t.Context(), createRequest(t, rows, identities["agent"]))
	if err != nil {
		t.Fatal(err)
	}
	got := fake.Claims()
	if len(got) != 1 || got[0].Identity != identities["agent"] || got[0].Key != namespace+"/claimed/"+target.GetUid() {
		t.Fatalf("claims = %+v, want the new Environment's on the Identity", got)
	}
	if err := fake.DeleteIdentity(identities["agent"]); err == nil {
		t.Fatal("the Identity of a created Environment was deletable")
	}
	if ref := rows.read(t, "claimed").Spec.Identity; !ref.Matches("agent", identities["agent"].UID) {
		t.Fatalf("the Environment did not pin the claimed Identity: %+v", ref)
	}
}

func TestSetIdentityCanExplicitlyRebindToASameNameSuccessor(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "agent")
	resource := rebindable(t, rows, identities["agent"])
	resource.Spec.Identity.UID = environmentUID
	rows.record(t, resource)
	current := identities["agent"]
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: current.Name, Uid: current.UID}); err != nil {
		t.Fatal(err)
	}
	if ref := rows.read(t, resource.Name).Spec.Identity; !ref.Matches(current.Name, current.UID) {
		t.Fatalf("explicit same-name rebind did not set the new UID: %+v", ref)
	}
	if claims := fake.Claims(); len(claims) != 1 || claims[0].Identity != current {
		t.Fatalf("claims = %+v, want the successor's", claims)
	}
}

func TestSetIdentityRequiresAnExactSelectedUID(t *testing.T) {
	access, rows, _, identities := claimingAccess(t, "agent")
	resource := rebindable(t, rows, identities["agent"])
	var invalid *InvalidEnvironmentError
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: "agent"}); !errors.As(err, &invalid) {
		t.Fatalf("name-only rebind = %v, want InvalidEnvironmentError", err)
	}
	if stored := rows.read(t, resource.Name); stored.Spec.Identity == nil || !stored.Spec.Identity.Matches("agent", identities["agent"].UID) {
		t.Fatalf("name-only rebind changed the stored binding: %+v", stored.Spec.Identity)
	}
}

func TestCreateRefusesIfTheObservedIdentityWasReplaced(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "agent")
	request := createRequest(t, rows, identities["agent"])
	request.ActingIdentityUid = environmentUID
	var invalid *InvalidEnvironmentError
	if _, err := access.Create(t.Context(), request); !errors.As(err, &invalid) {
		t.Fatalf("create with the former UID = %v, want InvalidEnvironmentError", err)
	}
	if rows.exists(t, "claimed") || len(fake.Claims()) != 0 {
		t.Fatal("the rejected create left an Environment or a claim")
	}
}

func TestCreateFailsClosedAndDeletesTheEnvironmentWhenTheClaimIsRefused(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "agent")
	fake.SetUnavailable(true)
	if _, err := access.Create(t.Context(), createRequest(t, rows, identities["agent"])); err == nil {
		t.Fatal("an Environment was created while PolicyService was unavailable")
	}
	if rows.read(t, "claimed").DeletionTimestamp == nil {
		t.Fatal("the refused Environment's deletion was not requested")
	}
	recordstoretesting.Forget(t, rows.db, types.NamespacedName{Namespace: namespace, Name: "claimed"}) // As the controller does.

	// The view still shows an Identity PolicyService has deleted: the claim is fenced by incarnation.
	fake.SetUnavailable(false)
	if err := fake.DeleteIdentity(identities["agent"]); err != nil {
		t.Fatal(err)
	}
	_, err := access.Create(t.Context(), createRequest(t, rows, identities["agent"]))
	var invalid *InvalidEnvironmentError
	if !errors.As(err, &invalid) {
		t.Fatalf("create on a dead incarnation = %v, want InvalidEnvironmentError", err)
	}
	if rows.read(t, "claimed").DeletionTimestamp == nil || len(fake.Claims()) != 0 {
		t.Fatal("a refused create left a live Environment or a claim")
	}
}

// rebindable records a stopped Environment acting as identity.
func rebindable(t *testing.T, rows environmentRows, identity auth.Identity) *environmentapi.Environment {
	t.Helper()
	resource := testEnvironment("rebind", environmentUID, environmentapi.OperatingModeSuspended)
	resource.Status.StopStage = observedstate.StopStageStopped
	resource.Spec.Identity = &environmentapi.IdentityRef{Name: identity.Name, UID: identity.UID}
	rows.record(t, resource)
	return resource
}

func TestSetIdentityRegistersBeforeTheWriteAndReleasesTheFormerClaimAfterIt(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "former", "next")
	resource := rebindable(t, rows, identities["former"])
	key := namespace + "/rebind/" + string(resource.UID)
	if err := fake.Register(t.Context(), identities["former"], key); err != nil {
		t.Fatal(err)
	}
	next := identities["next"]
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: next.Name, Uid: next.UID}); err != nil {
		t.Fatal(err)
	}
	got := fake.Claims()
	if len(got) != 1 || got[0].Identity != next || got[0].Key != environmentclaims.Key(rows.read(t, resource.Name)) {
		t.Fatalf("claims = %+v, want only the next Identity's", got)
	}
	if stored := rows.read(t, "rebind"); stored.Spec.Identity.Name != "next" {
		t.Fatalf("spec.identity = %+v", stored.Spec.Identity)
	}

	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), nil); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("claims after clearing the Identity = %+v, want none", got)
	}
}

func TestRebindingANameOnlyRecordDoesNotRecoverItsFormerClaim(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "former", "next")
	resource := rebindable(t, rows, identities["former"])
	resource.Spec.Identity.UID = ""
	rows.record(t, resource)
	key := environmentclaims.Key(resource)
	if err := fake.Register(t.Context(), identities["former"], key); err != nil {
		t.Fatal(err)
	}

	next := identities["next"]
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: next.Name, Uid: next.UID}); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 2 {
		t.Fatalf("claims immediately after explicit rebind = %+v, want former claim left for sync and new claim registered", got)
	}

	if err := access.claims.Sync(t.Context(), func(ctx context.Context) ([]environmentclaims.Binding, error) {
		current := rows.read(t, resource.Name)
		return []environmentclaims.Binding{{
			Environment: types.NamespacedName{Namespace: namespace, Name: current.Name},
			Key:         environmentclaims.Key(current),
			Identity:    next,
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 1 || got[0].Identity != next || got[0].Key != environmentclaims.Key(rows.read(t, resource.Name)) {
		t.Fatalf("claims after exact-pin sync = %+v, want only the new Identity", got)
	}
}

func TestSetIdentityRefusesWhenUnavailable(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "former", "next")
	resource := rebindable(t, rows, identities["former"])
	key := namespace + "/rebind/" + string(resource.UID)
	if err := fake.Register(t.Context(), identities["former"], key); err != nil {
		t.Fatal(err)
	}
	next := identities["next"]
	target := &identitypb.Identity{Name: next.Name, Uid: next.UID}

	fake.SetUnavailable(true)
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), target); err == nil {
		t.Fatal("rebound while PolicyService was unavailable")
	}
	fake.SetUnavailable(false)
	if stored := rows.read(t, "rebind"); stored.Spec.Identity.Name != "former" {
		t.Fatalf("a refused rebind changed spec.identity to %+v", stored.Spec.Identity)
	}
}

func TestFailedRebindLeavesClaimForSync(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "former", "next")
	resource := rebindable(t, rows, identities["former"])
	recordstoretesting.RefuseWrites(t, rows.db, "true")
	if err := fake.Register(t.Context(), identities["former"], namespace+"/rebind/"+string(resource.UID)); err != nil {
		t.Fatal(err)
	}
	next := identities["next"]
	if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), &identitypb.Identity{Name: next.Name, Uid: next.UID}); err == nil {
		t.Fatal("the refused write succeeded")
	}
	if got := fake.Claims(); len(got) != 2 {
		t.Fatalf("expected both claims until sync: %+v", got)
	}
	if err := access.claims.Sync(t.Context(), func(context.Context) ([]environmentclaims.Binding, error) {
		current := rows.read(t, resource.Name)
		return []environmentclaims.Binding{{
			Environment: types.NamespacedName{Namespace: namespace, Name: current.Name},
			Key:         environmentclaims.Key(current), Identity: identities[current.Spec.Identity.Name],
		}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := fake.Claims(); len(got) != 1 || got[0].Identity != identities["former"] {
		t.Fatalf("claims after sync = %+v, want only the former Identity's", got)
	}
}

// The CRD refused an Identity change while anything runs; rows have no admission, so Access checks it itself.
func TestSetIdentityRefusesARunningEnvironment(t *testing.T) {
	access, rows, fake, identities := claimingAccess(t, "former", "next")
	resource := testEnvironment("rebind", environmentUID, environmentapi.OperatingModeRunning)
	resource.Spec.Identity = &environmentapi.IdentityRef{Name: "former", UID: identities["former"].UID}
	rows.record(t, resource)
	next := identities["next"]
	for _, target := range []*identitypb.Identity{{Name: next.Name, Uid: next.UID}, nil} {
		var notStopped *EnvironmentNotStoppedError
		if err := access.SetIdentity(t.Context(), resource.Name, string(resource.UID), target); !errors.As(err, &notStopped) {
			t.Fatalf("setting Identity %v on a running Environment returned %v, want EnvironmentNotStoppedError", target, err)
		}
	}
	if stored := rows.read(t, "rebind"); stored.Spec.Identity == nil || stored.Spec.Identity.Name != "former" {
		t.Fatalf("a refused change set spec.identity to %+v", stored.Spec.Identity)
	}
	if got := fake.Claims(); len(got) != 0 {
		t.Fatalf("a refused change registered claims %+v", got)
	}
}

type bindingRace struct {
	Records
	before func(context.Context, *environmentapi.Environment) error
	after  func() error
}

func (r bindingRace) WriteBinding(ctx context.Context, environment *environmentapi.Environment, register func(context.Context) error) error {
	if r.before != nil {
		if err := r.before(ctx, environment); err != nil {
			return err
		}
	}
	if err := r.Records.WriteBinding(ctx, environment, register); err != nil {
		return err
	}
	if r.after != nil {
		return r.after()
	}
	return nil
}

func TestDelayedReleaseCannotRemoveReboundClaim(t *testing.T) {
	other, rows, fake, ids := claimingAccess(t, "former", "next")
	former, next := ids["former"], ids["next"]
	environment := rebindable(t, rows, former)
	if err := fake.Register(t.Context(), former, environmentclaims.Key(environment)); err != nil {
		t.Fatal(err)
	}
	owner, err := environmentclaims.New(fake, 5*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	records := bindingRace{Records: rows.records(), after: func() error {
		return other.SetIdentity(t.Context(), environment.Name, string(environment.UID), &identitypb.Identity{Name: former.Name, Uid: former.UID})
	}}
	a, err := New(namespace, records, other.identities, owner, other.actor, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SetIdentity(t.Context(), environment.Name, string(environment.UID), &identitypb.Identity{Name: next.Name, Uid: next.UID}); err != nil {
		t.Fatal(err)
	}
	if !rows.read(t, environment.Name).Spec.Identity.Matches(former.Name, former.UID) {
		t.Fatal("unexpected final binding")
	}
	if fake.DeleteIdentity(former) == nil {
		t.Fatal("both rebinds succeeded, active identity was deletable")
	}
}
