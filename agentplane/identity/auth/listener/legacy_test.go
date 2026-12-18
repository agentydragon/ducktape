package listener

import (
	"context"
	"crypto/x509"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
)

// The MCP edge, Policy Controller and Sampler admit certificate-less callers (operator OIDC or bearer
// tokens) beside service SVIDs on one listener; both settings forms must keep that.
// CLEANUP(added 2026-12-18): keep only the rpc case, calling ServerCredentialsWithServices, once the legacy
// peertls listener is reserved.
func TestServerCredentialsWithServicesOrLegacyAdmitCertificateLessAndServiceCallers(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	server := ca.IssueWithUsage(t, peertls.PolicyControllerURI, x509.ExtKeyUsageServerAuth)
	forms := map[string]struct {
		settings *listenerconfig.Listener
		legacy   *peertlsconfig.ServerTLSListener
	}{
		"rpc": {settings: &listenerconfig.Listener{
			ListenAddress: new("127.0.0.1:0"),
			Tls:           &listenerconfig.TLS{CertFile: new(server.CertFile), KeyFile: new(server.KeyFile)},
			Spiffe:        &listenerconfig.SpiffeAuth{CaFile: new(ca.RootFile)},
		}},
		"legacy": {legacy: &peertlsconfig.ServerTLSListener{
			Listen: new("127.0.0.1:0"), CertFile: new(server.CertFile), KeyFile: new(server.KeyFile),
			ClientCaFile: new(ca.RootFile),
		}},
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			if got := ListenAddressOrLegacy(form.settings, form.legacy); got != "127.0.0.1:0" {
				t.Fatalf("listen address = %q", got)
			}
			serverCredentials, err := ServerCredentialsWithServicesOrLegacy(form.settings, form.legacy, peertls.PolicyControllerURI)
			if err != nil {
				t.Fatal(err)
			}
			rpcServer := grpc.NewServer(grpc.Creds(serverCredentials))
			healthpb.RegisterHealthServer(rpcServer, health.NewServer())
			address := grpcserver.Serve(t, rpcServer)
			for caller, client := range map[string]*peertls.ClientTLS{
				"certificate-less": {CAFile: ca.RootFile, ServerURI: peertls.PolicyControllerURI},
				"service SVID":     ca.IssueClientTLS(t, peertls.MCPEdgeURI, peertls.PolicyControllerURI),
			} {
				clientCredentials, err := client.Credentials()
				if err != nil {
					t.Fatal(err)
				}
				conn := grpcserver.NewClient(t, address, grpc.WithTransportCredentials(clientCredentials))
				if _, err := healthpb.NewHealthClient(conn).Check(context.Background(), &healthpb.HealthCheckRequest{}); err != nil {
					t.Errorf("%s caller refused: %v", caller, err)
				}
			}
		})
	}
}
