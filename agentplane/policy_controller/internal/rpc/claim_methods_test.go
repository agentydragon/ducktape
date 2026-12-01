package rpc

import (
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Each caller role may call exactly its own methods. This service keeps Identities in Kubernetes, which implements
// no claims, so an admitted caller meets Unimplemented and any other caller PermissionDenied.
func TestIdentityRecordMethodsAreAdmittedOnlyToTheirRole(t *testing.T) {
	const (
		reader  = peertls.ActionsURI
		writer  = peertls.EgressProxyURI
		sandbox = peertls.EnvironmentsURI
		session = peertls.SessionsURI
		conn    = peertls.MCPEdgeURI
	)
	owners := map[string]ClaimOwnerKind{sandbox: ClaimOwnerSandbox, session: ClaimOwnerSession, conn: ClaimOwnerConnection}
	service, methods, _ := newTestServiceWithRoles(t, []string{reader}, []string{writer}, owners)
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, reader, writer, sandbox, session, conn)

	claims := []string{
		policypb.PolicyService_RegisterIdentityClaim_FullMethodName,
		policypb.PolicyService_ReleaseIdentityClaim_FullMethodName,
		policypb.PolicyService_SyncIdentityClaims_FullMethodName,
	}
	allowed := map[string][]string{
		sandbox: claims, session: claims, conn: claims,
		reader: append(slices.Clone(readerServiceMethods), policypb.PolicyService_ReportPolicyBindingCondition_FullMethodName), writer: writerServiceMethods,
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
	for caller, methodsAllowed := range map[string][]string{sandbox: claims} {
		for _, name := range methodsAllowed {
			for _, method := range grpcmethods.Of(policypb.PolicyService_ServiceDesc) {
				if method.Name != name {
					continue
				}
				if err := method.Call(testContext(t), grpcmethods.AsCaller(connection, caller)); status.Code(err) != codes.Unimplemented {
					t.Errorf("%s calling %s: %v, want Unimplemented", caller, name, err)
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
