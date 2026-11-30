package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
)

const configFileEnv = "IDENTITY_PROVIDER_CONFIG_FILE"

// config is the provider's complete deployment contract: the required YAML file, authored by
// `cluster/providers/identity/settings.py`. It has no environment overrides.
type config struct {
	PolicyService policyPeer `yaml:"policy_service"`
}

// policyPeer mirrors `identitycache.Peer`, which this binary cannot import: it would link the
// first-party Kubernetes client graph beside the provider's own.
type policyPeer struct {
	Target string            `yaml:"target"`
	TLS    peertls.ClientTLS `yaml:"tls"`
}

func loadConfig() (config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	var c config
	if err := configfile.DecodeKnownFieldsFile(path, &c); err != nil {
		return config{}, fmt.Errorf("read %s: %w", configFileEnv, err)
	}
	return c, c.PolicyService.validate()
}

func (p policyPeer) validate() error {
	if strings.TrimSpace(p.Target) == "" {
		return errors.New("policy_service.target is required")
	}
	if err := p.TLS.ValidateCaller("", peertls.IdentityProviderURI); err != nil {
		return fmt.Errorf("policy_service.tls: %w", err)
	}
	if p.TLS.ServerURI != peertls.PolicyControllerURI {
		return fmt.Errorf("policy_service.tls.server_uri must be %q", peertls.PolicyControllerURI)
	}
	return nil
}

// dial connects to PolicyService over mutual TLS with the provider's service SVID.
func (p policyPeer) dial() (*grpc.ClientConn, error) {
	credentials, err := p.TLS.Credentials()
	if err != nil {
		return nil, err
	}
	return grpc.NewClient(p.Target, grpc.WithTransportCredentials(credentials))
}
