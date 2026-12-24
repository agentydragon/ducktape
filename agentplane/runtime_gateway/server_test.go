package runtimegateway

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func validSettings() *environmentsconfig.RuntimeGatewaySettings {
	return &environmentsconfig.RuntimeGatewaySettings{
		Rpc: &listenerconfig.Listener{
			ListenAddress: proto.String(":8083"),
			Tls:           &listenerconfig.TLS{CertFile: proto.String("/run/tls/tls.crt"), KeyFile: proto.String("/run/tls/tls.key")},
			Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String("/run/tls/ca.crt")},
		},
		EnvironmentsTarget: proto.String("sessions.test.svc:8080"),
		EnvironmentsTls: &peertlsconfig.ClientTLS{
			CaFile: proto.String("/run/tls/ca.crt"), ServerUri: proto.String(peertls.SessionDispatcherURI),
			CertFile: proto.String("/run/tls/tls.crt"), KeyFile: proto.String("/run/tls/tls.key"),
			ClientUri: proto.String(peertls.RuntimeProxyURI),
		},
		RunnerSecurity: &peertlsconfig.Security{Transport: &peertlsconfig.Security_Mtls{Mtls: &peertlsconfig.TLS{
			CertFile: proto.String("/run/tls/tls.crt"), KeyFile: proto.String("/run/tls/tls.key"), CaFile: proto.String("/run/tls/ca.crt"),
		}}},
		MetricsBindAddress: proto.String(":8080"), HealthProbeBindAddress: proto.String(":8081"),
	}
}

func TestGatewayListenerRequiresRuntimeProxyCertificate(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	leaf := ca.Issue(t, peertls.RuntimeProxyURI)
	config := validSettings()
	config.Rpc.Tls = &listenerconfig.TLS{CertFile: &leaf.CertFile, KeyFile: &leaf.KeyFile}
	config.Rpc.Spiffe.CaFile = &leaf.CAFile
	config.EnvironmentsTls = peertlstesting.ClientTLSConfig(peertlstesting.ClientTLS(leaf, peertls.RuntimeProxyURI, peertls.SandboxControllerURI))
	config.RunnerSecurity.GetMtls().CertFile = &leaf.CertFile
	config.RunnerSecurity.GetMtls().KeyFile = &leaf.KeyFile
	config.RunnerSecurity.GetMtls().CaFile = &leaf.CAFile
	server, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer server.rpc.Stop()
	defer server.observer.Close()

	other := ca.Issue(t, peertls.SandboxControllerURI)
	config.Rpc.Tls = &listenerconfig.TLS{CertFile: &other.CertFile, KeyFile: &other.KeyFile}
	if _, err := New(config); err == nil {
		t.Fatal("gateway accepted a Sandbox Controller certificate on its listener")
	}
}

func TestSettingsDefaultWatchTimingAndRequireAuthenticatedPeers(t *testing.T) {
	config := validSettings()
	if err := protosettings.Validate(config); err != nil {
		t.Fatal(err)
	}
	got, err := validateSettings(config)
	if err != nil {
		t.Fatal(err)
	}
	if got.maxReconnectDelay != 5*time.Second || got.assignmentTimeout != 30*time.Second {
		t.Fatalf("watch timing defaults = %s and %s", got.maxReconnectDelay, got.assignmentTimeout)
	}
	if got.environmentsTLS.ClientURI != peertls.RuntimeProxyURI || got.runnerSecurity.Mode != peertls.MutualTLS {
		t.Fatalf("gateway peer identities were not retained: %+v", got)
	}
}

func TestSettingsRejectInsecureRuntimeAndWatchTiming(t *testing.T) {
	tests := map[string]func(*environmentsconfig.RuntimeGatewaySettings){
		"insecure runtime": func(s *environmentsconfig.RuntimeGatewaySettings) {
			s.RunnerSecurity = &peertlsconfig.Security{Transport: &peertlsconfig.Security_Insecure_{Insecure: &peertlsconfig.Security_Insecure{}}}
		},
		"wrong caller identity": func(s *environmentsconfig.RuntimeGatewaySettings) {
			s.EnvironmentsTls.ClientUri = proto.String(peertls.SandboxControllerURI)
		},
		"assignment timeout before interval": func(s *environmentsconfig.RuntimeGatewaySettings) {
			s.MaxReconnectDelay = durationpb.New(10 * time.Second)
			s.AssignmentTimeout = durationpb.New(5 * time.Second)
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			config := validSettings()
			change(config)
			if _, err := validateSettings(config); err == nil {
				t.Fatal("accepted invalid Runtime gateway settings")
			}
		})
	}
}
