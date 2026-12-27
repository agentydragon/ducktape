package environmentclaims

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	claimstesting "github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims/testing"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// counting counts the calls that reach the fake PolicyService.
type counting struct {
	*claimstesting.Fake
	registers, releases int
}

func (c *counting) Register(ctx context.Context, identity auth.Identity, key string) error {
	c.registers++
	return c.Fake.Register(ctx, identity, key)
}

func (c *counting) Release(ctx context.Context, uid, key string) error {
	c.releases++
	return c.Fake.Release(ctx, uid, key)
}

func newOwner(t *testing.T) (*Owner, *counting) {
	t.Helper()
	claims := &counting{Fake: claimstesting.New()}
	owner, err := New(claims, 5*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return owner, claims
}

func environment(name, uid string) *environmentapi.Environment {
	return &environmentapi.Environment{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name, UID: types.UID(uid)}}
}

func TestHoldRegistersOnceAndMovesTheClaimWhenTheIdentityChanges(t *testing.T) {
	owner, claims := newOwner(t)
	first, second := claims.CreateIdentity("first"), claims.CreateIdentity("second")
	s := environment("s", "uid-1")
	for range 3 {
		if err := owner.Hold(t.Context(), s, first); err != nil {
			t.Fatal(err)
		}
	}
	if claims.registers != 1 {
		t.Fatalf("registers = %d, want 1: a held Sandbox asks PolicyService nothing", claims.registers)
	}
	if err := owner.Hold(t.Context(), s, second); err != nil {
		t.Fatal(err)
	}
	got := claims.Claims()
	if len(got) != 1 || got[0].Identity != second || got[0].Key != "ns/s/uid-1" {
		t.Fatalf("claims = %+v, want only the second Identity's", got)
	}
	if err := claims.DeleteIdentity(first); err != nil {
		t.Fatalf("the former Identity stayed claimed: %v", err)
	}
	if err := owner.Drop(t.Context(), types.NamespacedName{Namespace: "ns", Name: "s"}); err != nil {
		t.Fatal(err)
	}
	if got := claims.Claims(); len(got) != 0 {
		t.Fatalf("claims after drop = %+v", got)
	}
}

func TestAnIncarnationOfTheSameNameIsAnotherClaim(t *testing.T) {
	owner, claims := newOwner(t)
	identity := claims.CreateIdentity("agent")
	if err := owner.Hold(t.Context(), environment("s", "uid-1"), identity); err != nil {
		t.Fatal(err)
	}
	if err := owner.Hold(t.Context(), environment("s", "uid-2"), identity); err != nil {
		t.Fatal(err)
	}
	got := claims.Claims()
	if len(got) != 1 || got[0].Key != "ns/s/uid-2" {
		t.Fatalf("claims = %+v, want only the new incarnation's", got)
	}
}

func TestRegisterOnADeadIncarnationIsRefusedAndUnavailableFailsClosed(t *testing.T) {
	owner, claims := newOwner(t)
	identity := claims.CreateIdentity("agent")
	if err := claims.DeleteIdentity(identity); err != nil {
		t.Fatal(err)
	}
	if err := owner.Register(t.Context(), identity, "ns/s/uid-1"); !errors.Is(err, identityclaims.ErrIdentityGone) {
		t.Fatalf("register on a dead incarnation = %v, want ErrIdentityGone", err)
	}
	live := claims.CreateIdentity("agent")
	claims.SetUnavailable(true)
	if err := owner.Register(t.Context(), live, "ns/s/uid-1"); !errors.Is(err, identityclaims.ErrUnavailable) {
		t.Fatalf("register while unavailable = %v, want ErrUnavailable", err)
	}
	if err := owner.Hold(t.Context(), environment("s", "uid-1"), live); err == nil {
		t.Fatal("a Sandbox was held while PolicyService was unavailable")
	}
	claims.SetUnavailable(false)
	if got := claims.Claims(); len(got) != 0 {
		t.Fatalf("a refused bind left claims: %+v", got)
	}
}

func TestSyncRepairsACrashBetweenRegisterAndCommit(t *testing.T) {
	owner, claims := newOwner(t)
	identity := claims.CreateIdentity("agent")
	// Registered, then the object naming it was never written.
	if err := owner.Register(t.Context(), identity, "ns/lost/uid-lost"); err != nil {
		t.Fatal(err)
	}
	kept := Binding{Environment: types.NamespacedName{Namespace: "ns", Name: "kept"}, Key: "ns/kept/uid-kept", Identity: identity}
	if err := owner.Sync(t.Context(), func(context.Context) ([]Binding, error) { return []Binding{kept}, nil }); err != nil {
		t.Fatal(err)
	}
	got := claims.Claims()
	if len(got) != 1 || got[0].Key != kept.Key {
		t.Fatalf("claims after sync = %+v, want only the existing object's", got)
	}
	registers := claims.registers
	if err := owner.Hold(t.Context(), environment("kept", "uid-kept"), identity); err != nil {
		t.Fatal(err)
	}
	if claims.registers != registers {
		t.Fatal("a Sandbox the sync restored was registered again")
	}
}

func TestABindDoesNotOverlapASyncAndGivesUpWithItsContext(t *testing.T) {
	owner, claims := newOwner(t)
	identity := claims.CreateIdentity("agent")
	listing, release := make(chan struct{}), make(chan struct{})
	done := make(chan error)
	go func() {
		done <- owner.Sync(t.Context(), func(context.Context) ([]Binding, error) {
			close(listing)
			<-release
			return nil, nil
		})
	}()
	<-listing
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := owner.Register(cancelled, identity, "ns/s/uid-1"); !errors.Is(err, identityclaims.ErrUnavailable) {
		t.Fatalf("a bind during a sync = %v, want ErrUnavailable once its context ends", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := owner.Register(t.Context(), identity, "ns/s/uid-1"); err != nil {
		t.Fatalf("register after the sync: %v", err)
	}
}

func TestADisabledOwnerSucceedsWithoutAnyClaim(t *testing.T) {
	owner := Disabled()
	if owner.Enabled() {
		t.Fatal("a disabled owner is enabled")
	}
	identity := auth.Identity{Name: "agent", UID: "uid"}
	name := types.NamespacedName{Namespace: "ns", Name: "s"}
	for _, err := range []error{
		owner.Register(t.Context(), identity, "k"),
		owner.Release(t.Context(), identity.UID, "k"),
		owner.Hold(t.Context(), environment("s", "uid-1"), identity),
		owner.Drop(t.Context(), name),
		owner.Sync(t.Context(), func(context.Context) ([]Binding, error) {
			t.Fatal("a disabled owner listed Sandboxes")
			return nil, nil
		}),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestNewRequiresClaimsAndLimits(t *testing.T) {
	if _, err := New(nil, time.Second, time.Minute); err == nil {
		t.Fatal("accepted no claims")
	}
	if _, err := New(claimstesting.New(), 0, time.Minute); err == nil {
		t.Fatal("accepted no request timeout")
	}
	if _, err := New(claimstesting.New(), time.Second, 0); err == nil {
		t.Fatal("accepted no sync interval")
	}
}
