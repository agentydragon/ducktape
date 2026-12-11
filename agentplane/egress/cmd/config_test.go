package main

import (
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const databaseURL = "postgresql://user:never-print-this@db/egress"

const forwardSettings = `forward:
  listen_address: 127.0.0.1:5555
  tls:
    cert_file: /svid/tls.crt
    key_file: /svid/tls.key
  auth:
    - mode: spiffe
      ca_file: /svid/ca.crt
`

const policyServiceSettings = `policy_service:
  target: policy-controller:8443
  tls:
    ca_file: /etc/agentplane/tls/ca.crt
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /etc/agentplane/tls/tls.crt
    key_file: /etc/agentplane/tls/tls.key
    client_uri: spiffe://agentplane/egress-proxy
`

const validSettings = `rules_namespace: file-rules
credentials_namespace: file-credentials
allowed_service_account_namespaces: [file-namespace]
idle_timeout_seconds: 173
read_header_timeout_seconds: 19
` + forwardSettings + `admin_listen_address: 127.0.0.1:1111
ca_cert: /ca.crt
ca_key: /ca.key
log_levels:
  root: INFO
exempt_networks: [127.0.0.0/8]
` + policyServiceSettings

const inferenceSettings = `allowed_service_account_namespaces: [file-namespace]
litellm_url: http://127.0.0.1:8100
policy_service:
  target: policy-controller:8443
  tls:
    ca_file: /tls/ca
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /tls/tls.crt
    key_file: /tls/tls.key
    client_uri: spiffe://agentplane/llm-ingress
rpc:
  listen_address: 127.0.0.1:6060
  tls:
    cert_file: /tls/tls.crt
    key_file: /tls/tls.key
  auth:
    - mode: spiffe
      ca_file: /tls/ca
`

func clearRuntimeEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		configFileEnv, databaseURLEnv,
		"AGENTPLANE_LLM_INGRESS_CONFIG_FILE", "AGENTPLANE_LLM_INGRESS_LITELLM_KEY",
	} {
		value, set := os.LookupEnv(name)
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if set {
				_ = os.Setenv(name, value)
			} else {
				_ = os.Unsetenv(name)
			}
		})
	}
}

func environment(t *testing.T, contents string, extra ...string) []string {
	t.Helper()
	return append([]string{
		configFileEnv + "=" + configtest.WriteSettings(t, contents),
		databaseURLEnv + "=" + databaseURL,
	}, extra...)
}

func required(t *testing.T, extra ...string) []string {
	t.Helper()
	return environment(t, validSettings, extra...)
}

func withForward(contents, forward string) string {
	return strings.Replace(contents, forwardSettings, forward, 1)
}

func TestStaticSettingsComeOnlyFromFileAndDatabaseURLIsExplicit(t *testing.T) {
	environ := required(
		t,
		"AGENTPLANE_EGRESS_RULES_NAMESPACE=environment-rules",
		"AGENTPLANE_EGRESS_ADMIN_LISTEN_ADDRESS=127.0.0.1:9999",
		"AGENTPLANE_EGRESS_DECISION_BATCH_SIZE=0",
		"AGENTPLANE_EGRESS_IDLE_TIMEOUT_SECONDS=0",
		"AGENTPLANE_EGRESS_READ_HEADER_TIMEOUT_SECONDS=0",
	)
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environ)
	if err != nil {
		t.Fatal(err)
	}
	if c.RulesNamespace != "file-rules" || c.AdminListenAddress != "127.0.0.1:1111" ||
		c.DecisionBatchSize != 100 || c.DatabaseURL != databaseURL ||
		c.IdleTimeoutSeconds != 173 || c.ReadHeaderTimeoutSeconds != 19 ||
		!slices.Equal(c.AllowedServiceAccountNamespaces, []string{"file-namespace"}) ||
		!slices.Equal(c.ExemptNetworks, []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}) {
		t.Fatalf("unexpected config: %+v", c)
	}
}

func TestRejectsRetiredWorkloadReaderSetting(t *testing.T) {
	const key = "resolve_workloads_via_policy_service"
	for _, value := range []string{"true", "false"} {
		t.Run(value, func(t *testing.T) {
			_, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+key+": "+value+"\n"))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("expected the retired key to be refused, got %v", err)
			}
		})
	}
}

func TestRuntimeSettingsSelectTheConfiguredListeners(t *testing.T) {
	for _, test := range []struct {
		name              string
		egress, inference bool
	}{
		{name: "egress only", egress: true},
		{name: "inference only", inference: true},
		{name: "combined", egress: true, inference: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			clearRuntimeEnvironment(t)
			if test.egress {
				t.Setenv(configFileEnv, configtest.WriteSettings(t, validSettings))
				t.Setenv(databaseURLEnv, databaseURL)
			}
			if test.inference {
				t.Setenv("AGENTPLANE_LLM_INGRESS_CONFIG_FILE", configtest.WriteSettings(t, inferenceSettings))
				t.Setenv("AGENTPLANE_LLM_INGRESS_LITELLM_KEY", "test-provider-key")
			}
			c, inference, err := loadRuntimeSettings()
			if err != nil {
				t.Fatal(err)
			}
			if (c != nil) != test.egress || (inference != nil) != test.inference {
				t.Fatalf("loaded egress=%t inference=%t; want egress=%t inference=%t", c != nil, inference != nil, test.egress, test.inference)
			}
		})
	}
}

func TestRuntimeSettingsRequireAtLeastOneSettingsFile(t *testing.T) {
	clearRuntimeEnvironment(t)
	if _, _, err := loadRuntimeSettings(); err == nil || !strings.Contains(err.Error(), "AGENTPLANE_EGRESS_CONFIG_FILE") {
		t.Fatalf("expected a clear settings-file error, got %v", err)
	}
}

func TestProxyTimeoutSettingsRequirePositiveWholeSeconds(t *testing.T) {
	for field, valid := range map[string]string{
		"idle_timeout_seconds":        "173",
		"read_header_timeout_seconds": "19",
	} {
		for name, value := range map[string]string{
			"missing": "", "zero": "0", "negative": "-1", "fractional": "1.5", "too large": "9223372037",
		} {
			t.Run(field+"/"+name, func(t *testing.T) {
				replacement := ""
				if value != "" {
					replacement = field + ": " + value + "\n"
				}
				contents := strings.Replace(validSettings, field+": "+valid+"\n", replacement, 1)
				if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil || !strings.Contains(err.Error(), field) {
					t.Fatalf("expected an error for %s, got %v", field, err)
				}
			})
		}
	}
}

func TestPostgresSettingsAreOptionalButComplete(t *testing.T) {
	config, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig,
		environment(t, validSettings+"postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout_seconds: 5\n  setup_timeout_seconds: 5\n  drain_grace_seconds: 3\n"))
	if err != nil || config.Postgres == nil || config.Postgres.CancelCapacity != 10 || config.Postgres.CancelWorkers != 4 || config.Postgres.SetupTimeoutSeconds != 5 || config.Postgres.DrainGraceSeconds != 3 {
		t.Fatalf("valid PostgreSQL settings: %+v, %v", config.Postgres, err)
	}
	for _, block := range []string{
		"postgres: null\n", "postgres: {}\n", "postgres:\n  cancel_capacity: 10\n",
		"postgres:\n  cancel_capacity: 10\n  cancel_workers: 1.5\n  cancel_timeout_seconds: 5\n  setup_timeout_seconds: 5\n  drain_grace_seconds: 3\n",
		"postgres:\n  cancel_capacity: 10\n  cancel_workers: 33\n  cancel_timeout_seconds: 5\n  setup_timeout_seconds: 5\n  drain_grace_seconds: 3\n",
		"postgres:\n  cancel_capacity: 2\n  cancel_workers: 3\n  cancel_timeout_seconds: 5\n  setup_timeout_seconds: 5\n  drain_grace_seconds: 3\n",
		"postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout_seconds: 5\n  setup_timeout_seconds: 0\n  drain_grace_seconds: 3\n",
	} {
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+block)); err == nil {
			t.Errorf("accepted incomplete PostgreSQL settings %q", block)
		}
	}
}

func TestGitHubStackPRLookupParallelism(t *testing.T) {
	const key = "github_stack_pr_lookup_parallelism"
	const settings = validSettings + "feature_gates:\n  github_api: true\n"
	for _, value := range []string{"", "0", "17", "2.5", `"4"`} {
		contents := settings
		if value != "" {
			contents += key + ": " + value + "\n"
		}
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("expected an error for %s with value %q, got %v", key, value, err)
		}
	}
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, settings+key+": 4\n"))
	if err != nil || c.GitHubStackPRLookupParallelism != 4 {
		t.Fatalf("loadConfig parallelism = %d, %v; want 4", c.GitHubStackPRLookupParallelism, err)
	}
}

func TestConfigFileIsRequiredReadableAndSingleDocument(t *testing.T) {
	for name, environ := range map[string][]string{
		"missing": {databaseURLEnv + "=" + databaseURL},
		"blank":   {configFileEnv + "= ", databaseURLEnv + "=" + databaseURL},
		"unreadable": {
			configFileEnv + "=/missing/egress-settings.yaml",
			databaseURLEnv + "=" + databaseURL,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environ); err == nil {
				t.Fatal("loaded without a readable settings file")
			}
		})
	}
	if _, err := configtest.Load(
		t,
		"AGENTPLANE_EGRESS_",
		loadConfig,
		environment(t, validSettings+"---\nrules_namespace: second\n"),
	); err == nil {
		t.Fatal("accepted multiple YAML documents")
	}
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	unknown := []string{
		validSettings + "ignored: value\n",
		withForward(validSettings, strings.Replace(forwardSettings, "forward:\n", "forward:\n  ignored: value\n", 1)),
		withForward(validSettings, strings.Replace(forwardSettings, "    key_file: /svid/tls.key\n", "    key_file: /svid/tls.key\n    ignored: value\n", 1)),
	}
	for i, contents := range unknown {
		t.Run(string(rune('a'+i)), func(t *testing.T) {
			if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDatabaseURLComesOnlyFromTheExplicitSecretEnvironment(t *testing.T) {
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, required(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.DatabaseURL != databaseURL {
		t.Fatalf("database URL = %q, want the explicit runtime Secret input", c.DatabaseURL)
	}
	contents := strings.Replace(validSettings, "log_levels:\n", "database_url: "+databaseURL+"\nlog_levels:\n", 1)
	if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil {
		t.Fatal("accepted database_url from the settings file")
	}
	if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings, databaseURLEnv+"=")); err == nil {
		t.Fatal("started without the explicit database Secret input")
	}
}

func TestErrorsNeverCarryTheDatabaseURL(t *testing.T) {
	invalid := []string{
		strings.Replace(validSettings, "log_levels:\n", "decision_batch_size: 0\nlog_levels:\n", 1),
		validSettings + "listen_port: 8888\n",
		strings.Replace(validSettings, "root: INFO", "agentplane.other: INFO", 1),
		strings.Replace(validSettings, "127.0.0.0/8", "not-a-prefix", 1),
	}
	for i, contents := range invalid {
		_, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents))
		if err == nil {
			t.Fatalf("invalid configuration %d was accepted", i)
		}
		if strings.Contains(err.Error(), "never-print-this") {
			t.Fatalf("error carries the database URL: %v", err)
		}
	}
}

func TestRequiredStaticSettingsMustBePresent(t *testing.T) {
	missing := map[string]string{
		"rules_namespace":                    strings.Replace(validSettings, "rules_namespace: file-rules\n", "", 1),
		"credentials_namespace":              strings.Replace(validSettings, "credentials_namespace: file-credentials\n", "", 1),
		"allowed_service_account_namespaces": strings.Replace(validSettings, "allowed_service_account_namespaces: [file-namespace]\n", "", 1),
		"forward":                            withForward(validSettings, ""),
		"ca_cert":                            strings.Replace(validSettings, "ca_cert: /ca.crt\n", "", 1),
		"ca_key":                             strings.Replace(validSettings, "ca_key: /ca.key\n", "", 1),
		"policy_service":                     strings.Replace(validSettings, policyServiceSettings, "", 1),
	}
	for name, contents := range missing {
		t.Run(name, func(t *testing.T) {
			if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil {
				t.Fatal("started without a required static setting")
			}
		})
	}
}

func TestAllowedServiceAccountNamespacesMustBeUsable(t *testing.T) {
	for name, namespaces := range map[string]string{
		"empty list": `[]`, "empty entry": `[file-namespace, ""]`,
	} {
		t.Run(name, func(t *testing.T) {
			contents := strings.Replace(validSettings, "[file-namespace]", namespaces, 1)
			if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil {
				t.Fatal("ran with no usable workload namespace")
			}
		})
	}
}

func TestAdminGRPCIsOffUnlessItsSettingsAreSet(t *testing.T) {
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, required(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.adminGRPCEnabled() {
		t.Fatal("admin gRPC enabled without being configured")
	}
}

func TestAdminGRPCSettingsUseServiceCallers(t *testing.T) {
	contents := validSettings + "admin_grpc_service_callers: [spiffe://agentplane/actions]\n"
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents))
	if err != nil {
		t.Fatal(err)
	}
	if !c.adminGRPCEnabled() || !slices.Equal(c.AdminGRPCServiceCallers, []string{"spiffe://agentplane/actions"}) {
		t.Fatalf("unexpected file settings: %+v", c)
	}
	serviceOnly := validSettings + "admin_grpc_service_callers: [spiffe://agentplane/app]\n"
	if c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, serviceOnly)); err != nil || !c.adminGRPCEnabled() {
		t.Fatalf("service-only admin configuration: %+v, %v", c, err)
	}
	if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+"admin_grpc_service_callers: [spiffe://agentplane/agents/worker]\n")); err == nil {
		t.Fatal("accepted a non-service admin caller")
	}
}

func TestForwardListenerUsesOneExplicitSPIFFEAllowlist(t *testing.T) {
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, required(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.Forward.ListenAddress != "127.0.0.1:5555" || c.Forward.TLS == nil ||
		!c.Forward.HasSPIFFE() {
		t.Fatalf("unexpected SPIFFE-only forward listener: %+v", c.Forward)
	}
	invalid := map[string]string{
		"missing listener": "",
		"empty auth allowlist": withForward(validSettings, `forward:
  listen_address: 127.0.0.1:5555
  tls: {cert_file: /svid/tls.crt, key_file: /svid/tls.key}
  auth: []
`),
		"spiffe without tls": withForward(validSettings, `forward:
  listen_address: 127.0.0.1:5555
  auth:
    - mode: spiffe
      ca_file: /svid/ca.crt
`),
		"bearer beside spiffe": withForward(validSettings, `forward:
  listen_address: 127.0.0.1:5555
  tls: {cert_file: /svid/tls.crt, key_file: /svid/tls.key}
  auth:
    - mode: spiffe
      ca_file: /svid/ca.crt
    - mode: kubernetes_bearer
      audiences: [test-non-sandbox]
`),
		"missing auth mode":  withForward(validSettings, strings.Replace(forwardSettings, "- mode: spiffe\n", "-\n", 1)),
		"unknown auth mode":  withForward(validSettings, strings.Replace(forwardSettings, "mode: spiffe", "mode: unknown", 1)),
		"unknown auth field": withForward(validSettings, strings.Replace(forwardSettings, "ca_file: /svid/ca.crt", "ca_file: /svid/ca.crt\n      ignored: value", 1)),
	}
	for name, contents := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil {
				t.Fatal("accepted incomplete or invalid authentication configuration")
			}
		})
	}
}

func TestLocalAPIServerLoadsWholeOrNotAtAll(t *testing.T) {
	server := "local_api_server: {host: kubernetes.default.svc.test, port: 443, token_file: /token}\n"
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+server))
	if err != nil {
		t.Fatal(err)
	}
	if c.LocalAPIServer == nil || *c.LocalAPIServer != (apiServerConfig{Host: "kubernetes.default.svc.test", Port: 443, TokenFile: "/token"}) {
		t.Fatalf("local_api_server %+v", c.LocalAPIServer)
	}
	for _, partial := range []string{
		"local_api_server: {host: kubernetes.default.svc.test, port: 443}\n",
		"local_api_server: {port: 443, token_file: /token}\n",
		"local_api_server: {host: kubernetes.default.svc.test, token_file: /token}\n",
	} {
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+partial)); err == nil {
			t.Errorf("%q accepted", partial)
		}
	}
}

func TestAdminGRPCRequiresTLSAndSPIFFETrust(t *testing.T) {
	for _, forward := range []listener.Config{
		{},
		{TLS: &listener.TLS{CertFile: "cert", KeyFile: "key"}},
		{TLS: &listener.TLS{CertFile: "cert", KeyFile: "key"}, Auth: []*listener.SPIFFEAuth{nil}},
		{Auth: []*listener.SPIFFEAuth{{CAFile: "ca"}}},
	} {
		c := config{Forward: forward, AdminGRPCServiceCallers: []string{"spiffe://agentplane/app"}}
		if err := c.validateAdminGRPC(); err == nil {
			t.Fatalf("accepted admin listener without TLS and SPIFFE trust: %+v", forward)
		}
	}
}

func TestPolicyServiceMustBeACompleteMutualTLSCallerAsTheProxy(t *testing.T) {
	block := func(target, clientURI, serverURI string) string {
		return fmt.Sprintf(`policy_service:
  target: %q
  tls:
    ca_file: /etc/agentplane/tls/ca.crt
    server_uri: %s
    cert_file: /etc/agentplane/tls/tls.crt
    key_file: /etc/agentplane/tls/tls.key
    client_uri: %s
`, target, serverURI, clientURI)
	}
	proxy, policy := peertls.EgressProxyURI, peertls.PolicyControllerURI
	for _, tc := range []struct {
		name     string
		settings string
		valid    bool
	}{
		{"complete", block("policy-controller:8443", proxy, policy), true},
		{"no target", block("", proxy, policy), false},
		{"another caller identity", block("policy-controller:8443", peertls.MCPEdgeURI, policy), false},
		{"another server", block("policy-controller:8443", proxy, peertls.ActionsURI), false},
		{"no client SVID", "policy_service:\n  target: policy-controller:8443\n  tls:\n    ca_file: /etc/agentplane/tls/ca.crt\n    server_uri: " + policy + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, strings.Replace(validSettings, policyServiceSettings, tc.settings, 1)))
			if tc.valid && (err != nil || c.PolicyService.Target != "policy-controller:8443") {
				t.Fatalf("loadConfig = %+v, %v", c.PolicyService, err)
			}
			if !tc.valid && err == nil {
				t.Fatal("loadConfig accepted an incomplete policy_service")
			}
		})
	}
}
