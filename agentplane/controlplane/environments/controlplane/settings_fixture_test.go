package controlplane

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const runnerGatewayTLSSettings = `runner_gateway_tls:
  ca_file: /run/agentplane/workload-trust/ca.crt
  server_uri: spiffe://agentplane/session-dispatcher
  cert_file: /run/agentplane/sandbox-controller-client-tls/tls.crt
  key_file: /run/agentplane/sandbox-controller-client-tls/tls.key
  client_uri: spiffe://agentplane/sandbox-controller
`

const settingsWithoutPolicyService = `namespace: agentplane
metrics_bind_address: ":9090"
health_probe_bind_address: ":9091"
lifecycle_gateway_target: runtime-gateway:8443
pod_setup_config_map: test-pod-setup
pod_node_selector_allowlist: {}
runtime_watch_heartbeat_timeout: 1.5s
quiesce_timeout: 7s
identity_claims:
  disabled: {}
runner_security:
  mtls:
    cert_file: /run/agentplane/sandbox-controller-client-tls/tls.crt
    key_file: /run/agentplane/sandbox-controller-client-tls/tls.key
    ca_file: /run/agentplane/workload-trust/ca.crt
` + runnerGatewayTLSSettings

const (
	recordStoreSettings = "record_store:\n  database_max_connections: 4\n"
	testDatabaseURL     = "postgres://test-user:never-print-this@test-postgres/environments"
)

var (
	settingsWithoutRecordStore = settingsWithoutPolicyService + policyServiceSettings
	baseSettings               = settingsWithoutRecordStore + recordStoreSettings
	validSettings              = baseSettings + catalogSettings
)

// settingsFile writes content as the settings file.
func settingsFile(t *testing.T, content string) string {
	t.Helper()
	return configtest.WriteSettings(t, content)
}

var policyServiceSettings = configtest.PolicyServiceSettings(peertls.EnvironmentControllerURI)

const catalogSettings = `environment_service:
  environment_ownership_duration: 120s
  environment_writer_timeout: 45s
  minimum_idle_suspend_after: 60s
  policy_namespace: agentplane
  service_caller_methods:
    callers:
      spiffe://agentplane/app:
        methods: [/agentplane.environments.v1.EnvironmentService/ListEnvironments]
  runtime_catalog:
    models:
      models:
        - model: model-a
          display_name: Model A
          reasoning_efforts: [high]
      harnesses:
        HARNESS_CLAUDE: [model-a]
    typed_specs:
      workspace_root: /state/workspaces
      workspace_provenance: DEPLOYMENT_CONFIG
      workspace_root_enforced: false
      creates_missing_cwd: true
`
