package policyservice

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const validConfig = `policy_service:
  target: policy-controller.fake-namespace.svc:8083
  tls:
    ca_file: /run/trust/ca.crt
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /run/tls/tls.crt
    key_file: /run/tls/tls.key
    client_uri: spiffe://agentplane/crossplane-provider-agentplane
`

func load(t *testing.T, contents string) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(ConfigFileEnv, path)
	_, err := Load()
	return err
}

func TestLoadAcceptsTheProviderServiceIdentity(t *testing.T) {
	if err := load(t, validConfig); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsAnotherServicesIdentity(t *testing.T) {
	if err := load(t, strings.Replace(validConfig, "crossplane-provider-agentplane", "actions", 1)); err == nil {
		t.Fatal("accepted a client_uri that is not the provider's")
	}
}

func TestLoadRequiresThePolicyController(t *testing.T) {
	if err := load(t, strings.Replace(validConfig, "agentplane/policy-controller", "agentplane/sandbox-controller", 1)); err == nil {
		t.Fatal("accepted a PolicyService peer that is not the Policy Controller")
	}
}

const environmentService = `environment_service:
  target: environments.fake-namespace.svc:8082
  tls:
    ca_file: /run/trust/ca.crt
    server_uri: spiffe://agentplane/sandbox-controller
    cert_file: /run/tls/tls.crt
    key_file: /run/tls/tls.key
    client_uri: spiffe://agentplane/crossplane-provider-agentplane
`

func TestLoadChecksTheEnvironmentServicePeer(t *testing.T) {
	if err := load(t, validConfig+environmentService); err != nil {
		t.Fatal(err)
	}
	if err := load(t, validConfig+strings.Replace(environmentService, "sandbox-controller", "session-dispatcher", 1)); err != nil {
		t.Fatal(err)
	}
	if err := load(t, validConfig+strings.Replace(environmentService, "sandbox-controller", "policy-controller", 1)); err == nil {
		t.Fatal("accepted an EnvironmentService peer that is not the Environment Controller")
	}
	if err := load(t, validConfig+strings.Replace(environmentService, "crossplane-provider-agentplane", "actions", 1)); err == nil {
		t.Fatal("accepted an EnvironmentService caller that is not the provider")
	}
}

func TestLoadIgnoresAdditions(t *testing.T) {
	if err := load(t, validConfig+"extra: true\n"); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRequiresTheFile(t *testing.T) {
	t.Setenv(ConfigFileEnv, "")
	if _, err := Load(); err == nil {
		t.Fatal("started without a settings file")
	}
}
