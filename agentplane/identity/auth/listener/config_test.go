package listener

import (
	"context"
	"crypto/x509"
	"slices"
	"testing"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

func testListener() *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: new("127.0.0.1:8443"),
		Tls:           &listenerconfig.TLS{CertFile: new("/test/tls.crt"), KeyFile: new("/test/tls.key")},
	}
}

func TestSPIFFEAuthRead(t *testing.T) {
	settings := testListener()
	settings.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("/test/ca.crt")}
	if err := protovalidate.Validate(settings); err != nil {
		t.Fatal(err)
	}
	if got, want := listenerFiles(settings), (peertls.Config{CertFile: "/test/tls.crt", KeyFile: "/test/tls.key", CAFile: "/test/ca.crt"}); got != want {
		t.Errorf("read as %+v, want %+v", got, want)
	}
}

func TestSPIFFEAuthRefusesMissingOrIncompleteSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*listenerconfig.Listener)
		rules  []string
	}{
		"no spiffe": {func(*listenerconfig.Listener) {}, []string{"required"}},
		"no tls": {func(l *listenerconfig.Listener) {
			l.Tls = nil
			l.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("/test/ca.crt")}
		}, []string{"required"}},
		"spiffe without CA": {func(l *listenerconfig.Listener) {
			l.Spiffe = &listenerconfig.SpiffeAuth{}
		}, []string{"required"}},
		"relative CA": {func(l *listenerconfig.Listener) {
			l.Spiffe = &listenerconfig.SpiffeAuth{CaFile: new("test/ca.crt")}
		}, []string{"string.prefix"}},
	} {
		t.Run(name, func(t *testing.T) {
			settings := testListener()
			tc.change(settings)
			if rules := settingstest.RuleIDs(t, protovalidate.Validate(settings)); !slices.Equal(rules, tc.rules) {
				t.Errorf("violated rules %v, want %v", rules, tc.rules)
			}
		})
	}
}

// The MCP edge, Policy Controller and Sampler admit certificate-less callers (operator OIDC or bearer tokens)
// beside service SVIDs on one listener.
func TestServerCredentialsWithServicesAdmitCertificateLessAndServiceCallers(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	server := ca.IssueWithUsage(t, peertls.PolicyControllerURI, x509.ExtKeyUsageServerAuth)
	settings := &listenerconfig.Listener{
		ListenAddress: new("127.0.0.1:0"),
		Tls:           &listenerconfig.TLS{CertFile: new(server.CertFile), KeyFile: new(server.KeyFile)},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: new(ca.RootFile)},
	}
	serverCredentials, err := ServerCredentialsWithServices(settings, peertls.PolicyControllerURI)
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
}
