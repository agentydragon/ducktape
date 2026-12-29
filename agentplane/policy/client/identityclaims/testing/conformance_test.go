package claimstesting

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const namespace = "test-policy"

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(m.Run))
}

// world is PolicyService as one claim owner sees it, plus the Identity operations a test needs.
type world interface {
	claims() identityclaims.Claims
	create(t *testing.T, name string) auth.Identity
	// delete reports whether the delete was refused because a claim names the incarnation.
	delete(t *testing.T, identity auth.Identity) (refused bool)
}

type fakeWorld struct{ *Fake }

func (w fakeWorld) claims() identityclaims.Claims                  { return w.Fake }
func (w fakeWorld) create(_ *testing.T, name string) auth.Identity { return w.CreateIdentity(name) }
func (w fakeWorld) delete(t *testing.T, identity auth.Identity) bool {
	t.Helper()
	err := w.DeleteIdentity(identity)
	if err != nil && !errors.Is(err, ErrClaimed) {
		t.Fatal(err)
	}
	return err != nil
}

type serverWorld struct {
	policy policypb.PolicyServiceClient
	client *identityclaims.Client
}

func (w serverWorld) claims() identityclaims.Claims { return w.client }
func (w serverWorld) create(t *testing.T, name string) auth.Identity {
	t.Helper()
	response, err := w.policy.CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{Name: name, Description: "conformance " + name})
	if err != nil {
		t.Fatal(err)
	}
	return auth.Identity{Name: name, UID: response.GetIdentity().GetIdentity().GetUid()}
}

func (w serverWorld) delete(t *testing.T, identity auth.Identity) bool {
	t.Helper()
	_, err := w.policy.DeleteIdentity(t.Context(), &policypb.DeleteIdentityRequest{Namespace: namespace, Name: identity.Name, Uid: identity.UID})
	if status.Code(err) == codes.FailedPrecondition {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	return false
}

func newServerWorld(t *testing.T) world {
	t.Helper()
	peer := policyservice.ServeClaimOwner(t, namespace, peertls.EnvironmentControllerURI, "environment")
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	policy := policypb.NewPolicyServiceClient(connection)
	return serverWorld{policy: policy, client: identityclaims.NewClient(policy)}
}

func listing(claims ...identityclaims.Claim) func(context.Context) ([]identityclaims.Claim, error) {
	return func(context.Context) ([]identityclaims.Claim, error) { return claims, nil }
}

// scenarios run unchanged against the real PolicyService database backend and the Fake: the Fake's answers are the
// server's on every case here.
var scenarios = map[string]func(t *testing.T, w world){
	"register and release are idempotent": func(t *testing.T, w world) {
		identity := w.create(t, "agent")
		for range 2 {
			if err := w.claims().Register(t.Context(), identity, "environment-1"); err != nil {
				t.Fatal(err)
			}
		}
		if !w.delete(t, identity) {
			t.Fatal("delete of a claimed Identity succeeded")
		}
		for range 2 {
			if err := w.claims().Release(t.Context(), identity.UID, "environment-1"); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.claims().Release(t.Context(), identity.UID, "never-registered"); err != nil {
			t.Fatal(err)
		}
		if w.delete(t, identity) {
			t.Fatal("delete refused after the claim was released")
		}
		if err := w.claims().Release(t.Context(), identity.UID, "environment-1"); err != nil {
			t.Fatalf("release of a deleted Identity's claim: %v", err)
		}
	},
	"register on a dead incarnation is fenced": func(t *testing.T, w world) {
		dead := w.create(t, "agent")
		w.delete(t, dead)
		if err := w.claims().Register(t.Context(), dead, "environment-1"); !errors.Is(err, identityclaims.ErrIdentityGone) {
			t.Fatalf("register on a deleted incarnation = %v, want ErrIdentityGone", err)
		}
		successor := w.create(t, "agent")
		if err := w.claims().Register(t.Context(), auth.Identity{Name: successor.Name, UID: dead.UID}, "environment-1"); !errors.Is(err, identityclaims.ErrIdentityGone) {
			t.Fatalf("register with the dead UID on the successor's name = %v, want ErrIdentityGone", err)
		}
		if err := w.claims().Register(t.Context(), successor, "environment-1"); err != nil {
			t.Fatal(err)
		}
	},
	"sync keeps listed claims, drops unlisted ones and returns dead ones": func(t *testing.T, w world) {
		kept, dropped, dead := w.create(t, "kept"), w.create(t, "dropped"), w.create(t, "dead")
		w.delete(t, dead)
		for _, claim := range []identityclaims.Claim{{Identity: kept, Key: "k1"}, {Identity: kept, Key: "k2"}, {Identity: dropped, Key: "k3"}} {
			if err := w.claims().Register(t.Context(), claim.Identity, claim.Key); err != nil {
				t.Fatal(err)
			}
		}
		gone, err := w.claims().Sync(t.Context(), listing(
			identityclaims.Claim{Identity: kept, Key: "k1"},
			identityclaims.Claim{Identity: dead, Key: "k4"},
		))
		if err != nil {
			t.Fatal(err)
		}
		if len(gone) != 1 || gone[0] != (identityclaims.Claim{Identity: dead, Key: "k4"}) {
			t.Fatalf("gone = %+v, want the dead incarnation's claim", gone)
		}
		if !w.delete(t, kept) {
			t.Fatal("a listed claim was dropped")
		}
		if w.delete(t, dropped) {
			t.Fatal("an unlisted claim survived the sync")
		}
	},
}

func TestFakeMatchesPolicyService(t *testing.T) {
	for name, scenario := range scenarios {
		t.Run(name+"/fake", func(t *testing.T) { scenario(t, fakeWorld{New()}) })
		t.Run(name+"/server", func(t *testing.T) { scenario(t, newServerWorld(t)) })
	}
}

func TestFakeSyncKeepsClaimsRegisteredWhileListing(t *testing.T) {
	fake := New()
	identity := fake.CreateIdentity("agent")
	gone, err := fake.Sync(t.Context(), func(ctx context.Context) ([]identityclaims.Claim, error) {
		return nil, fake.Register(ctx, identity, "registered-during-sync")
	})
	if err != nil || len(gone) != 0 {
		t.Fatalf("sync = %v, %v", gone, err)
	}
	if got := fake.Claims(); len(got) != 1 {
		t.Fatalf("claims = %+v, want the one registered during the sync", got)
	}
}

func TestFakeUnavailableFailsClosed(t *testing.T) {
	fake := New()
	identity := fake.CreateIdentity("agent")
	fake.SetUnavailable(true)
	if err := fake.Register(t.Context(), identity, "k"); !errors.Is(err, identityclaims.ErrUnavailable) {
		t.Fatalf("register = %v, want ErrUnavailable", err)
	}
	if len(fake.Claims()) != 0 {
		t.Fatal("a claim was recorded while unavailable")
	}
}
