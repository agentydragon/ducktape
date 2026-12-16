// Package policyservice holds what every kind of this provider shares: the settings file (config.proto) and the
// mutual-TLS connections to PolicyService and EnvironmentService.
package policyservice

import (
	"fmt"
	"os"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/policyservice/policyserviceconfig"
	"google.golang.org/grpc"
)

// ConfigFileEnv names the settings file, the provider's only bootstrap environment variable.
const ConfigFileEnv = "CROSSPLANE_PROVIDER_AGENTPLANE_CONFIG_FILE"

// Load reads and validates the settings file named by ConfigFileEnv.
func Load() (*policyserviceconfig.Settings, error) {
	path := os.Getenv(ConfigFileEnv)
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%s is required", ConfigFileEnv)
	}
	settings := &policyserviceconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return nil, fmt.Errorf("read %s: %w", ConfigFileEnv, err)
	}
	return settings, nil
}

// Dial connects to target over mutual TLS with the provider's service SVID. The provider cannot use
// `identitycache.Peer.Dial`: importing identitycache would link the first-party Kubernetes client graph beside the
// provider's own.
func Dial(target string, tls *peertlsconfig.ClientTLS) (*grpc.ClientConn, error) {
	credentials, err := peertls.ClientTLSFromConfig(tls).Credentials()
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(target, grpc.WithTransportCredentials(credentials))
}
