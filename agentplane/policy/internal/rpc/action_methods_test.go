package rpc

import (
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The Action Service runs a read Action as the calling Identity, which needs no reader role. A write Action as an
// Identity is refused, as is any method that is not an Action. Actions is neither reader nor writer here.
func TestActionDelegatedIdentityReadsRecordsAndWritesNone(t *testing.T) {
	agent := testIdentity("delegated-agent")
	service, methods, _ := newTestService(t, []string{peertls.AppURI}, []string{peertls.AppURI}, agent, policySet("base"))
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, peertls.ActionsURI)
	actions := grpcmethods.AsCaller(connection, peertls.ActionsURI)
	asAgent := grpcmethods.WithActionDelegation(t, testContext(t), agent.Identity)

	client := policypb.NewPolicyServiceClient(actions)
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

	ca := transporttesting.NewCA(t)
	for caller, admitted := range map[string]bool{peertls.ActionsURI: true, peertls.AppURI: false} {
		ctx := transporttesting.PeerContext(t, t.Context(), ca.Issue(t, caller))
		if _, err := methods.AdmitContext(ctx, discovery.Method, time.Second); (err == nil) != admitted {
			t.Errorf("reflection admission of %s: %v", caller, err)
		}
	}
}

// effectOf is the Action effect of the method with full name method, or unspecified for a method that is not an
// Action.
func effectOf(service protoreflect.ServiceDescriptor, method string) actionpb.Action_Effect {
	name := protoreflect.Name(method[len(service.FullName())+2:])
	return proto.GetExtension(service.Methods().ByName(name).Options(), actionpb.E_Action).(*actionpb.Action).GetEffect()
}
