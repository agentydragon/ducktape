package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/durations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"google.golang.org/protobuf/proto"
)

const (
	databaseURLEnv = settingPrefix + "DATABASE_URL=postgres://test-user:never-print-this@test-database/notifications"
	// webhookSecretEnv and privateKeyEnv are the runtime Secrets the deployment supplies explicitly.
	webhookSecretEnv = settingPrefix + "GITHUB__WEBHOOK_SECRET=never-print-this-test-webhook-secret"
	privateKeyEnv    = settingPrefix + "GITHUB__PRIVATE_KEY=never-print-this-test-private-key"
)

// requiredFile is a settings file with every setting that has no default and is not a Secret.
const requiredFile = `rpc:
  listen_address: 0.0.0.0:8080
  auth:
    - mode: spiffe
      ca_file: /test/ca.pem
  tls:
    cert_file: /test/tls.crt
    key_file: /test/tls.key
namespace: test-agentplane
actions:
  url: http://test-actions.invalid:8080
  tls:
    ca_file: /test/ca.pem
    server_uri: spiffe://agentplane/actions
    cert_file: /test/notifications.crt
    key_file: /test/notifications.key
    client_uri: spiffe://agentplane/notifications
session_dispatcher:
  target: test-dispatcher.invalid:8080
  tls:
    ca_file: /test/ca.pem
    server_uri: spiffe://agentplane/session-dispatcher
    cert_file: /test/notifications.crt
    key_file: /test/notifications.key
    client_uri: spiffe://agentplane/notifications
policy_service:
  target: test-policy.invalid:8443
  tls:
    ca_file: /test/ca.pem
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /test/notifications.crt
    key_file: /test/notifications.key
    client_uri: spiffe://agentplane/notifications
`

// deploymentFile is the settings file cluster/cdk8s/agentplane/notifications.py writes, in the keys it sets.
const deploymentFile = `rpc:
  listen_address: 0.0.0.0:8080
  auth:
    - mode: spiffe
      ca_file: /test/ca.pem
  tls:
    cert_file: /test/tls.crt
    key_file: /test/tls.key
namespace: test-agentplane
operator_reader_services: [spiffe://agentplane/app]
source_workers: 6
database_max_open: 20
database_max_idle: 0
actions:
  tls:
    ca_file: /test/ca.pem
    server_uri: spiffe://agentplane/actions
    cert_file: /test/notifications.crt
    key_file: /test/notifications.key
    client_uri: spiffe://agentplane/notifications
  url: https://test-actions.invalid:8080/
session_dispatcher:
  tls:
    ca_file: /test/ca.pem
    server_uri: spiffe://agentplane/session-dispatcher
    cert_file: /test/notifications.crt
    key_file: /test/notifications.key
    client_uri: spiffe://agentplane/notifications
  target: test-dispatcher.invalid:8080
policy_service:
  target: test-policy.invalid:8443
  tls:
    ca_file: /test/ca.pem
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /test/notifications.crt
    key_file: /test/notifications.key
    client_uri: spiffe://agentplane/notifications
github:
  fact_retention_hours: 85
  raw_body_retention_hours: 3
  app_id: 1234
  api_url: https://api.github.com/
  request_timeout_s: 5
  api_version: "2022-11-28"
  freshness_seconds: 600
  pr_repair_interval_seconds: 1200
  pr_api_requests_per_hour: 2400
  pr_api_request_burst: 24
  max_body_bytes: 1048576
  wake_mode: shadow
  async_receipts: true
  webhook_concurrency: 8
  webhook_queue_size: 16
  webhook_queue_wait_ms: 175
  webhook_timeout_ms: 9000
request_timeout_s: 15
`

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestPoolAndWorkerLimits(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	s := c.settings
	if err != nil || s.GetDatabaseMaxOpen() != 16 || s.GetDatabaseMaxIdle() != 8 || s.GetSourceWorkers() != 4 || s.GetGithub().GetWebhookQueueSize() != 0 {
		t.Fatalf("old deployment configuration defaults: %v", err)
	}
	for _, invalid := range []string{"source_workers: 0", "database_max_open: 0", "database_max_idle: 17", "database_max_idle: -1"} {
		if _, err := loadTestConfig(t, requiredFile+invalid+"\n"); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}

func TestTheSettingsTheDeploymentManifestsSetLoadWithTheirSecretsFromTheEnvironment(t *testing.T) {
	c, err := loadTestConfig(t, deploymentFile, webhookSecretEnv, privateKeyEnv)
	if err != nil {
		t.Fatal(err)
	}
	s, github := c.settings, c.settings.GetGithub()
	if c.databaseURL == "" || s.GetNamespace() != "test-agentplane" ||
		s.GetSourceWorkers() != 6 || s.GetDatabaseMaxOpen() != 20 || s.GetDatabaseMaxIdle() != 0 ||
		github.GetWebhookQueueSize() != 16 || github.GetWebhookQueueWaitMs() != 175 || github.GetWebhookTimeoutMs() != 9000 ||
		len(s.GetOperatorReaderServices()) != 1 || s.GetOperatorReaderServices()[0] != peertls.AppURI ||
		github.GetFactRetentionHours() != 85 || github.GetRawBodyRetentionHours() != 3 ||
		s.GetActions().GetUrl() != "https://test-actions.invalid:8080/" || s.GetSessionDispatcher().GetTarget() != "test-dispatcher.invalid:8080" ||
		s.GetRequestTimeoutS() != 15 || github.GetApiVersion() != "2022-11-28" {
		t.Errorf("settings were not read: %v", s)
	}
	if github.GetPrRepairIntervalSeconds() != 1200 || github.GetPrApiRequestsPerHour() != 2400 || github.GetPrApiRequestBurst() != 24 {
		t.Errorf("settings for periodic PR repair = %v", github)
	}
	if !c.githubEnabled() || !github.GetAsyncReceipts() || github.GetWakeMode() != "shadow" || github.GetAppId() != 1234 ||
		c.githubPrivateKey == "" || c.githubWebhookSecret == "" {
		t.Errorf("the GitHub App was not read from the file and the environment: %v", github)
	}
	if s.GetActions().GetTls().GetServerUri() != peertls.ActionsURI || s.GetActions().GetTls().GetClientUri() != peertls.NotificationsURI ||
		s.GetSessionDispatcher().GetTls().GetClientUri() != peertls.NotificationsURI ||
		s.GetRpc().GetTls() == nil || len(s.GetRpc().GetAuth()) != 1 {
		t.Errorf("the peer or listener TLS and authentication settings were not read: %v", s)
	}
}

func TestWhatADeploymentLeavesUnsetTakesItsDefault(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	s := c.settings
	if s.GetHost() != "0.0.0.0" || s.GetRpc().GetListenAddress() != "0.0.0.0:8080" || s.GetHttpPort() != 8081 {
		t.Errorf("listener or admission defaults: %v", s)
	}
	if quotas := c.quotas(); quotas.SessionsPerAccount != 64 || quotas.ActiveSubscriptionsPerSession != 64 {
		t.Errorf("quota defaults: %+v", quotas)
	}
	if github := s.GetGithub(); github.GetFactRetentionHours() != 168 || github.GetRawBodyRetentionHours() != 72 ||
		github.GetRetainFactsIndefinitely() || github.GetRetainRawBodiesIndefinitely() {
		t.Errorf("retention defaults: %v", github)
	}
	if s.GetSessionDispatcher().GetRequestTimeoutS() != 15 || s.GetActions().GetRequestTimeoutS() != 5 {
		t.Errorf("request timeout defaults: %v", s)
	}
	if c.githubEnabled() {
		t.Errorf("GitHub is on without a setting: %v", s.GetGithub())
	}
}

func TestStaticEnvironmentVariablesDoNotOverrideTheSettingsFile(t *testing.T) {
	c, err := loadTestConfig(t, strings.Replace(requiredFile, "0.0.0.0:8080", "127.0.0.1:9000", 1)+"github:\n  fact_retention_hours: 85\n",
		settingPrefix+"RPC__LISTEN_ADDRESS=127.0.0.1:9001", settingPrefix+"ACTIONS__REQUEST_TIMEOUT_S=1.5",
		settingPrefix+"GITHUB__FACT_RETENTION_HOURS=3")
	if err != nil {
		t.Fatal(err)
	}
	s := c.settings
	if s.GetRpc().GetListenAddress() != "127.0.0.1:9000" || s.GetActions().GetRequestTimeoutS() != 5 || s.GetGithub().GetFactRetentionHours() != 85 {
		t.Errorf("static settings were affected by environment variables: %v", s)
	}
}

func TestActionsURLDerivesItsGRPCTarget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		url    string
		target string
	}{
		{name: "HTTP with port", url: "http://actions.test:8080", target: "actions.test:8080"},
		{name: "HTTP normalizes scheme and port", url: "HTTP://actions.test:00080", target: "actions.test:80"},
		{name: "HTTP default port", url: "http://actions.test/", target: "actions.test:80"},
		{name: "HTTPS with port", url: "https://actions.test:8443", target: "actions.test:8443"},
		{name: "HTTPS default port", url: "https://actions.test", target: "actions.test:443"},
		{name: "IPv6", url: "http://[::1]:8080", target: "[::1]:8080"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, err := actionsEndpoint(tc.url)
			if err != nil {
				t.Fatal(err)
			}
			if target != tc.target {
				t.Errorf("target = %q, want %q", target, tc.target)
			}
		})
	}
}

func TestOutboundPeersRequireTheNotificationsSVID(t *testing.T) {
	file := requiredFile
	for name, invalid := range map[string]string{
		"no Actions TLS": strings.Replace(file, "  tls:\n    ca_file: /test/ca.pem\n    server_uri: spiffe://agentplane/actions\n"+
			"    cert_file: /test/notifications.crt\n    key_file: /test/notifications.key\n    client_uri: "+peertls.NotificationsURI+"\n", "", 1),
		"no Dispatcher client identity": strings.Replace(file, "spiffe://agentplane/session-dispatcher\n    cert_file: /test/notifications.crt\n    key_file: /test/notifications.key\n    client_uri: "+peertls.NotificationsURI+"\n",
			"spiffe://agentplane/session-dispatcher\n", 1),
		"a different client identity": strings.Replace(file, "spiffe://agentplane/session-dispatcher\n    cert_file: /test/notifications.crt\n    key_file: /test/notifications.key\n    client_uri: "+peertls.NotificationsURI,
			"spiffe://agentplane/session-dispatcher\n    cert_file: /test/notifications.crt\n    key_file: /test/notifications.key\n    client_uri: "+peertls.ActionsURI, 1),
		"another dispatcher server identity": strings.Replace(file, "server_uri: spiffe://agentplane/session-dispatcher", "server_uri: spiffe://agentplane/sandbox-controller", 1),
		"another Actions server identity":    strings.Replace(file, "server_uri: spiffe://agentplane/actions", "server_uri: spiffe://agentplane/session-dispatcher", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if invalid == file {
				t.Fatal("the edit did not apply")
			}
			if _, err := loadTestConfig(t, invalid); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestSettingsAreRefusedWithoutEchoingTheirValues(t *testing.T) {
	const githubApp = "github:\n  app_id: 1234\n"
	for name, tc := range map[string]struct {
		file    string
		environ []string
	}{
		"no namespace":               {file: strings.Replace(requiredFile, "namespace: test-agentplane\n", "", 1)},
		"no Actions URL":             {file: strings.Replace(requiredFile, "  url: http://test-actions.invalid:8080\n", "", 1)},
		"Actions URL path":           {file: strings.Replace(requiredFile, "http://test-actions.invalid:8080", "http://test-actions.invalid:8080/v1", 1)},
		"Actions URL query":          {file: strings.Replace(requiredFile, "http://test-actions.invalid:8080", "http://test-actions.invalid:8080?", 1)},
		"Actions URL credentials":    {file: strings.Replace(requiredFile, "http://test-actions.invalid:8080", "http://test-user@actions.invalid:8080", 1)},
		"Actions URL invalid port":   {file: strings.Replace(requiredFile, "http://test-actions.invalid:8080", "http://test-actions.invalid:70000", 1)},
		"no Dispatcher target":       {file: strings.Replace(requiredFile, "  target: test-dispatcher.invalid:8080\n", "", 1)},
		"HTTP port out of range":     {file: requiredFile + "http_port: 70000\n"},
		"quota of none":              {file: requiredFile + "quotas:\n  sessions_per_account: 0\n"},
		"Action timeout of none":     {file: requiredFile + "actions:\n  request_timeout_s: 0\n"},
		"GitHub App without secrets": {file: requiredFile + githubApp},
		"GitHub secrets without a static App setting": {
			file: requiredFile, environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"short webhook secret": {
			file: requiredFile + githubApp, environ: []string{settingPrefix + "GITHUB__WEBHOOK_SECRET=never-print-me", privateKeyEnv},
		},
		"GitHub App setting without app_id": {file: requiredFile + "github:\n  wake_mode: shadow\n"},
		"unknown wake mode":                 {file: requiredFile + githubApp + "  wake_mode: typo\n"},
		"GitHub API URL credentials": {
			file: requiredFile + githubApp + "  api_url: https://user:never-print-this@github.test\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"GitHub API URL query": {
			file: requiredFile + githubApp + "  api_url: https://github.test?token=never-print-this\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"GitHub API URL fragment": {
			file: requiredFile + githubApp + "  api_url: https://github.test#\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"GitHub API URL scheme": {
			file: requiredFile + githubApp + "  api_url: ftp://github.test\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"GitHub API version that is not a day": {
			file: requiredFile + githubApp + "  api_version: \"2022-02-30\"\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"unpadded GitHub API version": {
			file: requiredFile + githubApp + "  api_version: \"2022-2-3\"\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"GitHub repair before cache expiry": {
			file: requiredFile + githubApp + "  pr_repair_interval_seconds: 599\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"GitHub webhook without time for commit": {
			file: requiredFile + githubApp + "  webhook_queue_wait_ms: 10000\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
		"GitHub body limit too small": {
			file: requiredFile + githubApp + "  max_body_bytes: 1023\n", environ: []string{webhookSecretEnv, privateKeyEnv},
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestConfig(t, tc.file, tc.environ...)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), "never-print") {
				t.Errorf("the error carries a secret: %v", err)
			}
		})
	}
	if _, err := loadTestConfig(t, requiredFile, settingPrefix+"DATABASE_URL="); err == nil {
		t.Error("accepted without a database URL")
	}
}

func TestTheGitHubAppAcceptsItsBoundsWithSecretsFromTheEnvironment(t *testing.T) {
	for name, settings := range map[string]string{
		"defaults":                       "",
		"a path prefix and plain HTTP":   "  api_url: http://github.test/api/v3\n",
		"the lowest bounds":              "  freshness_seconds: 60\n  max_body_bytes: 1024\n  webhook_concurrency: 1\n",
		"the highest bounds":             "  freshness_seconds: 3600\n  max_body_bytes: 26214400\n  webhook_concurrency: 64\n",
		"a repair interval at freshness": "  freshness_seconds: 900\n  pr_repair_interval_seconds: 900\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+"github:\n  app_id: 1234\n"+settings, webhookSecretEnv, privateKeyEnv); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the flat forms once the flat App fields are reserved.
func TestGitHubAppReadsLikeTheFlatFields(t *testing.T) {
	load := func(github string) *notificationconfig.GitHubApp {
		t.Helper()
		c, err := loadTestConfig(t, requiredFile+"github:\n"+github, webhookSecretEnv, privateKeyEnv)
		if err != nil || !c.githubEnabled() {
			t.Fatalf("%q: enabled %t, %v", github, c.githubEnabled(), err)
		}
		return c.githubApp
	}
	flat := load(`  app_id: 1234
  async_receipts: true
  wake_mode: shadow
  api_url: http://github.test/api/v3
  request_timeout_s: 7
  api_version: "2023-01-01"
  freshness_seconds: 900
  pr_repair_interval_seconds: 1200
  pr_api_requests_per_hour: 2400
  pr_api_request_burst: 24
  max_body_bytes: 2048
  webhook_concurrency: 4
  webhook_queue_size: 16
  webhook_queue_wait_ms: 175
  webhook_timeout_ms: 9000
`)
	nested := load(`  app:
    app_id: 1234
    async_receipts: true
    wake_policy: WAKE_MODE_SHADOW
    api_url: http://github.test/api/v3
    request_timeout: 7s
    api_version: "2023-01-01"
    freshness: 900s
    pr_repair_interval: 1200s
    pr_api_requests_per_hour: 2400
    pr_api_request_burst: 24
    max_body_bytes: 2048
    webhook_concurrency: 4
    webhook_queue_size: 16
    webhook_queue_wait: 0.175s
    webhook_timeout: 9s
`)
	if !proto.Equal(flat, nested) {
		t.Errorf("flat fields read as %v, app as %v", flat, nested)
	}
	// What each App reader sees, defaults applied.
	effective := func(app *notificationconfig.GitHubApp) []any {
		return []any{
			app.GetAppId(), app.GetAsyncReceipts(), wakeMode(app), app.GetApiUrl(), durations.AppRequestTimeout(app),
			app.GetApiVersion(), durations.AppFreshness(app), durations.AppPRRepairInterval(app), app.GetPrApiRequestsPerHour(),
			app.GetPrApiRequestBurst(), app.GetMaxBodyBytes(), app.GetWebhookConcurrency(), app.GetWebhookQueueSize(),
			durations.AppWebhookQueueWait(app), durations.AppWebhookTimeout(app),
		}
	}
	defaults := []any{
		int32(1234), false, "app", "https://api.github.com", 5 * time.Second, "2022-11-28", 600 * time.Second, 600 * time.Second,
		int32(3600), int32(32), int32(1048576), int32(8), int32(0), 250 * time.Millisecond, 10 * time.Second,
	}
	for _, github := range []string{"  app_id: 1234\n", "  app: {app_id: 1234}\n"} {
		if got := effective(load(github)); !slices.Equal(got, defaults) {
			t.Errorf("%q read as %v, want defaults %v", github, got, defaults)
		}
	}
	if got := durations.AppPRRepairInterval(load("  app: {app_id: 1234, freshness: 900s}\n")); got != 900*time.Second {
		t.Errorf("an absent pr_repair_interval read as %v, want freshness", got)
	}
}

func TestGitHubAppRules(t *testing.T) {
	for github, rules := range map[string][]string{
		"  app: {app_id: 1234}\n  app_id: 1234\n":                              {"message.oneof"},
		"  app: {app_id: 1234}\n  max_body_bytes: 2048\n":                      {"github.app_id"},
		"  app: {async_receipts: true}\n":                                      {"required"},
		"  app: {app_id: 1234, freshness: 900s, pr_repair_interval: 600s}\n":   {"github_app.pr_repair_interval"},
		"  app: {app_id: 1234, webhook_queue_wait: 5s, webhook_timeout: 5s}\n": {"github_app.webhook_deadlines"},
		"  app: {app_id: 1234, webhook_queue_wait: 10s}\n":                     {"github_app.webhook_deadlines"},
		"  app: {app_id: 1234, max_body_bytes: 1023}\n":                        {"int32.gte_lte"},
		"  app: {app_id: 1234, wake_policy: WAKE_MODE_UNSPECIFIED}\n":          {"enum.not_in"},
	} {
		// loadConfig redacts the violations, so check the file against the schema directly.
		err := protosettings.Load(configtest.WriteSettings(t, requiredFile+"github:\n"+github), &notificationconfig.Settings{})
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, rules) {
			t.Errorf("%q violated rules %v, want %v", github, got, rules)
		}
	}
	// The App's Go checks apply to app as they did to the flat fields.
	for _, github := range []string{"  app: {app_id: 1234, api_url: \"ftp://github.test\"}\n", "  app: {app_id: 1234, api_version: \"2022-13-01\"}\n"} {
		if _, err := loadTestConfig(t, requiredFile+"github:\n"+github, webhookSecretEnv, privateKeyEnv); err == nil {
			t.Errorf("accepted %q", github)
		}
	}
	if _, err := loadTestConfig(t, requiredFile+"github:\n  app: {app_id: 1234}\n"); err == nil {
		t.Error("accepted app without the App's Secrets")
	}
}

// CLEANUP(added 2026-12-17): drop the wake_mode forms once the field is reserved.
func TestWakeModeReadsEitherFormButNotBoth(t *testing.T) {
	github := func(fields string) string { return requiredFile + "github:\n  app_id: 1234\n" + fields }
	for _, tc := range []struct{ legacy, policy string }{
		{"app", "WAKE_MODE_APP"}, {"shadow", "WAKE_MODE_SHADOW"}, {"targeted", "WAKE_MODE_TARGETED"},
	} {
		for _, form := range []string{"  wake_mode: " + tc.legacy + "\n", "  wake_policy: " + tc.policy + "\n"} {
			c, err := loadTestConfig(t, github(form), webhookSecretEnv, privateKeyEnv)
			if err != nil {
				t.Fatal(err)
			}
			if got := wakeMode(c.githubApp); got != tc.legacy {
				t.Errorf("%q read as %q, want %q", strings.TrimSpace(form), got, tc.legacy)
			}
		}
	}
	c, err := loadTestConfig(t, github(""), webhookSecretEnv, privateKeyEnv)
	if err != nil || wakeMode(c.githubApp) != "app" {
		t.Errorf("absent wake mode read as %q, %v; want app", wakeMode(c.githubApp), err)
	}
	for fields, rules := range map[string][]string{
		github("  wake_mode: app\n  wake_policy: WAKE_MODE_APP\n"):    {"message.oneof"},
		github("  wake_policy: 99\n"):                                 {"enum.defined_only"},
		github("  wake_policy: WAKE_MODE_UNSPECIFIED\n"):              {"enum.not_in"},
		requiredFile + "github:\n  wake_policy: WAKE_MODE_TARGETED\n": {"github.app_id"},
	} {
		// loadConfig redacts the violations, so check the file against the schema directly.
		err := protosettings.Load(configtest.WriteSettings(t, fields), &notificationconfig.Settings{})
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, rules) {
			t.Errorf("%q violated rules %v, want %v", fields, got, rules)
		}
	}
}

func TestSecretsAreNotDecodedFromTheSettingsFile(t *testing.T) {
	for name, file := range map[string]string{
		"database URL": requiredFile + "database_url: postgres://test-user:never-print-this@test-database/notifications\n",
		"GitHub App Secrets": requiredFile + "github:\n  app_id: 1234\n  private_key: never-print-me\n" +
			"  webhook_secret: never-print-this-test-webhook-secret\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := configtest.WriteSettings(t, file)
			_, err := configtest.Load(t, settingPrefix, loadConfig, []string{settingPrefix + "CONFIG_FILE=" + path})
			if err == nil {
				t.Fatal("took a Secret from the settings file")
			}
			if strings.Contains(err.Error(), "never-print") {
				t.Errorf("the error carries a secret: %v", err)
			}
		})
	}
}

func TestSettingsFilePathIsRequiredAndMustBeReadable(t *testing.T) {
	t.Run("missing path", func(t *testing.T) {
		_, err := configtest.Load(t, settingPrefix, loadConfig, []string{databaseURLEnv})
		if err == nil {
			t.Fatal("accepted without a settings file path")
		}
	})
	t.Run("unreadable file", func(t *testing.T) {
		_, err := configtest.Load(t, settingPrefix, loadConfig,
			[]string{settingPrefix + "CONFIG_FILE=/this/path/does/not/exist/settings.yaml", databaseURLEnv})
		if err == nil {
			t.Fatal("accepted an unreadable settings file")
		}
	})
	t.Run("multiple documents", func(t *testing.T) {
		_, err := loadTestConfig(t, requiredFile+"---\nnamespace: second\n")
		if err == nil {
			t.Fatal("accepted multiple YAML documents")
		}
	})
}

func TestGitHubRetentionWindows(t *testing.T) {
	for _, tc := range []struct {
		name, github          string
		valid                 bool
		keepFacts, keepBodies bool
		factsHours, bodyHours int32
	}{
		{name: "zero body with finite facts", github: "  fact_retention_hours: 1\n  raw_body_retention_hours: 0\n", valid: true, factsHours: 1},
		{name: "body longer than facts", github: "  fact_retention_hours: 1\n  raw_body_retention_hours: 2\n"},
		{name: "default body longer than facts", github: "  fact_retention_hours: 71\n"},
		{name: "indefinite body and facts", github: "  retain_facts_indefinitely: true\n  retain_raw_bodies_indefinitely: true\n", valid: true, keepFacts: true, keepBodies: true},
		{name: "indefinite body with finite facts", github: "  retain_raw_bodies_indefinitely: true\n"},
		{name: "finite body with indefinite facts", github: "  retain_facts_indefinitely: true\n", valid: true, keepFacts: true, bodyHours: 72},
		{name: "indefinite facts and fact hours", github: "  retain_facts_indefinitely: true\n  fact_retention_hours: 7\n"},
		{name: "indefinite bodies and body hours", github: "  retain_facts_indefinitely: true\n  retain_raw_bodies_indefinitely: true\n  raw_body_retention_hours: 7\n"},
		{name: "zero facts", github: "  fact_retention_hours: 0\n"},
		{name: "excessive facts", github: "  fact_retention_hours: 87601\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadTestConfig(t, requiredFile+"github:\n"+tc.github)
			if (err == nil) != tc.valid {
				t.Fatalf("loadTestConfig() error = %v, valid = %v", err, tc.valid)
			}
			if err != nil {
				return
			}
			if c.githubEnabled() {
				t.Fatal("retention enabled GitHub ingestion")
			}
			github := c.settings.GetGithub()
			if github.GetRetainFactsIndefinitely() != tc.keepFacts || github.GetRetainRawBodiesIndefinitely() != tc.keepBodies ||
				(!tc.keepFacts && github.GetFactRetentionHours() != tc.factsHours) || (!tc.keepBodies && github.GetRawBodyRetentionHours() != tc.bodyHours) {
				t.Fatalf("retention = %v", github)
			}
		})
	}
}

// Before retain_facts_indefinitely, an explicit YAML null meant indefinite retention: such a file fails startup
// rather than expiring data on the default window.
func TestNullGitHubRetentionIsRefused(t *testing.T) {
	for _, key := range []string{"fact_retention_hours", "raw_body_retention_hours"} {
		if _, err := loadTestConfig(t, requiredFile+"github:\n  "+key+": null\n"); err == nil {
			t.Errorf("accepted %s: null", key)
		}
	}
}

func TestReceiverRequiresSVIDTrust(t *testing.T) {
	if _, err := loadTestConfig(t, strings.Replace(requiredFile, "mode: spiffe\n      ca_file: /test/ca.pem", "mode: kubernetes_bearer\n      audiences: [agentplane-notifications]", 1)); err == nil {
		t.Fatal("bearer-only listener accepted")
	}
}

func TestPolicyServiceIsRequiredWithMutualTLSAsNotificationsToThePolicyController(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if peer := c.policyService(); peer.Target != "test-policy.invalid:8443" ||
		peer.TLS.ServerURI != peertls.PolicyControllerURI || peer.TLS.ClientURI != peertls.NotificationsURI {
		t.Errorf("policy_service was not read: %+v", peer)
	}
	base, _, _ := strings.Cut(requiredFile, "policy_service:")
	configtest.CheckPolicyService(t, peertls.NotificationsURI, peertls.ActionsURI, func(t *testing.T, block string) (string, error) {
		c, err := loadTestConfig(t, base+block)
		return c.settings.GetPolicyService().GetTarget(), err
	})
}

func TestSettingsIgnoreAdditionsAndRetiredKeys(t *testing.T) {
	file := strings.Replace(requiredFile, "  target: test-dispatcher.invalid:8080\n", "  target: test-dispatcher.invalid:8080\n  future_nested: true\n", 1)
	if _, err := loadTestConfig(t, file+"future_setting: true\nrunner_gateway:\n  control_target: environments.test.svc:8082\n"); err != nil {
		t.Fatal(err)
	}
}
