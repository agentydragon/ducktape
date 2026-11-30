package connections

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	pb "github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
)

// The same flow against the real PolicyService database backend: the delete rule is the server's.
func TestTheRealPolicyServiceRefusesToDeleteAnIdentityABoundConnectionNames(t *testing.T) {
	const namespace = "test-policy"
	peer := policyservice.ServeClaimOwner(t, integrationDatabase.Clone(t), namespace, peertls.MCPEdgeURI, "connection")
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	policy := policypb.NewPolicyServiceClient(connection)
	create := func(name string) auth.Identity {
		response, err := policy.CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{Name: name, Description: "test " + name})
		if err != nil {
			t.Fatal(err)
		}
		return auth.Identity{Name: name, UID: response.GetIdentity().GetIdentity().GetUid()}
	}
	deleteIdentity := func(identity auth.Identity) error {
		_, err := policy.DeleteIdentity(t.Context(), &policypb.DeleteIdentityRequest{Namespace: namespace, Name: identity.Name, Uid: identity.UID})
		return err
	}
	a, b := create("test-real-a"), create("test-real-b")
	s := serveWithClaims(t, NewClaimer(identityclaims.NewClient(policy), callDeadline))
	s.identities.live(a, b)

	if err := s.activate(t, s.allowed(t, a), approver); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := s.db.QueryRowContext(t.Context(), `SELECT id FROM external_connection`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "delete of the bound Identity", deleteIdentity(a), codes.FailedPrecondition)
	if _, err := s.client.RebindConnection(as(t, testOperator), &pb.RebindConnectionRequest{
		ConnectionId: id.String(), ExpectedVersion: 1, Identity: identityMessage(b),
	}); err != nil {
		t.Fatal(err)
	}
	if err := deleteIdentity(a); err != nil {
		t.Errorf("delete of the Identity the Connection left: %v", err)
	}
	wantCode(t, "delete of the newly bound Identity", deleteIdentity(b), codes.FailedPrecondition)
	if _, err := s.client.UnbindConnection(as(t, testOperator), &pb.UnbindConnectionRequest{ConnectionId: id.String(), ExpectedVersion: 2}); err != nil {
		t.Fatal(err)
	}
	if err := deleteIdentity(b); err != nil {
		t.Errorf("delete of the unbound Identity: %v", err)
	}
}
