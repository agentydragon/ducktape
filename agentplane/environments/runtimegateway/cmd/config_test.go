package main

import (
	"os"
	"path/filepath"
	"testing"
)

const validEnvironmentsSettings = `runner_gateway_tls:
  ca_file: /run/tls/ca.crt
  server_uri: spiffe://agentplane/sandbox-controller
  cert_file: /run/tls/tls.crt
  key_file: /run/tls/tls.key
  client_uri: spiffe://agentplane/sandbox-controller
runner_security:
  insecure: {}
policy_service:
  target: policy-controller.agentplane.svc:8443
  tls:
    ca_file: /run/tls/ca.crt
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /run/tls/tls.crt
    key_file: /run/tls/tls.key
    client_uri: spiffe://agentplane/sandbox-controller
identity_claims:
  mode: disabled
namespace: test-environments
runner_gateway_target: environments.agentplane.svc:8082
record_store:
  database_max_connections: 4
`

const validRuntimeGatewaySettings = validEnvironmentsSettings + `runtime_gateway:
  rpc:
    listen_address: ":8083"
    tls:
      cert_file: /run/tls/tls.crt
      key_file: /run/tls/tls.key
    spiffe:
      ca_file: /run/tls/ca.crt
  environments_target: environments.agentplane.svc:8082
  environments_tls:
    ca_file: /run/tls/ca.crt
    server_uri: spiffe://agentplane/sandbox-controller
    cert_file: /run/tls/tls.crt
    key_file: /run/tls/tls.key
    client_uri: spiffe://agentplane/runtime-proxy
  runner_security:
    mtls:
      cert_file: /run/tls/tls.crt
      key_file: /run/tls/tls.key
      ca_file: /run/tls/ca.crt
  metrics_bind_address: ":8080"
  health_probe_bind_address: ":8081"
`

func TestLoadConfigReadsRuntimeGatewaySettingsFile(t *testing.T) {
	t.Setenv(configFileEnv, writeSettings(t, validRuntimeGatewaySettings))
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetRpc().GetListenAddress() != ":8083" || c.settings.GetEnvironmentsTarget() != "environments.agentplane.svc:8082" ||
		c.settings.GetEnvironmentsTls().GetClientUri() != "spiffe://agentplane/runtime-proxy" {
		t.Fatalf("loaded unexpected Runtime gateway settings: %v", c.settings)
	}
}

func TestLoadConfigRequiresSettingsPathAndRuntimeGatewayBlock(t *testing.T) {
	t.Setenv(configFileEnv, " \t")
	if _, err := loadConfig(); err == nil {
		t.Fatal("loaded without the settings path")
	}
	t.Setenv(configFileEnv, writeSettings(t, validEnvironmentsSettings))
	if _, err := loadConfig(); err == nil {
		t.Fatal("loaded without runtime_gateway settings")
	}
	t.Setenv(configFileEnv, filepath.Join(t.TempDir(), "missing.yaml"))
	if _, err := loadConfig(); err == nil {
		t.Fatal("loaded a missing settings file")
	}
}

func writeSettings(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
