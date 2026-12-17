package main

import (
	"log/slog"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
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
	s := c.settings
	if s.GetRulesNamespace() != "file-rules" || s.GetAdminListenAddress() != "127.0.0.1:1111" ||
		s.GetDecisionBatchSize() != 100 || c.databaseURL != databaseURL ||
		s.GetIdleTimeoutSeconds() != 173 || s.GetReadHeaderTimeoutSeconds() != 19 ||
		!slices.Equal(s.GetAllowedServiceAccountNamespaces(), []string{"file-namespace"}) ||
		!slices.Equal(c.exemptNetworks, []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}) {
		t.Fatalf("unexpected config: %+v", c)
	}
}

func TestIgnoresRetiredSettings(t *testing.T) {
	for _, line := range []string{
		"resolve_workloads_via_policy_service: true\n", "listen_port: 8888\n", "database_url: postgresql://file@db/egress\n",
	} {
		c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+line))
		if err != nil || c.databaseURL != databaseURL {
			t.Fatalf("retired %q: database URL %q, %v", line, c.databaseURL, err)
		}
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
			"missing": "", "zero": "0", "negative": "-1", "fractional": "1.5", "too large": "2147483648",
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

const postgresLegacy = "postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout_seconds: 5\n  setup_timeout_seconds: 6\n  drain_grace_seconds: 3\n"

const postgresDurations = "postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout: 5s\n  setup_timeout: \"6s\"\n  drain_grace: 3.0s\n"

func TestDurationSettingsMatchLegacyNumbers(t *testing.T) {
	legacy := validSettings + postgresLegacy + "github_author_timeout_seconds: 4\ndecision_retention_days: 2\n"
	current := strings.NewReplacer(
		"idle_timeout_seconds: 173\n", "idle_timeout: 173s\n",
		"read_header_timeout_seconds: 19\n", "read_header_timeout: 19s\n",
	).Replace(validSettings) + postgresDurations + "github_author_timeout: 4s\ndecision_retention: 172800s\n"
	want := durations{
		idleTimeout: 173 * time.Second, readHeaderTimeout: 19 * time.Second,
		decisionRetention: 48 * time.Hour, postgresCancelTimeout: 5 * time.Second, postgresSetupTimeout: 6 * time.Second,
		postgresDrainGrace: 3 * time.Second,
	}
	for name, contents := range map[string]string{"legacy": legacy, "Duration": current} {
		c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.durations != want || c.githubAPI.authorTimeout != 4*time.Second {
			t.Fatalf("%s: durations %+v, GitHub author timeout %v; want %+v, 4s", name, c.durations, c.githubAPI.authorTimeout, want)
		}
	}
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings))
	if err != nil || c.durations.decisionRetention != 7*24*time.Hour || c.githubAPI.authorTimeout != 0 {
		t.Fatalf("defaults: %+v, %v", c.durations, err)
	}
}

func TestDurationSettingsRejectInvalidForms(t *testing.T) {
	for _, tc := range []struct {
		name, contents, rule string
	}{
		{"both forms", validSettings + "idle_timeout: 173s\n", "settings.idle_timeout_required"},
		{"neither form", strings.Replace(validSettings, "read_header_timeout_seconds: 19\n", "", 1), "settings.read_header_timeout_required"},
		{"both optional forms", validSettings + "decision_retention: 172800s\ndecision_retention_days: 2\n", "settings.decision_retention_once"},
		{"both postgres forms", validSettings + postgresLegacy + "  drain_grace: 3s\n", "postgres.drain_grace_required"},
		{"below range", validSettings + "decision_retention: 3600s\n", "duration.gte_lte"},
		{"zero", validSettings + "github_author_timeout: 0s\n", "duration.gt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, tc.contents))
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, tc.rule) {
				t.Fatalf("rule IDs %v, want %s", rules, tc.rule)
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the log_levels column once the field is reserved.
func TestLogLevelReadsEitherFormButNotBoth(t *testing.T) {
	withoutLevels := strings.Replace(validSettings, "log_levels:\n  root: INFO\n", "", 1)
	load := func(t *testing.T, contents string) (config, error) {
		t.Helper()
		return configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents))
	}
	for _, tc := range []struct {
		legacy, current string
		want            slog.Level
	}{
		{"DEBUG", "LOG_LEVEL_DEBUG", slog.LevelDebug},
		{"INFO", "LOG_LEVEL_INFO", slog.LevelInfo},
		{"WARNING", "LOG_LEVEL_WARNING", slog.LevelWarn},
		{"ERROR", "LOG_LEVEL_ERROR", slog.LevelError},
	} {
		for _, form := range []string{"log_levels:\n  root: " + tc.legacy + "\n", "log_level: " + tc.current + "\n"} {
			c, err := load(t, withoutLevels+form)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := logLevel(c.settings); err != nil || got != tc.want {
				t.Errorf("%q read as %v, %v; want %v", strings.TrimSpace(form), got, err, tc.want)
			}
		}
	}
	if got, err := logLevel(nil); err != nil || got != slog.LevelInfo {
		t.Errorf("absent settings read as %v, %v; want INFO", got, err)
	}
	for contents, rule := range map[string]string{
		validSettings + "log_level: LOG_LEVEL_DEBUG\n":       "message.oneof",
		withoutLevels + "log_level: 99\n":                    "enum.defined_only",
		withoutLevels + "log_level: LOG_LEVEL_UNSPECIFIED\n": "enum.not_in",
	} {
		_, err := load(t, contents)
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{rule}) {
			t.Errorf("violated rules %v, want [%s]", got, rule)
		}
	}
}

func TestPostgresSettingsAreOptionalButComplete(t *testing.T) {
	config, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig,
		environment(t, validSettings+"postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout_seconds: 5\n  setup_timeout_seconds: 5\n  drain_grace_seconds: 3\n"))
	postgres := config.settings.GetPostgres()
	if err != nil || postgres.GetCancelCapacity() != 10 || postgres.GetCancelWorkers() != 4 || postgres.GetSetupTimeoutSeconds() != 5 || postgres.GetDrainGraceSeconds() != 3 {
		t.Fatalf("valid PostgreSQL settings: %v, %v", postgres, err)
	}
	for _, block := range []string{
		"postgres: {}\n", "postgres:\n  cancel_capacity: 10\n",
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
	for _, value := range []string{"", "0", "17", "2.5"} {
		contents := settings
		if value != "" {
			contents += key + ": " + value + "\n"
		}
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("expected an error for %s with value %q, got %v", key, value, err)
		}
	}
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, settings+key+": 4\n"))
	if err != nil || c.settings.GetGithubStackPrLookupParallelism() != 4 {
		t.Fatalf("loadConfig parallelism = %d, %v; want 4", c.settings.GetGithubStackPrLookupParallelism(), err)
	}
}

// CLEANUP(added 2026-12-17): drop the legacy forms once github_api's old fields are reserved.
func TestGitHubAPIReadsEitherFormButNotBoth(t *testing.T) {
	load := func(t *testing.T, contents string) (config, error) {
		t.Helper()
		return configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+contents))
	}
	const legacyGate = "feature_gates:\n  github_api: true\ngithub_stack_pr_lookup_parallelism: 3\n"
	want := githubAPI{enabled: true, authorTimeout: 4 * time.Second, stackPRLookupParallelism: 3}
	for _, contents := range []string{
		legacyGate + "github_author_timeout_seconds: 4\n",
		legacyGate + "github_author_timeout: 4s\n",
		"github_api:\n  author_timeout: 4s\n  stack_pr_lookup_parallelism: 3\n",
	} {
		c, err := load(t, contents)
		if err != nil || c.githubAPI != want {
			t.Errorf("%q read as %+v, %v; want %+v", contents, c.githubAPI, err, want)
		}
	}
	for contents, want := range map[string]githubAPI{
		"":                    {},
		"feature_gates: {}\n": {},
		"github_api: {stack_pr_lookup_parallelism: 2}\n": {enabled: true, stackPRLookupParallelism: 2},
	} {
		if c, err := load(t, contents); err != nil || c.githubAPI != want {
			t.Errorf("%q read as %+v, %v; want %+v", contents, c.githubAPI, err, want)
		}
	}
	const current = "github_api: {stack_pr_lookup_parallelism: 2}\n"
	for contents, rule := range map[string]string{
		current + "feature_gates: {github_api: true}\ngithub_stack_pr_lookup_parallelism: 2\n": "settings.github_api_once",
		current + "github_author_timeout: 4s\n":                                                "settings.github_api_once",
		current + "github_author_timeout_seconds: 4\n":                                         "settings.github_api_once",
		current + "github_stack_pr_lookup_parallelism: 2\n":                                    "settings.github_api_once",
		"github_api: {}\n": "required",
		"github_api: {stack_pr_lookup_parallelism: 17}\n":                    "int32.gte_lte",
		"github_api: {stack_pr_lookup_parallelism: 2, author_timeout: 0s}\n": "duration.gt",
	} {
		_, err := load(t, contents)
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{rule}) {
			t.Errorf("%q violated rules %v, want [%s]", contents, got, rule)
		}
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
	if c.databaseURL != databaseURL {
		t.Fatalf("database URL = %q, want the explicit runtime Secret input", c.databaseURL)
	}
	if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings, databaseURLEnv+"=")); err == nil {
		t.Fatal("started without the explicit database Secret input")
	}
}

func TestErrorsNeverCarryTheDatabaseURL(t *testing.T) {
	invalid := []string{
		strings.Replace(validSettings, "log_levels:\n", "decision_batch_size: 0\nlog_levels:\n", 1),
		strings.Replace(validSettings, "idle_timeout_seconds: 173", "idle_timeout_seconds: 0", 1),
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
	if !c.adminGRPCEnabled() || !slices.Equal(c.settings.GetAdminGrpcServiceCallers(), []string{"spiffe://agentplane/actions"}) {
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
	if forward := c.settings.GetForward(); forward.GetListenAddress() != "127.0.0.1:5555" || forward.GetTls() == nil ||
		len(forward.GetAuth()) != 1 {
		t.Fatalf("unexpected SPIFFE-only forward listener: %v", forward)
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
		"missing auth mode": withForward(validSettings, strings.Replace(forwardSettings, "- mode: spiffe\n", "-\n", 1)),
		"unknown auth mode": withForward(validSettings, strings.Replace(forwardSettings, "mode: spiffe", "mode: unknown", 1)),
		"relative ca_file":  withForward(validSettings, strings.Replace(forwardSettings, "ca_file: /svid/ca.crt", "ca_file: svid/ca.crt", 1)),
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
	if server := c.settings.GetLocalApiServer(); server.GetHost() != "kubernetes.default.svc.test" || server.GetPort() != 443 ||
		server.GetTokenFile() != "/token" {
		t.Fatalf("local_api_server %v", server)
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

func TestPolicyServiceMustBeACompleteMutualTLSCallerAsTheProxy(t *testing.T) {
	configtest.CheckPolicyService(t, peertls.EgressProxyURI, peertls.MCPEdgeURI, func(t *testing.T, block string) (string, error) {
		settings := strings.Replace(validSettings, policyServiceSettings, block, 1)
		c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, settings))
		return c.settings.GetPolicyService().GetTarget(), err
	})
}
