package rpc

import (
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// With delegation granted on its Action methods, the Action Service runs a read Action as the calling Identity, which
// needs no reader role. A write Action as an Identity is refused, as is any method that is not an Action. Actions is
// a watcher and Identity cache reader, not a writer.
func TestActionDelegatedIdentityReadsRecordsAndWritesNone(t *testing.T) {
	agent := testIdentity("delegated-agent")
	service, methods, _ := newTestService(t, []string{peertls.AppURI, peertls.ActionsURI}, []string{peertls.AppURI}, agent, policySet("base"))
	delegation := auth.ServiceDelegationFromConfig(&delegationconfig.ServiceDelegation{
		Actors: []*delegationconfig.ServiceDelegator{{SpiffeId: proto.String(peertls.ActionsURI)}},
	}, &policypb.PolicyService_ServiceDesc)
	methods, err := methods.WithServiceDelegation(delegation.Methods, delegation.Actors, service)
	if err != nil {
		t.Fatal(err)
	}
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peertls.ActionsURI)
	actions := grpcmethods.AsCaller(connection, peertls.ActionsURI)
	asAgent := grpcmethods.WithActionDelegation(t, testContext(t), agent.Identity)

	client := policypb.NewPolicyServiceClient(actions)
	if _, err := client.ListPolicySetNames(testContext(t), &policypb.ListPolicySetNamesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("bare Actions ListPolicySetNames: %v, want PermissionDenied", err)
	}
	cached, err := client.GetIdentity(testContext(t), &policypb.GetIdentityRequest{Uid: agent.UID})
	if err != nil || cached.GetIdentity().GetIdentity().GetName() != agent.Name {
		t.Fatalf("bare Actions Identity cache read-through: %v, %v", cached, err)
	}
	names, err := client.ListPolicySetNames(asAgent, &policypb.ListPolicySetNamesRequest{})
	if err != nil || !slices.Equal(names.GetNames(), []string{"base"}) {
		t.Fatalf("delegated ListPolicySetNames: names=%v, error=%v", names.GetNames(), err)
	}
	identity, err := client.GetIdentity(asAgent, &policypb.GetIdentityRequest{Uid: agent.UID})
	if err != nil || identity.GetIdentity().GetIdentity().GetName() != agent.Name {
		t.Fatalf("delegated GetIdentity: %v, %v", identity, err)
	}

	policyService := policypb.File_agentplane_policy_api_policy_service_proto.Services().ByName("PolicyService")
	for _, method := range grpcmethods.Of(policypb.PolicyService_ServiceDesc) {
		err := method.Call(asAgent, actions)
		code := status.Code(err)
		if effectOf(policyService, method.Name) == actionpb.Action_EFFECT_READ {
			if code == codes.PermissionDenied || code == codes.Unauthenticated {
				t.Errorf("delegated read %s refused: %v", method.Name, err)
			}
		} else if code != codes.PermissionDenied {
			t.Errorf("delegated %s: %v, want PermissionDenied", method.Name, err)
		}
	}
}

func TestActionsResolveOnlyTheIdentityReference(t *testing.T) {
	agent := testIdentity("reference-only")
	service, _, _ := newTestService(t, nil, nil, agent)
	service.directServiceMethods = DirectServiceMethods{
		peertls.ActionsURI: {policypb.PolicyService_ResolveIdentityReference_FullMethodName},
		peertls.AppURI:     {policypb.PolicyService_GetIdentity_FullMethodName},
	}
	methods, err := service.Methods()
	if err != nil {
		t.Fatal(err)
	}
	conn := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peertls.ActionsURI, peertls.AppURI)
	actions := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, peertls.ActionsURI))
	app := policypb.NewPolicyServiceClient(grpcmethods.AsCaller(conn, peertls.AppURI))
	for _, request := range []*policypb.ResolveIdentityReferenceRequest{{Name: agent.Name}, {Uid: agent.UID}} {
		got, err := actions.ResolveIdentityReference(testContext(t), request)
		if err != nil || got.GetIdentity().GetName() != agent.Name || got.GetIdentity().GetUid() != agent.UID {
			t.Fatalf("resolve %v: got %v, %v", request, got, err)
		}
	}
	if _, err := actions.ResolveIdentityReference(testContext(t), &policypb.ResolveIdentityReferenceRequest{Name: "missing-reference"}); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown Identity: %v, want NotFound", err)
	}
	if _, err := app.ResolveIdentityReference(testContext(t), &policypb.ResolveIdentityReferenceRequest{Name: agent.Name}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("App lookup: %v, want PermissionDenied", err)
	}
}

// effectOf is the Action effect of the method with full name method, or unspecified for a method that is not an
// Action.
func effectOf(service protoreflect.ServiceDescriptor, method string) actionpb.Action_Effect {
	name := protoreflect.Name(method[len(service.FullName())+2:])
	return proto.GetExtension(service.Methods().ByName(name).Options(), actionpb.E_Action).(*actionpb.Action).GetEffect()
}
