package rpc

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/facade"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/google/uuid"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	certificatePrefix       = "certificate:"
	callerCertificate       = certificatePrefix + "caller"
	otherCertificate        = certificatePrefix + "other-caller"
	readerCertificate       = certificatePrefix + "notifications"
	secondReaderCertificate = certificatePrefix + "app"
	edgeCertificate         = certificatePrefix + "mcp-edge"
	samplerCertificate      = certificatePrefix + "central-sampler"
)

// Each caller uses the same transport identity for direct RPCs and its HTTP facade.
type certificateConnections struct {
	grpcmethods.Connections
	transports map[string]credentials.TransportCredentials
	workloads  map[string]workloadid.ID
}

func (s *served) configureCertificates(t *testing.T) (credentials.TransportCredentials, *auth.SVIDResolver) {
	t.Helper()
	ca := transporttesting.NewCA(t)
	server := ca.Issue(t, peertls.ActionsURI)
	config := &listenerconfig.Listener{
		ListenAddress: new("127.0.0.1:0"),
		Tls:           &listenerconfig.TLS{CertFile: new(server.CertFile), KeyFile: new(server.KeyFile)},
		Auth:          []*listenerconfig.Auth{{Mode: new(listener.SPIFFE), CaFile: new(ca.RootFile)}},
	}
	serverCredentials, err := listener.ServerCredentialsWithServices(config, peertls.ActionsURI)
	if err != nil {
		t.Fatal(err)
	}
	bare, err := (&peertls.ClientTLS{CAFile: ca.RootFile, ServerURI: peertls.ActionsURI}).Credentials()
	if err != nil {
		t.Fatal(err)
	}
	s.connections = &certificateConnections{
		transports:  map[string]credentials.TransportCredentials{"": bare},
		Connections: grpcmethods.Connections{},
		workloads:   map[string]workloadid.ID{},
	}
	callers := map[string]string{
		readerCertificate: peertls.NotificationsURI, secondReaderCertificate: peertls.AppURI,
		edgeCertificate: peertls.MCPEdgeURI, samplerCertificate: peertls.CentralSamplerURI,
	}
	s.namespace.identities.SeedDatabasePolicySet(t, "fixture-admission", policyapi.PolicySetSpec{Rules: []policyapi.Rule{exactActions("fixture-unused", "none")}})
	for selector, name := range map[string]string{callerCertificate: callerAccount.Name, otherCertificate: otherAccount.Name} {
		identity := s.namespace.identities.CreateIdentityAndWait(t, name)
		owner := store.IdentityPrincipal{Identity: store.Identity{Name: name, UID: identity.UID}}
		if selector == callerCertificate {
			s.caller = owner
		} else {
			s.otherCaller = owner
		}
		id := workloadid.ID{
			Namespace: testNamespace, Name: "action-" + uuid.NewString(), CredentialID: strings.ReplaceAll(uuid.NewString(), "-", ""),
		}
		callers[selector] = s.namespace.identities.RegisterStandingWorkload(t, identity, id)
		s.connections.workloads[selector] = id
		binding := &policyapi.PolicyBinding{ObjectMeta: metav1.ObjectMeta{Namespace: s.policy, Name: "admit-" + name}, Spec: policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: name}}, PolicySetRefs: policyapi.RequestedSets([]string{"fixture-admission"})}}
		s.namespace.identities.SeedPolicies(t, binding)
		eventually.Eventually(t, "the workload Identity binding", func() bool {
			admitted, _ := s.index.AdmitsIdentity(identity)
			return admitted
		})
	}
	for selector, uri := range callers {
		issued := ca.Issue(t, uri)
		s.connections.transports[selector], err = issued.ClientCredentials(peertls.ActionsURI)
		if err != nil {
			t.Fatal(err)
		}
	}
	return serverCredentials, s.namespace.identities.SVIDResolver(t, []string{testNamespace}, s.namespace.identities.View())
}

func (s *served) connectCertificates(t *testing.T, address string) {
	t.Helper()
	s.certificateURLs = map[string]string{}
	for selector, transport := range s.connections.transports {
		connection := grpcserver.NewClient(t, address, grpc.WithTransportCredentials(transport))
		s.connections.Connections[selector] = connection
		// Each facade uses a fixed real mTLS connection. HTTP credentials remain untouched.
		registration := func(register facade.Registration) facade.Registration {
			return func(ctx context.Context, mux *runtime.ServeMux, target string, options []grpc.DialOption) error {
				return register(ctx, mux, target, append(options, grpc.WithTransportCredentials(transport)))
			}
		}
		handler, err := facade.NewHandler(t.Context(), address, 0, registration(action_servicepb.RegisterActionServiceHandlerFromEndpoint), registration(operator_action_servicepb.RegisterOperatorActionServiceHandlerFromEndpoint))
		if err != nil {
			t.Fatal(err)
		}
		listener := listenertest.Loopback(t)
		server := &http.Server{Handler: handler, ReadHeaderTimeout: callDeadline}
		go func() { _ = server.Serve(listener) }()
		t.Cleanup(func() { server.Close() })
		s.certificateURLs[selector] = "http://" + listener.Addr().String()
	}
	s.url = s.certificateURLs[""]
}

func (s *served) facadeURL(selector string) string {
	if strings.HasPrefix(selector, certificatePrefix) {
		return s.certificateURLs[selector]
	}
	return s.url
}

func (s *served) revokeCertificate(t *testing.T, selector string) {
	t.Helper()
	id := s.connections.workloads[selector]
	s.namespace.identities.RevokeWorkload(t, id.Namespace, id.Name)
}

func (s *served) removeCallerBinding(t *testing.T) {
	t.Helper()
	s.namespace.identities.DeleteDatabasePolicyBinding(t, "admit-"+s.caller.Identity.Name)
	eventually.Eventually(t, "the caller binding removal", func() bool {
		admitted, _ := s.index.AdmitsIdentity(auth.Identity{Name: s.caller.Identity.Name, UID: s.caller.Identity.UID})
		return !admitted
	})
}
