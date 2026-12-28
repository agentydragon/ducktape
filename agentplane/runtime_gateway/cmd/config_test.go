package main

import (
	"os"
	"path/filepath"
	"testing"
)

const validRuntimeGatewaySettings = `rpc:
  listen_address: ":8083"
  tls:
    cert_file: /run/tls/tls.crt
    key_file: /run/tls/tls.key
  spiffe:
    ca_file: /run/tls/ca.crt
environments_target: sessions.agentplane.svc:8080
environments_tls:
  ca_file: /run/tls/ca.crt
  server_uri: spiffe://agentplane/session-dispatcher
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
	if c.settings.GetRpc().GetListenAddress() != ":8083" || c.settings.GetEnvironmentsTarget() != "sessions.agentplane.svc:8080" ||
		c.settings.GetEnvironmentsTls().GetClientUri() != "spiffe://agentplane/runtime-proxy" {
		t.Fatalf("loaded unexpected Runtime gateway settings: %v", c.settings)
	}
}

func TestLoadConfigRequiresSettingsPathAndGatewaySettings(t *testing.T) {
	t.Setenv(configFileEnv, " \t")
	if _, err := loadConfig(); err == nil {
		t.Fatal("loaded without the settings path")
	}
	t.Setenv(configFileEnv, writeSettings(t, "{}"))
	if _, err := loadConfig(); err == nil {
		t.Fatal("loaded without runtime_gateway settings")
	}
	t.Setenv(configFileEnv, filepath.Join(t.TempDir(), "missing.yaml"))
	if _, err := loadConfig(); err == nil {
		t.Fatal("loaded a missing settings file")
	}
}

func TestInvalidTimeouts(t *testing.T) {
	for _, field := range []string{"environments_min_connect_timeout", "http_read_header_timeout", "shutdown_timeout"} {
		for _, value := range []string{"0s", "-1s"} {
			t.Setenv(configFileEnv, writeSettings(t, validRuntimeGatewaySettings+field+": "+value+"\n"))
			if _, err := loadConfig(); err == nil {
				t.Errorf("accepted %s: %s", field, value)
			}
		}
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
