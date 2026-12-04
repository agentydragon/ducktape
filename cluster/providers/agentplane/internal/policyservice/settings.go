// Package policyservice holds what every kind of this provider shares: the settings file and the
// mutual-TLS connection to PolicyService.
package policyservice

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
)

// ConfigFileEnv names the settings file, the provider's only bootstrap environment variable.
const ConfigFileEnv = "CROSSPLANE_PROVIDER_AGENTPLANE_CONFIG_FILE"

// Settings is the provider's complete deployment contract: the required YAML file, authored by
// `cluster/providers/agentplane/settings.py`. It has no environment overrides.
type Settings struct {
	StandingWorkloadRegistrations bool `yaml:"standing_workload_registrations"`
	PolicyService                 Peer `yaml:"policy_service"`
}

// Peer mirrors `identitycache.Peer`, which this binary cannot import: it would link the
// first-party Kubernetes client graph beside the provider's own.
type Peer struct {
	Target string            `yaml:"target"`
	TLS    peertls.ClientTLS `yaml:"tls"`
}

// Load reads and validates the settings file named by ConfigFileEnv.
func Load() (Settings, error) {
	path := os.Getenv(ConfigFileEnv)
	if strings.TrimSpace(path) == "" {
		return Settings{}, fmt.Errorf("%s is required", ConfigFileEnv)
	}
	var s Settings
	if err := configfile.DecodeKnownFieldsFile(path, &s); err != nil {
		return Settings{}, fmt.Errorf("read %s: %w", ConfigFileEnv, err)
	}
	return s, s.PolicyService.validate()
}

func (p Peer) validate() error {
	if strings.TrimSpace(p.Target) == "" {
		return errors.New("policy_service.target is required")
	}
	if err := p.TLS.ValidateCaller("", peertls.CrossplaneProviderAgentplaneURI); err != nil {
		return fmt.Errorf("policy_service.tls: %w", err)
	}
	if p.TLS.ServerURI != peertls.PolicyControllerURI {
		return fmt.Errorf("policy_service.tls.server_uri must be %q", peertls.PolicyControllerURI)
	}
	return nil
}

// Dial connects to PolicyService over mutual TLS with the provider's service SVID.
func (p Peer) Dial() (*grpc.ClientConn, error) {
	credentials, err := p.TLS.Credentials()
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(p.Target, grpc.WithTransportCredentials(credentials))
}
