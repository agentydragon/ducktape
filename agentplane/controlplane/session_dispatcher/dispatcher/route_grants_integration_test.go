package dispatcher

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"
)

const (
	grantedTestRoute   = "test-provider/test-shape/granted-route"
	ungrantedTestRoute = "test-provider/test-shape/ungranted-route"
)

func TestSessionModelsNeedAnLLMRouteGrant(t *testing.T) {
	owner := &identitypb.Identity{Name: "route-grant-owner", Uid: uuid.NewString()}
	environment := EnvironmentSnapshot{Name: "route-grant-target", UID: uuid.NewString()}
	routes := routeaccess.NewIndex()
	routes.PutIdentity(owner.Uid)
	set := &policypb.PolicyResourceIdentity{Name: "test-routes", Uid: uuid.NewString()}
	routes.PutPolicySet(&policypb.PolicySet{Identity: set, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
		{Permission: &resourcepb.Grant_LlmRoute{LlmRoute: &resourcepb.LlmRouteAccess{Names: []string{grantedTestRoute}}}},
	}}})
	routes.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "test-owner-routes"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: owner.Uid}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: set.Uid}},
		},
	})
	queueStore := testStore(t, 10)
	var policyDown atomic.Bool
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.SessionDispatcherURI, Methods(rule), func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, &Service{
			IdentityNames: identityNames(owner), Store: queueStore,
			Environments:       &authorityInventory{snapshot: environment, identity: owner},
			DispatcherServices: sets.New(peertls.AppURI),
			SessionRules:       sessionaccess.NewIndex(), EnvironmentRules: access.NewIndex(), RouteRules: routes,
			PolicyReady: func() error {
				if policyDown.Load() {
					return errors.New("test policy watches are down")
				}
				return nil
			},
		})
	}, peertls.AppURI)
	client := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connection, peertls.AppURI))
	create := func(model string) (string, error) {
		t.Helper()
		request := nativeCreateRequest(uuid.NewString(), environment.UID, owner)
		request.Spec.Model = model
		_, err := client.CreateSession(t.Context(), request)
		return request.SessionId, err
	}
	changeModel := func(sessionID, model string) error {
		t.Helper()
		_, err := client.ChangeModel(t.Context(), &dispatcherpb.ChangeModelRequest{CommandId: uuid.NewString(), SessionId: sessionID, Model: model})
		return err
	}

	session, err := create(grantedTestRoute)
	if err != nil {
		t.Fatalf("create on a granted route: %v", err)
	}
	if _, err := create(ungrantedTestRoute); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("create on an ungranted route: %v", err)
	}
	// An empty model is the harness's default route, which only LLM ingress sees.
	if _, err := create(""); err != nil {
		t.Fatalf("create on the harness default: %v", err)
	}
	if err := changeModel(session, ungrantedTestRoute); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("change to an ungranted route: %v", err)
	}
	if err := changeModel(session, grantedTestRoute); err != nil {
		t.Fatalf("change to a granted route: %v", err)
	}
	policyDown.Store(true)
	if _, err := create(grantedTestRoute); status.Code(err) != codes.Unavailable {
		t.Fatalf("create while route grants are unavailable: %v", err)
	}
}
