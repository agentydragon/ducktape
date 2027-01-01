package rpc

import (
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Each caller role may call exactly its own methods. An admitted claim owner
// reaches validation of the empty request.
func TestIdentityRecordMethodsAreAdmittedOnlyToTheirRole(t *testing.T) {
	const (
		reader      = peertls.AppURI
		actions     = peertls.ActionsURI
		writer      = peertls.EgressProxyURI
		environment = peertls.EnvironmentsURI
		session     = peertls.SessionsURI
		conn        = peertls.MCPEdgeURI
	)
	owners := map[string]ClaimOwnerKind{environment: ClaimOwnerEnvironment, session: ClaimOwnerSession, conn: ClaimOwnerConnection}
	service, methods, _ := newTestServiceWithRoles(t, []string{reader, actions}, []string{writer}, owners)
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, reader, actions, writer, environment, session, conn)

	claims := []string{
		policypb.PolicyService_RegisterIdentityClaim_FullMethodName,
		policypb.PolicyService_ReleaseIdentityClaim_FullMethodName,
		policypb.PolicyService_SyncIdentityClaims_FullMethodName,
	}
	allowed := map[string][]string{
		environment: claims, session: claims, conn: claims,
		reader: slices.Concat(readerServiceMethods, recordReadMethods), writer: writerServiceMethods,
		actions: slices.Concat(readerServiceMethods, []string{
			policypb.PolicyService_GetIdentity_FullMethodName,
			policypb.PolicyService_ResolveIdentityReference_FullMethodName,
		}),
	}
	for caller, methodsAllowed := range allowed {
		for _, method := range grpcmethods.Of(policypb.PolicyService_ServiceDesc) {
			err := method.Call(testContext(t), grpcmethods.AsCaller(connection, caller))
			denied := status.Code(err) == codes.PermissionDenied
			if want := !slices.Contains(methodsAllowed, method.Name); denied != want {
				t.Errorf("%s calling %s: denied=%t, want %t (%v)", caller, method.Name, denied, want, err)
			}
		}
	}
	for caller, methodsAllowed := range map[string][]string{environment: claims} {
		for _, name := range methodsAllowed {
			for _, method := range grpcmethods.Of(policypb.PolicyService_ServiceDesc) {
				if method.Name != name {
					continue
				}
				if err := method.Call(testContext(t), grpcmethods.AsCaller(connection, caller)); status.Code(err) != codes.InvalidArgument {
					t.Errorf("%s calling %s: %v, want InvalidArgument", caller, name, err)
				}
			}
		}
	}
}

func TestClaimOwnersAreValidated(t *testing.T) {
	if err := ValidateClaimOwners(map[string]ClaimOwnerKind{peertls.SessionsURI: "unknown"}); err == nil {
		t.Fatal("accepted an unknown claim owner kind")
	}
}
