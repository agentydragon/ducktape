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
	"github.com/agentydragon/ducktape/agentplane/protosettings/loglevel"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const databaseURL = "postgresql://user:never-print-this@db/egress"

const forwardSettings = `forward:
  listen_address: 127.0.0.1:5555
  tls:
    cert_file: /svid/tls.crt
    key_file: /svid/tls.key
  spiffe:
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

const upstreamPools = `upstream_pools:
  max_cached_upstreams: 2
  max_idle_per_upstream: 3
  idle_timeout: 45s
  tls_handshake_timeout: 7s
`

const databaseLimits = "database_operation_timeout: 0.250s\npgcancel_worker_limit: 32\n"

const decisionSettings = `decision_history_size: 5
decision_retention: 172800s
decision_queue_size: 6
decision_batch_size: 7
watch_write_timeout: 3s
`

const (
	queues        = "decision_watch_queues:\n  listener: 3\n  subscriber: 2\n  window_subscriber: 1\n"
	databasePool  = "database_pool: {max_open: 3, max_idle: 0}\n"
	validSettings = databasePool + queues + upstreamPools + databaseLimits + decisionSettings + `rules_namespace: file-rules
credentials_namespace: file-credentials
allowed_service_account_namespaces: [file-namespace]
idle_timeout: 173s
read_header_timeout: 19s
` + forwardSettings + `admin_listen_address: 127.0.0.1:1111
ca_cert: /ca.crt
ca_key: /ca.key
log_level: LOG_LEVEL_INFO
exempt_networks: [127.0.0.0/8]
` + policyServiceSettings
)

const inferenceSettings = `allowed_service_account_namespaces: [file-namespace]
litellm_url: http://127.0.0.1:8100
route_grants: {policy_namespace: test-policies, mode: ROUTE_GRANT_MODE_OBSERVE, max_body_bytes: 1048576}
forwarding:
  http_slots: 2
  slot_wait_timeout: 1s
  dial_timeout: 3s
  tls_handshake_timeout: 4s
  tcp_keep_alive: 15s
  write_timeout: 12s
  idle_conn_timeout: 16s
  max_idle_conns: 9
  max_idle_conns_per_host: 2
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
  spiffe:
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
		"AGENTPLANE_EGRESS_IDLE_TIMEOUT=0s",
		"AGENTPLANE_EGRESS_READ_HEADER_TIMEOUT=0s",
	)
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environ)
	if err != nil {
		t.Fatal(err)
	}
	s := c.settings
	if s.GetRulesNamespace() != "file-rules" || s.GetAdminListenAddress() != "127.0.0.1:1111" ||
		s.GetDecisionBatchSize() != 7 || c.databaseURL != databaseURL ||
		c.durations.idleTimeout != 173*time.Second || c.durations.readHeaderTimeout != 19*time.Second ||
		!slices.Equal(s.GetAllowedServiceAccountNamespaces(), []string{"file-namespace"}) ||
		!slices.Equal(c.exemptNetworks, []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}) {
		t.Fatalf("unexpected config: %+v", c)
	}
}

func TestDatabasePoolSettings(t *testing.T) {
	for _, pool := range []string{
		"{}", "{max_open: 4}", "{max_idle: 0}",
		"{max_open: 0, max_idle: 0}", "{max_open: 1025, max_idle: 0}",
		"{max_open: 1, max_idle: -1}", "{max_open: 1, max_idle: 2}",
	} {
		contents := strings.Replace(validSettings, databasePool, "database_pool: "+pool+"\n", 1)
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil {
			t.Errorf("accepted database_pool: %s", pool)
		}
	}
	contents := strings.Replace(validSettings, databasePool, "", 1)
	if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil {
		t.Error("accepted missing database_pool")
	}
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings))
	if err != nil {
		t.Fatal(err)
	}
	if pool := c.settings.GetDatabasePool(); pool.GetMaxOpen() != 3 || pool.GetMaxIdle() != 0 {
		t.Fatalf("unexpected pool: %v", pool)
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

func TestUpstreamPools(t *testing.T) {
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.upstreamPools; got.MaxCachedUpstreams != 2 || got.MaxIdlePerUpstream != 3 ||
		got.IdleTimeout != 45*time.Second || got.TLSHandshakeTimeout != 7*time.Second {
		t.Fatalf("unexpected upstream pools: %+v", got)
	}
	for _, invalid := range []string{
		"",
		strings.Replace(upstreamPools, "upstreams: 2", "upstreams: 0", 1),
		strings.Replace(upstreamPools, "upstream: 3", "upstream: -1", 1),
		strings.Replace(upstreamPools, "45s", "0s", 1),
		strings.Replace(upstreamPools, "7s", "-1s", 1),
		strings.Replace(upstreamPools, "  tls_handshake_timeout: 7s\n", "", 1),
	} {
		contents := strings.Replace(validSettings, upstreamPools, invalid, 1)
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil {
			t.Errorf("accepted invalid upstream_pools: %q", invalid)
		}
	}
}

func TestStalePolicyCutoff(t *testing.T) {
	for field, want := range map[string]time.Duration{
		"":                           5 * time.Minute,
		"stale_policy_cutoff: 43s\n": 43 * time.Second,
	} {
		c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+field))
		if err != nil {
			t.Fatal(err)
		}
		if c.durations.stalePolicyCutoff != want {
			t.Errorf("cutoff for %q: %v, want %v", field, c.durations.stalePolicyCutoff, want)
		}
	}
	for _, value := range []string{"0s", "-1s"} {
		contents := validSettings + "stale_policy_cutoff: " + value + "\n"
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents)); err == nil || !strings.Contains(err.Error(), "stale_policy_cutoff") {
			t.Errorf("expected cutoff error for %q, got %v", value, err)
		}
	}
}

func TestProxyTimeoutSettingsRequirePositiveDurations(t *testing.T) {
	for field, valid := range map[string]string{"idle_timeout": "173s", "read_header_timeout": "19s"} {
		for name, value := range map[string]string{"missing": "", "zero": "0s", "negative": "-1s", "not a duration": "173"} {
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

const postgresSettings = "postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout: 5s\n  setup_timeout: \"6s\"\n  drain_grace: 3.0s\n"

func TestDatabaseLimits(t *testing.T) {
	load := func(limits, postgres string) (config, error) {
		contents := strings.Replace(validSettings, databaseLimits, limits, 1) + postgres
		return configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents))
	}
	base, err := load(databaseLimits, postgresSettings)
	if err != nil || base.settings.GetPgcancelWorkerLimit() != 32 || base.durations.databaseOperationTimeout != 250*time.Millisecond {
		t.Fatalf("database limits: %v", err)
	}
	moreWorkers := strings.NewReplacer("capacity: 10", "capacity: 50", "workers: 4", "workers: 33").Replace(postgresSettings)
	custom, err := load("pgcancel_worker_limit: 33\ndatabase_operation_timeout: 1s\n", moreWorkers)
	if err != nil || custom.settings.GetPgcancelWorkerLimit() != 33 || custom.durations.databaseOperationTimeout != time.Second {
		t.Fatalf("custom database limits: %v", err)
	}
	for _, invalid := range []struct{ limits, postgres string }{
		{"database_operation_timeout: 0s\npgcancel_worker_limit: 32\n", ""},
		{"database_operation_timeout: -1s\npgcancel_worker_limit: 32\n", ""},
		{"database_operation_timeout: 1s\npgcancel_worker_limit: 0\n", ""},
		{"pgcancel_worker_limit: 32\n", ""},
		{"database_operation_timeout: 1s\n", ""},
		{"database_operation_timeout: 1s\npgcancel_worker_limit: 3\n", postgresSettings},
		{databaseLimits, moreWorkers},
	} {
		if _, err := load(invalid.limits, invalid.postgres); err == nil {
			t.Errorf("accepted invalid database limits: %+v", invalid)
		}
	}
}

func TestDurationSettings(t *testing.T) {
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+postgresSettings))
	want := durations{
		stalePolicyCutoff:        5 * time.Minute,
		databaseOperationTimeout: 250 * time.Millisecond,
		idleTimeout:              173 * time.Second, readHeaderTimeout: 19 * time.Second,
		decisionRetention: 48 * time.Hour, postgresCancelTimeout: 5 * time.Second, postgresSetupTimeout: 6 * time.Second,
		postgresDrainGrace: 3 * time.Second,
	}
	if err != nil || c.durations != want {
		t.Fatalf("durations %+v, %v; want %+v", c.durations, err, want)
	}
	c, err = configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings))
	if err != nil || c.durations.postgresDrainGrace != 0 {
		t.Fatalf("without postgres: %+v, %v", c.durations, err)
	}
}

func TestDurationSettingsRejectInvalidForms(t *testing.T) {
	for _, tc := range []struct {
		name, contents, rule string
	}{
		{"missing", strings.Replace(validSettings, "read_header_timeout: 19s\n", "", 1), "required"},
		{"missing postgres", validSettings + strings.Replace(postgresSettings, "  drain_grace: 3.0s\n", "", 1), "required"},
		{"below range", strings.Replace(validSettings, "decision_retention: 172800s\n", "decision_retention: 3600s\n", 1), "duration.gte_lte"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, tc.contents))
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, tc.rule) {
				t.Fatalf("rule IDs %v, want %s", rules, tc.rule)
			}
		})
	}
}

func TestLogLevel(t *testing.T) {
	withoutLevel := strings.Replace(validSettings, "log_level: LOG_LEVEL_INFO\n", "", 1)
	load := func(t *testing.T, contents string) (config, error) {
		t.Helper()
		return configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, contents))
	}
	for level, want := range map[string]slog.Level{
		"LOG_LEVEL_DEBUG": slog.LevelDebug, "LOG_LEVEL_INFO": slog.LevelInfo,
		"LOG_LEVEL_WARNING": slog.LevelWarn, "LOG_LEVEL_ERROR": slog.LevelError,
	} {
		c, err := load(t, withoutLevel+"log_level: "+level+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if got := loglevel.Slog(c.settings.GetLogLevel()); got != want {
			t.Errorf("%s read as %v, want %v", level, got, want)
		}
	}
	if c, err := load(t, withoutLevel); err != nil || loglevel.Slog(c.settings.GetLogLevel()) != slog.LevelInfo {
		t.Errorf("absent log level read as %v, %v; want INFO", loglevel.Slog(c.settings.GetLogLevel()), err)
	}
	for contents, rule := range map[string]string{
		withoutLevel + "log_level: 99\n":                    "enum.defined_only",
		withoutLevel + "log_level: LOG_LEVEL_UNSPECIFIED\n": "enum.not_in",
	} {
		_, err := load(t, contents)
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{rule}) {
			t.Errorf("violated rules %v, want [%s]", got, rule)
		}
	}
}

func TestPostgresSettingsAreOptionalButComplete(t *testing.T) {
	config, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig,
		environment(t, validSettings+"postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout: 5s\n  setup_timeout: 5s\n  drain_grace: 3s\n"))
	postgres := config.settings.GetPostgres()
	if err != nil || postgres.GetCancelCapacity() != 10 || postgres.GetCancelWorkers() != 4 || postgres.GetSetupTimeout().AsDuration() != 5*time.Second || postgres.GetDrainGrace().AsDuration() != 3*time.Second {
		t.Fatalf("valid PostgreSQL settings: %v, %v", postgres, err)
	}
	for _, block := range []string{
		"postgres: {}\n", "postgres:\n  cancel_capacity: 10\n",
		"postgres:\n  cancel_capacity: 10\n  cancel_workers: 1.5\n  cancel_timeout: 5s\n  setup_timeout: 5s\n  drain_grace: 3s\n",
		"postgres:\n  cancel_capacity: 10\n  cancel_workers: 33\n  cancel_timeout: 5s\n  setup_timeout: 5s\n  drain_grace: 3s\n",
		"postgres:\n  cancel_capacity: 2\n  cancel_workers: 3\n  cancel_timeout: 5s\n  setup_timeout: 5s\n  drain_grace: 3s\n",
		"postgres:\n  cancel_capacity: 10\n  cancel_workers: 4\n  cancel_timeout: 5s\n  setup_timeout: 0s\n  drain_grace: 3s\n",
	} {
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+block)); err == nil {
			t.Errorf("accepted incomplete PostgreSQL settings %q", block)
		}
	}
}

func TestGitHubAPI(t *testing.T) {
	load := func(t *testing.T, contents string) (config, error) {
		t.Helper()
		return configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings+contents))
	}
	for contents, want := range map[string]githubAPI{
		"":                    {},
		"feature_gates: {}\n": {},
		"github_api:\n  author_timeout: 4s\n  stack_pr_lookup_parallelism: 3\n": {
			enabled: true, authorTimeout: 4 * time.Second, stackPRLookupParallelism: 3,
		},
		"github_api: {stack_pr_lookup_parallelism: 2}\n": {enabled: true, stackPRLookupParallelism: 2},
	} {
		if c, err := load(t, contents); err != nil || c.githubAPI != want {
			t.Errorf("%q read as %+v, %v; want %+v", contents, c.githubAPI, err, want)
		}
	}
	for contents, rule := range map[string]string{
		"github_api: {}\n": "required",
		"github_api: {stack_pr_lookup_parallelism: 0}\n":                     "int32.gte_lte",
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
		strings.Replace(validSettings, "decision_batch_size: 7\n", "decision_batch_size: 0\n", 1),
		strings.Replace(validSettings, "idle_timeout: 173s", "idle_timeout: 0s", 1),
		strings.Replace(validSettings, "LOG_LEVEL_INFO", "LOG_LEVEL_TRACE", 1),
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
		"upstream_pools":                     strings.Replace(validSettings, upstreamPools, "", 1),
	}
	for _, line := range strings.SplitAfter(databaseLimits+decisionSettings, "\n") {
		if line != "" {
			missing[strings.SplitN(line, ":", 2)[0]] = strings.Replace(validSettings, line, "", 1)
		}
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
		forward.GetSpiffe() == nil {
		t.Fatalf("unexpected SPIFFE-only forward listener: %v", forward)
	}
	invalid := map[string]string{
		"missing listener": "",
		"no spiffe": withForward(validSettings, `forward:
  listen_address: 127.0.0.1:5555
  tls: {cert_file: /svid/tls.crt, key_file: /svid/tls.key}
`),
		"spiffe without tls": withForward(validSettings, `forward:
  listen_address: 127.0.0.1:5555
  spiffe: {ca_file: /svid/ca.crt}
`),
		"relative ca_file": withForward(validSettings, strings.Replace(forwardSettings, "ca_file: /svid/ca.crt", "ca_file: svid/ca.crt", 1)),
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

func TestDecisionWatchQueues(t *testing.T) {
	c, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, validSettings))
	if err != nil {
		t.Fatal(err)
	}
	q := c.settings.GetDecisionWatchQueues()
	if q.GetListener() != 3 || q.GetSubscriber() != 2 || q.GetWindowSubscriber() != 1 {
		t.Fatalf("unexpected decision watch queues: %v", q)
	}
	for _, invalid := range []string{
		"",
		strings.Replace(queues, "listener: 3", "listener: 0", 1),
		strings.Replace(queues, "subscriber: 2", "subscriber: -1", 1),
		strings.Replace(queues, "window_subscriber: 1", "window_subscriber: 1025", 1),
		strings.Replace(queues, "window_subscriber: 1", "", 1),
	} {
		if _, err := configtest.Load(t, "AGENTPLANE_EGRESS_", loadConfig, environment(t, strings.Replace(validSettings, queues, invalid, 1))); err == nil {
			t.Errorf("accepted invalid settings: %s", invalid)
		}
	}
}
