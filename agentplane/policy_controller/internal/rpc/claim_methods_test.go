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
// neither declarations nor claims, so an admitted caller meets Unimplemented and any other caller PermissionDenied.
func TestIdentityRecordMethodsAreAdmittedOnlyToTheirRole(t *testing.T) {
	const (
		reader   = peertls.ActionsURI
		writer   = peertls.EgressProxyURI
		provider = peertls.CentralSamplerURI
		sandbox  = peertls.EnvironmentsURI
		session  = peertls.SessionsURI
		conn     = peertls.MCPEdgeURI
	)
	owners := map[string]ClaimOwnerKind{sandbox: ClaimOwnerSandbox, session: ClaimOwnerSession, conn: ClaimOwnerConnection}
	service, methods, _ := newTestServiceWithRoles(t, []string{reader}, []string{writer}, []string{provider}, owners)
	connection := grpcmethods.ServeTLSWithTimeout(t, time.Second, peertls.PolicyControllerURI, methods, func(server *grpc.Server) {
		policypb.RegisterPolicyServiceServer(server, service)
	}, reader, writer, provider, sandbox, session, conn)

	claims := []string{
		policypb.PolicyService_RegisterIdentityClaim_FullMethodName,
		policypb.PolicyService_ReleaseIdentityClaim_FullMethodName,
		policypb.PolicyService_SyncIdentityClaims_FullMethodName,
	}
	declared := []string{
		policypb.PolicyService_DeclareIdentity_FullMethodName,
		policypb.PolicyService_WithdrawDeclaredIdentity_FullMethodName,
	}
	allowed := map[string][]string{
		provider: declared, sandbox: claims, session: claims, conn: claims,
		reader: readerServiceMethods, writer: writerServiceMethods,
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
	for caller, methodsAllowed := range map[string][]string{provider: declared, sandbox: claims} {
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

func TestDeclarationServiceHoldsNoOtherRole(t *testing.T) {
	const provider = peertls.CentralSamplerURI
	for name, tc := range map[string]struct {
		readers, writers []string
		owners           map[string]ClaimOwnerKind
	}{
		"reader":      {readers: []string{provider}},
		"writer":      {writers: []string{provider}},
		"claim owner": {owners: map[string]ClaimOwnerKind{provider: ClaimOwnerSandbox}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateCallerRoles(tc.readers, tc.writers, []string{provider}, tc.owners); err == nil {
				t.Fatal("accepted a declaration service with another role")
			}
		})
	}
	if err := ValidateCallerRoles(nil, nil, nil, map[string]ClaimOwnerKind{peertls.SessionsURI: "unknown"}); err == nil {
		t.Fatal("accepted an unknown claim owner kind")
	}
}
