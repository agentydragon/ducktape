package sandboxclaims

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const policyNamespace = "test-policy"

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

// TestOwnerAgainstThePolicyServiceDatabaseBackend runs the Owner over the real PolicyService on PostgreSQL: the
// delete rule, the incarnation fence and the sync repair are the server's, not a fake's.
func TestOwnerAgainstThePolicyServiceDatabaseBackend(t *testing.T) {
	peer := policyservice.ServeClaimOwner(t, integrationDatabase.Clone(t), policyNamespace, peertls.SandboxControllerURI, "sandbox")
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	policy := policypb.NewPolicyServiceClient(connection)
	owner, err := New(identityclaims.NewClient(policy), 10*time.Second, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) auth.Identity {
		t.Helper()
		response, err := policy.CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{Name: name, Description: "sandbox claim " + name})
		if err != nil {
			t.Fatal(err)
		}
		return auth.Identity{Name: name, UID: response.GetIdentity().GetIdentity().GetUid()}
	}
	deleteRefused := func(identity auth.Identity) bool {
		t.Helper()
		_, err := policy.DeleteIdentity(t.Context(), &policypb.DeleteIdentityRequest{Namespace: policyNamespace, Name: identity.Name, Uid: identity.UID})
		if status.Code(err) == codes.FailedPrecondition {
			return true
		}
		if err != nil {
			t.Fatal(err)
		}
		return false
	}

	held, stray, dead := create("held"), create("stray"), create("dead")
	if deleteRefused(dead) {
		t.Fatal("an unclaimed Identity was refused deletion")
	}
	if err := owner.Register(t.Context(), dead, "ns/s/uid-dead"); !errors.Is(err, identityclaims.ErrIdentityGone) {
		t.Fatalf("register on a deleted incarnation = %v, want ErrIdentityGone", err)
	}

	if err := owner.Hold(t.Context(), &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "s", UID: "uid-1"}}, held); err != nil {
		t.Fatal(err)
	}
	if !deleteRefused(held) {
		t.Fatal("an Identity claimed by a Sandbox was deleted")
	}
	// A register whose object was never committed.
	if err := owner.Register(t.Context(), stray, "ns/lost/uid-lost"); err != nil {
		t.Fatal(err)
	}
	if !deleteRefused(stray) {
		t.Fatal("an Identity claimed by an uncommitted bind was deleted")
	}
	kept := Binding{Sandbox: types.NamespacedName{Namespace: "ns", Name: "s"}, Key: "ns/s/uid-1", Identity: held}
	if err := owner.Sync(t.Context(), func(context.Context) ([]Binding, error) { return []Binding{kept}, nil }); err != nil {
		t.Fatal(err)
	}
	if deleteRefused(stray) {
		t.Fatal("the sync did not drop the claim of an object that was never committed")
	}
	if !deleteRefused(held) {
		t.Fatal("the sync dropped the claim of an existing Sandbox")
	}

	if err := owner.Drop(t.Context(), kept.Sandbox); err != nil {
		t.Fatal(err)
	}
	if deleteRefused(held) {
		t.Fatal("the Identity stayed claimed after its Sandbox was dropped")
	}
}
