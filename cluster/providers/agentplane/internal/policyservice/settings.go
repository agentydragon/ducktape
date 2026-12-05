// Package policyservice holds what every kind of this provider shares: the settings file and the
// mutual-TLS connections to PolicyService and EnvironmentService.
package policyservice

import (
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
	// EnvironmentService, when set, is where EnvironmentTemplate declarations are written; without it the provider
	// does not reconcile them.
	EnvironmentService *Peer `yaml:"environment_service"`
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
	if err := s.PolicyService.validate("policy_service", peertls.PolicyControllerURI); err != nil {
		return Settings{}, err
	}
	if s.EnvironmentService != nil {
		if err := s.EnvironmentService.validate("environment_service", peertls.SandboxControllerURI); err != nil {
			return Settings{}, err
		}
	}
	return s, nil
}

func (p Peer) validate(field, server string) error {
	if strings.TrimSpace(p.Target) == "" {
		return fmt.Errorf("%s.target is required", field)
	}
	if err := p.TLS.ValidateCaller("", peertls.CrossplaneProviderAgentplaneURI); err != nil {
		return fmt.Errorf("%s.tls: %w", field, err)
	}
	if p.TLS.ServerURI != server {
		return fmt.Errorf("%s.tls.server_uri must be %q", field, server)
	}
	return nil
}

// Dial connects to the peer over mutual TLS with the provider's service SVID.
func (p Peer) Dial() (*grpc.ClientConn, error) {
	credentials, err := p.TLS.Credentials()
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(p.Target, grpc.WithTransportCredentials(credentials))
}
