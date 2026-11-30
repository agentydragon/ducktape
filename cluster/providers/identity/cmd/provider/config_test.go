package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

const validConfig = `policy_service:
  target: policy-controller.fake-namespace.svc:8083
  tls:
    ca_file: /run/trust/ca.crt
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /run/tls/tls.crt
    key_file: /run/tls/tls.key
    client_uri: spiffe://agentplane/identity-provider
`

func load(t *testing.T, contents string) error {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(configFileEnv, path)
	_, err := loadConfig()
	return err
}

func TestLoadConfigAcceptsTheProviderServiceIdentity(t *testing.T) {
	if peertls.IdentityProviderURI != "spiffe://agentplane/identity-provider" {
		t.Fatalf("unexpected provider URI %q", peertls.IdentityProviderURI)
	}
	if err := load(t, validConfig); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfigRejectsAnotherServicesIdentity(t *testing.T) {
	if err := load(t, strings.Replace(validConfig, "identity-provider", "actions", 1)); err == nil {
		t.Fatal("accepted a client_uri that is not the provider's")
	}
}

func TestLoadConfigRejectsUnknownKeys(t *testing.T) {
	if err := load(t, validConfig+"extra: true\n"); err == nil {
		t.Fatal("accepted an unknown key")
	}
}

func TestLoadConfigRequiresTheFile(t *testing.T) {
	t.Setenv(configFileEnv, "")
	if _, err := loadConfig(); err == nil {
		t.Fatal("started without a settings file")
	}
}
