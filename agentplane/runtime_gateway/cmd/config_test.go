package main

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// gatewaySettings is a valid settings file once gatewayTimeouts follow it.
const gatewaySettings = `rpc:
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

var gatewayTimeouts = map[string]string{
	"assignment_timeout": "30s", "runtime_heartbeat_timeout": "30s", "max_reconnect_delay": "5s",
	"environments_min_connect_timeout": "20s", "http_read_header_timeout": "10s", "shutdown_timeout": "5s",
}

func TestLoadConfigReadsRuntimeGatewaySettingsFile(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, gatewayTimeouts))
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
	for field := range gatewayTimeouts {
		for _, value := range []string{"0s", "-1s"} {
			timeouts := maps.Clone(gatewayTimeouts)
			timeouts[field] = value
			t.Setenv(configFileEnv, settingsFile(t, timeouts))
			if _, err := loadConfig(); err == nil {
				t.Errorf("accepted %s: %s", field, value)
			}
		}
	}
}

func settingsFile(t *testing.T, timeouts map[string]string) string {
	t.Helper()
	contents := gatewaySettings
	for field, value := range timeouts {
		contents += field + ": " + value + "\n"
	}
	return writeSettings(t, contents)
}

func writeSettings(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
