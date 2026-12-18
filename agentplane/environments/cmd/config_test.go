package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"google.golang.org/protobuf/proto"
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
runner_gateway_target: "environments.{namespace}.svc:8082"
identity_claims:
  mode: disabled
runner_security:
  mode: mtls
  tls:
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
	validSettings              = settingsWithoutRecordStore + recordStoreSettings
)

// settingsFile writes content as the settings file, and supplies the database URL a deployment's Secret holds.
func settingsFile(t *testing.T, content string) string {
	t.Helper()
	t.Setenv(databaseURLEnv, testDatabaseURL)
	return configtest.WriteSettings(t, content)
}

func TestLoadConfigReadsYAMLAndIgnoresPerSettingEnvironment(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings))
	for _, name := range []string{
		"NAMESPACE",
		"METRICS_BIND_ADDRESS",
		"HEALTH_PROBE_BIND_ADDRESS",
		"RUNNER_GATEWAY_TARGET",
		"RUNNER_SECURITY",
	} {
		t.Setenv("AGENTPLANE_SANDBOX_CONTROLLER_"+name, "from-environment")
	}

	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	want := &environmentsconfig.Settings{
		PolicyService:          c.settings.GetPolicyService(),
		IdentityClaims:         &environmentsconfig.IdentityClaims{Mode: proto.String("disabled")},
		Namespace:              proto.String("agentplane"),
		MetricsBindAddress:     proto.String(":9090"),
		HealthProbeBindAddress: proto.String(":9091"),
		RunnerGatewayTarget:    proto.String("environments.{namespace}.svc:8082"),
		RunnerGatewayTls: &peertlsconfig.ClientTLS{
			CaFile:    proto.String("/run/agentplane/workload-trust/ca.crt"),
			ServerUri: proto.String(peertls.SessionDispatcherURI),
			CertFile:  proto.String("/run/agentplane/sandbox-controller-client-tls/tls.crt"),
			KeyFile:   proto.String("/run/agentplane/sandbox-controller-client-tls/tls.key"),
			ClientUri: proto.String(peertls.SandboxControllerURI),
		},
		RecordStore: &environmentsconfig.RecordStore{DatabaseMaxConnections: proto.Int32(4)},
		RunnerSecurity: &peertlsconfig.Security{Mode: proto.String("mtls"), Tls: &peertlsconfig.TLS{
			CertFile: proto.String("/run/agentplane/sandbox-controller-client-tls/tls.crt"),
			KeyFile:  proto.String("/run/agentplane/sandbox-controller-client-tls/tls.key"),
			CaFile:   proto.String("/run/agentplane/workload-trust/ca.crt"),
		}},
	}
	if !proto.Equal(c.settings, want) || c.databaseURL != testDatabaseURL {
		t.Fatalf("unexpected settings: %v", c.settings)
	}
}

func TestLoadConfigRequiresConfigFilePath(t *testing.T) {
	t.Setenv(configFileEnv, " \t")
	if _, err := loadConfig(); err == nil {
		t.Fatal("started without a settings file path")
	}
}

func TestLoadConfigRejectsMissingFile(t *testing.T) {
	t.Setenv(configFileEnv, filepath.Join(t.TempDir(), "missing.yaml"))
	if _, err := loadConfig(); err == nil {
		t.Fatal("started without the required settings file")
	}
}

func TestBindAddressesDefaultWhenOmittedFromYAML(t *testing.T) {
	settings := strings.Replace(validSettings, "metrics_bind_address: \":9090\"\n", "", 1)
	settings = strings.Replace(settings, "health_probe_bind_address: \":9091\"\n", "", 1)
	t.Setenv(configFileEnv, settingsFile(t, settings))

	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetMetricsBindAddress() != ":8080" || c.settings.GetHealthProbeBindAddress() != ":8081" {
		t.Fatalf("bind address defaults were lost: %v", c.settings)
	}
}

func TestLoadConfigRejectsInvalidSettingsFiles(t *testing.T) {
	missing := map[string]string{
		"namespace":             "namespace: agentplane\n",
		"runner_gateway_target": "runner_gateway_target: \"environments.{namespace}.svc:8082\"\n",
		"runner_gateway_tls":    runnerGatewayTLSSettings,
		"identity_claims":       "identity_claims:\n  mode: disabled\n",
		"runner_security":       "runner_security:\n  mode: mtls\n  tls:\n    cert_file: /run/agentplane/sandbox-controller-client-tls/tls.crt\n    key_file: /run/agentplane/sandbox-controller-client-tls/tls.key\n    ca_file: /run/agentplane/workload-trust/ca.crt\n",
	}
	cases := map[string]string{
		"disabled with limits": strings.Replace(
			validSettings, "  mode: disabled\n", "  mode: disabled\n  sync_interval_s: 60\n", 1,
		),
		"enabled without limits": strings.Replace(
			validSettings, "  mode: disabled\n", "  mode: enabled\n", 1,
		),
		"enabled with one limit": strings.Replace(
			validSettings, "  mode: disabled\n", "  mode: enabled\n  request_timeout_s: 5\n", 1,
		),
		"unknown mode":       strings.Replace(validSettings, "  mode: disabled\n", "  mode: maybe\n", 1),
		"malformed YAML":     "namespace: [unclosed\n",
		"multiple documents": validSettings + "---\n{}\n",
		"empty metrics bind address": strings.Replace(
			validSettings, "metrics_bind_address: \":9090\"\n", "metrics_bind_address: \"\"\n", 1,
		),
		"empty health probe bind address": strings.Replace(
			validSettings, "health_probe_bind_address: \":9091\"\n", "health_probe_bind_address: \"\"\n", 1,
		),
		"missing runner security mode": strings.Replace(
			validSettings, "  mode: mtls\n", "", 1,
		),
		"incomplete runner security TLS": strings.Replace(
			validSettings, "    key_file: /run/agentplane/sandbox-controller-client-tls/tls.key\n", "", 1,
		),
	}
	for name, line := range missing {
		content := strings.Replace(validSettings, line, "", 1)
		if content == validSettings {
			t.Fatalf("test fixture no longer contains %s", name)
		}
		cases["missing "+name] = content
	}

	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, content))
			if _, err := loadConfig(); err == nil {
				t.Fatal("started with invalid settings")
			}
		})
	}
}

func TestRunnerGatewayCallerMustBeTheControllerSVID(t *testing.T) {
	for name, invalid := range map[string]string{
		"missing roots":  strings.Replace(validSettings, "  ca_file: /run/agentplane/workload-trust/ca.crt\n  server_uri:", "  server_uri:", 1),
		"missing server": strings.Replace(validSettings, "  server_uri: spiffe://agentplane/session-dispatcher\n", "", 1),
		"missing SVID":   strings.Replace(validSettings, "  client_uri: spiffe://agentplane/sandbox-controller\n", "", 1),
		"other role":     strings.Replace(validSettings, "client_uri: spiffe://agentplane/sandbox-controller", "client_uri: spiffe://agentplane/app", 1),
		"partial":        strings.Replace(validSettings, "  key_file: /run/agentplane/sandbox-controller-client-tls/tls.key\n  client_uri:", "  client_uri:", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if invalid == validSettings {
				t.Fatal("test fixture no longer contains the replaced setting")
			}
			t.Setenv(configFileEnv, settingsFile(t, invalid))
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted an invalid runner Gateway caller")
			}
		})
	}
}

const environmentServiceSettings = `environment_service:
  policy_namespace: test-policy
  rpc:
    listen_address: ":8082"
    tls:
      cert_file: /run/test/tls.crt
      key_file: /run/test/tls.key
    auth:
      - mode: spiffe
        ca_file: /run/test/ca.crt
  service_readers: [spiffe://agentplane/app]
  service_managers: [spiffe://agentplane/app]
  service_operators: [spiffe://agentplane/app]
  service_delegation:
    actors:
      - spiffe_id: spiffe://agentplane/actions
    methods: [/agentplane.environments.v1.EnvironmentService/ResumeEnvironment]
`

var policyServiceSettings = configtest.PolicyServiceSettings(peertls.SandboxControllerURI)

const environmentRuntimeProxySettings = `  runtime_proxy:
    runner_security:
      mode: insecure
`

func TestEnvironmentServiceIsOptInAndStrict(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings))
	c, err := loadConfig()
	if err != nil || c.settings.EnvironmentService != nil {
		t.Fatalf("existing settings enabled EnvironmentService: %v, %v", c.settings.GetEnvironmentService(), err)
	}
	t.Setenv(configFileEnv, settingsFile(t, validSettings+environmentServiceSettings))
	c, err = loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	service := c.settings.GetEnvironmentService()
	if service.GetRpc().GetListenAddress() != ":8082" || service.RuntimeProxy != nil ||
		len(service.GetServiceReaders()) != 1 || service.GetServiceReaders()[0] != peertls.AppURI {
		t.Fatalf("lost EnvironmentService peer roles: %v", service)
	}
	for name, invalid := range map[string]string{
		"incomplete":           "environment_service: {}\n",
		"unknown listener key": strings.Replace(environmentServiceSettings, "    listen_address:", "    misspelled_address:", 1),
		"wrong service role":   strings.Replace(environmentServiceSettings, "[spiffe://agentplane/app]", "[spiffe://agentplane/test-unknown]", 1),
		"foreign method":       strings.Replace(environmentServiceSettings, "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment", "/other.Service/Method", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, validSettings+invalid))
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted invalid EnvironmentService settings")
			}
		})
	}
}

func TestEnvironmentRuntimeProxyIsOptionalAndStrict(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings+environmentServiceSettings))
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetEnvironmentService().RuntimeProxy != nil {
		t.Fatalf("omitted runtime_proxy was populated: %v", c.settings.GetEnvironmentService().GetRuntimeProxy())
	}

	t.Setenv(configFileEnv, settingsFile(t, validSettings+environmentServiceSettings+environmentRuntimeProxySettings))
	c, err = loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	runtimeProxy := c.settings.GetEnvironmentService().GetRuntimeProxy()
	if runtimeProxy == nil ||
		runtimeProxy.GetRunnerSecurity().GetMode() != string(peertls.Insecure) || len(runtimeProxy.GetReaders()) != 0 ||
		len(runtimeProxy.GetSessionCallers()) != 0 || len(runtimeProxy.GetControllerCallers()) != 0 ||
		len(runtimeProxy.GetExecutorCallers()) != 0 {
		t.Fatalf("runtime_proxy defaults or settings were lost: %v", runtimeProxy)
	}

	invalid := map[string]string{
		"timeout before heartbeat": environmentRuntimeProxySettings + "    report_interval: 10s\n    report_timeout: 8s\n",
		"retention before timeout": environmentRuntimeProxySettings + "    report_retention: 15s\n",
		"missing runner security":  "  runtime_proxy:\n    readers: [spiffe://agentplane/app]\n",
		"invalid security mode":    strings.Replace(environmentRuntimeProxySettings, "      mode: insecure", "      mode: unknown", 1),
	}
	for _, field := range []string{"readers", "session_callers", "controller_callers", "executor_callers"} {
		invalid[field+" service ID"] = environmentRuntimeProxySettings + "    " + field + ": [spiffe://agentplane/unknown]\n"
	}
	for name, runtimeProxySettings := range invalid {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, validSettings+environmentServiceSettings+runtimeProxySettings))
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted invalid runtime_proxy settings")
			}
		})
	}
}

func TestPolicyServiceMustBeACompleteMutualTLSCallerAsTheController(t *testing.T) {
	load := func(t *testing.T, block string) (string, error) {
		t.Setenv(configFileEnv, settingsFile(t, settingsWithoutPolicyService+block+recordStoreSettings))
		c, err := loadConfig()
		return c.settings.GetPolicyService().GetTarget(), err
	}
	configtest.CheckPolicyService(t, peertls.SandboxControllerURI, peertls.AppURI, func(t *testing.T, block string) (string, error) {
		return load(t, environmentServiceSettings+block)
	})
	if _, err := load(t, ""); err == nil {
		t.Fatal("accepted missing policy_service with EnvironmentService disabled")
	}
	if target, err := load(t, policyServiceSettings); err != nil || target != "policy-controller:8443" {
		t.Fatalf("without EnvironmentService: target=%q error=%v", target, err)
	}
	if target, err := load(t, environmentServiceSettings+policyServiceSettings+"  future: true\n"); err != nil || target != "policy-controller:8443" {
		t.Fatalf("future policy_service setting: target=%q error=%v", target, err)
	}
}

func TestEnabledIdentityClaimsTakeBothLimits(t *testing.T) {
	for name, limits := range map[string]string{
		"legacy seconds": "  request_timeout_s: 5\n  sync_interval_s: 60\n",
		"Duration":       "  request_timeout: 5s\n  sync_interval: \"60s\"\n",
		"mixed":          "  request_timeout: 5.0s\n  sync_interval_s: 60\n",
	} {
		t.Run(name, func(t *testing.T) {
			settings := strings.Replace(validSettings, "  mode: disabled\n", "  mode: enabled\n"+limits, 1)
			t.Setenv(configFileEnv, settingsFile(t, settings))
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if requestTimeout, syncInterval, enabled, err := identityClaimsLimits(c.settings.GetIdentityClaims()); err != nil || !enabled || requestTimeout != 5*time.Second || syncInterval != time.Minute {
				t.Fatalf("identity claim limits = %v, %v, enabled %t, %v; want 5s, 1m, enabled", requestTimeout, syncInterval, enabled, err)
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the mode forms once mode is reserved.
func TestIdentityClaimsOneofReadsLikeTheModeString(t *testing.T) {
	for name, tc := range map[string]struct {
		claims  string
		enabled bool
	}{
		"enabled":       {"  enabled:\n    request_timeout: 5s\n    sync_interval: 60s\n", true},
		"mode enabled":  {"  mode: enabled\n  request_timeout: 5s\n  sync_interval: 60s\n", true},
		"disabled":      {"  disabled: {}\n", false},
		"mode disabled": {"  mode: disabled\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, strings.Replace(validSettings, "  mode: disabled\n", tc.claims, 1)))
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			requestTimeout, syncInterval, enabled, err := identityClaimsLimits(c.settings.GetIdentityClaims())
			if err != nil || enabled != tc.enabled || tc.enabled && (requestTimeout != 5*time.Second || syncInterval != time.Minute) {
				t.Fatalf("identity claims = %v, %v, enabled %t, %v; want enabled %t", requestTimeout, syncInterval, enabled, err, tc.enabled)
			}
		})
	}
}

func TestIdentityClaimsOneofRefusesBothFormsNeitherAndPartialLimits(t *testing.T) {
	for claims, rule := range map[string]string{
		"  mode: enabled\n  enabled:\n    request_timeout: 5s\n    sync_interval: 60s\n": "message.oneof",
		"  {}\n":                                "message.oneof",
		"  enabled:\n    request_timeout: 5s\n": "required",
		"  enabled:\n    request_timeout: 0s\n    sync_interval: 60s\n": "duration.gt",
		"  disabled: {}\n  sync_interval: 60s\n":                        "identity_claims.limits",
	} {
		t.Run(strings.TrimSpace(claims), func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, strings.Replace(validSettings, "  mode: disabled\n", claims, 1)))
			_, err := loadConfig()
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, rule) {
				t.Fatalf("rule IDs %v, want %s", rules, rule)
			}
		})
	}
}

func TestIdentityClaimsRejectInvalidDurationLimits(t *testing.T) {
	for name, claims := range map[string]string{
		"both forms":             "  mode: enabled\n  request_timeout: 5s\n  request_timeout_s: 5\n  sync_interval: 60s\n",
		"Duration when disabled": "  mode: disabled\n  sync_interval: 60s\n",
		"zero Duration":          "  mode: enabled\n  request_timeout: 0s\n  sync_interval: 60s\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, strings.Replace(validSettings, "  mode: disabled\n", claims, 1)))
			_, err := loadConfig()
			rule := "identity_claims.limits"
			if name == "zero Duration" {
				rule = "duration.gt"
			}
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, rule) {
				t.Fatalf("rule IDs %v, want %s", rules, rule)
			}
		})
	}
}

func TestDisabledIdentityClaimsNeverDialPolicyService(t *testing.T) {
	disabled := &environmentsconfig.IdentityClaims{Mode: proto.String("disabled")}
	owner, err := identityClaimsOwner(disabled, func() (identityclaims.Claims, error) {
		t.Fatal("a disabled identity_claims dialed PolicyService")
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if owner.Enabled() {
		t.Fatal("disabled identity_claims built an enabled owner")
	}
}

func TestRecordStoreTakesItsDatabaseURLAndConnectionLimit(t *testing.T) {
	const url = "postgres://test-user:never-print-this@test-postgres/other-environments"
	block := recordStoreSettings
	t.Setenv(configFileEnv, settingsFile(t, settingsWithoutRecordStore+block))
	t.Setenv(databaseURLEnv, url)
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetRecordStore().GetDatabaseMaxConnections() != 4 || c.databaseURL != url {
		t.Fatalf("record store = %v with URL %q", c.settings.GetRecordStore(), c.databaseURL)
	}
	writers := environmentServiceSettings + "  template_writers: [spiffe://agentplane/app]\n"
	t.Setenv(configFileEnv, settingsFile(t, settingsWithoutRecordStore+writers+block))
	if c, err := loadConfig(); err != nil || len(c.settings.GetEnvironmentService().GetTemplateWriters()) != 1 {
		t.Fatalf("template writers: %v, %v", c.settings.GetEnvironmentService(), err)
	}

	for name, settings := range map[string]struct {
		content, url string
	}{
		"no block":              {settingsWithoutRecordStore, url},
		"block without the URL": {settingsWithoutRecordStore + block, ""},
		"no connections":        {settingsWithoutRecordStore + strings.Replace(block, ": 4\n", ": 0\n", 1), url},
		"too many connections":  {settingsWithoutRecordStore + strings.Replace(block, ": 4\n", ": 101\n", 1), url},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, settings.content))
			t.Setenv(databaseURLEnv, settings.url)
			if _, err := loadConfig(); err == nil {
				t.Fatal("started with an inconsistent record_store")
			}
		})
	}
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings+"future_setting: {mode: future}\n"))
	if _, err := loadConfig(); err != nil {
		t.Fatal(err)
	}
}
