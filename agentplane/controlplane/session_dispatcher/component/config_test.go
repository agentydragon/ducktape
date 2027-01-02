package component

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const databaseURLEnv = settingPrefix + "DISPATCHER_DATABASE_URL=postgres://user:never-print-this@queue/dispatcher"

const (
	wakeBudget    = "wake_budget: {attempts_per_caller: 2, window: 90s, deadline: 45s}\n"
	databasePool  = "database_pool: {max_open: 8, max_idle: 4}\n"
	durationsFile = "watch_lease: 300s\nmailbox_notice_quiet: 2s\nmailbox_notice_batchable_quiet: 15s\nmailbox_notice_batchable_max_wait: 30s\nmailbox_notice_max_wait: 10s\n" +
		"harness_host_request_timeout: 10s\nwatch_write_timeout: 5s\n"
	requiredFile      = wakeBudget + withoutWakeBudget
	withoutWakeBudget = databasePool + durationsFile + `background_migrations: {lease: 60s, lock_timeout: 1s, batch_delay: 0s, pass_delay: 0s, poll: 1s, max_retained_wal_bytes: 1073741824, status_interval: 1s}
policy_namespace: agentplane
identity_claims: disabled
route_grant_check: disabled
gateway_target: 'runtime-gateway.agentplane.svc:8082'
gateway_tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/runtime-proxy, ` + sessionsSVID + `}
rpc:
  listen_address: ':8080'
  tls: {cert_file: /tmp/workload-cert, key_file: /tmp/workload-key}
  spiffe: {ca_file: /tmp/workload-ca}
policy_service:
  target: policy-controller.test:8443
  tls:
    ca_file: /test/workload-ca
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /test/sessions-client-cert
    key_file: /test/sessions-client-key
    client_uri: spiffe://agentplane/sessions
`
)

const sessionsSVID = "cert_file: /tmp/sessions-cert, key_file: /tmp/sessions-key, client_uri: spiffe://agentplane/sessions"

var loadTestConfig = configtest.FileLoader(settingPrefix, LoadConfig, databaseURLEnv)

// withDuration is requiredFile with durationsFile's line for setting's key replaced by setting; an empty value after
// the key removes the line.
func withDuration(t *testing.T, setting string) string {
	t.Helper()
	key, value, _ := strings.Cut(setting, ":")
	for line := range strings.Lines(durationsFile) {
		if strings.HasPrefix(line, key+":") {
			if strings.TrimSpace(value) == "" {
				setting = ""
			}
			return strings.Replace(requiredFile, line, setting, 1)
		}
	}
	t.Fatalf("durationsFile has no %s", key)
	return ""
}

func TestSettingsLoadWithTheirDefaults(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	s := c.settings
	limits := s.GetDispatchLimits()
	if limits.GetActive() != 1024 || limits.GetRecentPerCategory() != 20 || limits.GetFilterCommands() != 1000 {
		t.Errorf("unexpected dispatch limits: %v", limits)
	}
	if s.GetMaxQueuedPerSession() != 1000 ||
		s.GetMailboxMessageBodyLimitBytes() != 32*1024 || s.GetUnacknowledgedMailboxMessagesPerSender() != 128 {
		t.Errorf("omitted settings did not take their defaults: %v", s)
	}
	if c.databaseURL != "postgres://user:never-print-this@queue/dispatcher" {
		t.Error("database URL was not read from its Secret variable")
	}
}

func TestDispatchLimits(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+"dispatch_limits: {active: 3, filter_commands: 1}\n")
	if err != nil {
		t.Fatal(err)
	}
	limits := c.settings.GetDispatchLimits()
	if limits.GetActive() != 3 || limits.GetRecentPerCategory() != 20 || limits.GetFilterCommands() != 1 {
		t.Fatalf("partial dispatch limits: %v", limits)
	}
	for _, field := range []string{"active", "recent_per_category", "filter_commands"} {
		invalidValues := []string{"0", "-1"}
		if field != "filter_commands" {
			invalidValues = append(invalidValues, "2147483647")
		}
		for _, invalid := range invalidValues {
			if _, err := loadTestConfig(t, requiredFile+"dispatch_limits: {"+field+": "+invalid+"}\n"); err == nil {
				t.Errorf("accepted %s=%s", field, invalid)
			}
		}
	}
}

func TestWakePolicy(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if p := c.wakePolicy(); p.AttemptsPerCaller != 2 || p.Window != 90*time.Second || p.Deadline != 45*time.Second {
		t.Fatalf("custom settings: %+v", p)
	}
}

func TestRetiredSettingsAreIgnored(t *testing.T) {
	for _, retired := range []string{
		"resolve_workloads_via_policy_service: true\n",
		"dispatcher_database_url: postgres://file.invalid/dispatcher\n",
		"delegation: {actor: agentplane/actions, identity_callers: true, caller_namespaces: [agentplane], methods: [x]}\n",
	} {
		c, err := loadTestConfig(t, requiredFile+retired)
		if err != nil {
			t.Fatalf("retired setting %q: %v", retired, err)
		}
		if c.databaseURL != "postgres://user:never-print-this@queue/dispatcher" {
			t.Fatal("a retired file setting replaced the database URL")
		}
	}
}

func TestIdentityClaimsSettingsAreExplicitAndConsistent(t *testing.T) {
	const disabled = "identity_claims: disabled\n"
	const enabled = "identity_claims: enabled\n"
	for name, test := range map[string]struct {
		replacement string
		accepted    bool
	}{
		"missing":                    {"", false},
		"unknown value":              {"identity_claims: maybe\n", false},
		"disabled":                   {disabled, true},
		"disabled with an interval":  {disabled + "identity_claim_sync_interval: 60s\n", false},
		"disabled with a timeout":    {disabled + "identity_claim_timeout: 10s\n", false},
		"enabled without settings":   {enabled, false},
		"enabled without a timeout":  {enabled + "identity_claim_sync_interval: 60s\n", false},
		"enabled":                    {enabled + "identity_claim_sync_interval: 60s\nidentity_claim_timeout: 10s\n", true},
		"enabled, timeout past sync": {enabled + "identity_claim_sync_interval: 10s\nidentity_claim_timeout: 60s\n", false},
		"enabled, zero timeout":      {enabled + "identity_claim_sync_interval: 10s\nidentity_claim_timeout: 0s\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestConfig(t, strings.Replace(requiredFile, disabled, test.replacement, 1))
			if (err == nil) != test.accepted {
				t.Fatalf("load = %v, want accepted=%v", err, test.accepted)
			}
		})
	}
}

func TestInvalidSettingsAreRefusedWithoutEchoingTheDatabaseURL(t *testing.T) {
	for name, file := range map[string]string{
		"missing budget":               withoutWakeBudget,
		"missing database pool":        strings.Replace(requiredFile, databasePool, "", 1),
		"missing attempts":             withoutWakeBudget + "wake_budget: {window: 60s, deadline: 600s}\n",
		"missing window":               withoutWakeBudget + "wake_budget: {attempts_per_caller: 1, deadline: 600s}\n",
		"missing deadline":             withoutWakeBudget + "wake_budget: {attempts_per_caller: 1, window: 60s}\n",
		"zero attempts":                withoutWakeBudget + "wake_budget: {attempts_per_caller: 0, window: 60s, deadline: 600s}\n",
		"negative window":              withoutWakeBudget + "wake_budget: {attempts_per_caller: 1, window: -1s, deadline: 600s}\n",
		"zero deadline":                withoutWakeBudget + "wake_budget: {attempts_per_caller: 1, window: 60s, deadline: 0s}\n",
		"no migration settings":        strings.Replace(requiredFile, "background_migrations:", "omitted:", 1),
		"no queue":                     requiredFile + "max_queued_per_session: 0\n",
		"no message body":              requiredFile + "mailbox_message_body_limit_bytes: 0\n",
		"negative notice quiet period": withDuration(t, "mailbox_notice_quiet: -1s\n"),
		"no notice wait":               withDuration(t, "mailbox_notice_max_wait: 0s\n"),
		"no unacknowledged messages":   requiredFile + "unacknowledged_mailbox_messages_per_sender: 0\n",
		"empty policy_namespace":       strings.Replace(requiredFile, "policy_namespace: agentplane", `policy_namespace: ""`, 1),
		"no policy_namespace":          strings.Replace(requiredFile, "policy_namespace: agentplane\n", "", 1),
		"unresolved gateway template":  strings.Replace(requiredFile, "runtime-gateway.agentplane.svc:8082", "runtime-gateway.{namespace}.svc:8082", 1),
		"no Gateway caller SVID":       strings.Replace(requiredFile, ", "+sessionsSVID+"}", "}", 1),
		"listener SVID without TLS":    strings.Replace(requiredFile, "  tls: {cert_file: /tmp/workload-cert, key_file: /tmp/workload-key}\n", "", 1),
		"listener without SPIFFE":      strings.Replace(requiredFile, "  spiffe: {ca_file: /tmp/workload-ca}\n", "", 1),
		"partial subscription limits":  requiredFile + "subscription_limits: {active_per_session: 2}\n",
		"negative subscription limit":  requiredFile + "subscription_limits: {sessions_per_identity: 2, active_per_session: -1}\n",
		"two documents":                requiredFile + "---\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestConfig(t, file)
			if err == nil {
				t.Fatal("invalid settings were accepted")
			}
			if strings.Contains(err.Error(), "never-print-this") {
				t.Fatalf("error carries the database URL: %v", err)
			}
		})
	}
}

func TestDatabaseURLIsARequiredPostgreSQLURL(t *testing.T) {
	for _, value := range []string{"", "not-a-postgres-url"} {
		if _, err := loadTestConfig(t, requiredFile, settingPrefix+"DISPATCHER_DATABASE_URL="+value); err == nil {
			t.Fatalf("accepted database URL %q", value)
		}
	}
}

func TestSettingsFilePathIsRequiredAndMustBeReadable(t *testing.T) {
	if _, err := configtest.Load(t, settingPrefix, LoadConfig, []string{databaseURLEnv}); err == nil {
		t.Fatal("started without a settings file path")
	}
	if _, err := configtest.Load(t, settingPrefix, LoadConfig, []string{
		settingPrefix + "CONFIG_FILE=/settings/file/does/not/exist", databaseURLEnv,
	}); err == nil {
		t.Fatal("started without the required settings file")
	}
}

func TestDispatcherServiceDelegationIsScopedToServiceMethodsAndActionActors(t *testing.T) {
	base := `dispatcher_service_delegation:
  actors: [{spiffe_id: "spiffe://agentplane/actions"}]
  methods: [/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput]
`
	c, err := loadTestConfig(t, requiredFile+base)
	if err != nil {
		t.Fatal(err)
	}
	d := c.settings.GetDispatcherServiceDelegation()
	if len(d.GetActors()) != 1 || d.GetActors()[0].GetSpiffeId() != peertls.ActionsURI ||
		!slices.Equal(d.GetMethods(), []string{"/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput"}) {
		t.Fatalf("Dispatcher service delegation = %v", d)
	}

	for name, settings := range map[string]string{
		"EnvironmentService method": strings.Replace(base, "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput", "/agentplane.environments.v1.EnvironmentService/ListEnvironments", 1),
		"unknown method":            strings.Replace(base, "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput", "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/NotAnRPC", 1),
		"Identity URI actor":        strings.Replace(base, "spiffe://agentplane/actions", "spiffe://agentplane/test/sandbox/credential-id", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+settings); err == nil {
				t.Fatal("invalid Dispatcher service delegation was accepted")
			}
		})
	}
}

func TestDispatcherDirectCallerMap(t *testing.T) {
	const observer = peertls.GitHubObserverURI
	const app = peertls.AppURI
	const prefix = "/agentplane.runner_gateway.dispatcher.SessionDispatcherService/"
	const grant = "service_caller_methods:\n  callers:\n" +
		"    " + observer + ": {methods: [" + prefix + "ListSubscriptions]}\n" +
		"    " + app + ": {methods: [" + prefix + "ArchiveSession]}\n"
	c, err := loadTestConfig(t, requiredFile+grant)
	if err != nil {
		t.Fatal(err)
	}
	methods, err := c.sessionMethods(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, caller string
		want           bool
	}{
		{"ListSubscriptions", observer, true},
		{"ListSubscriptions", app, false},
		{"SubmitInput", observer, false},
		{"ArchiveSession", app, true},
		{"ArchiveSession", observer, false},
		{"UnarchiveSession", app, false},
		{"ReadSessionOptions", peertls.CentralSamplerURI, true},
		{"ReadSessionOptions", app, false},
		{"ReadSessionOptions", observer, false},
	} {
		if got := methods.AllowsService(prefix+tc.method, tc.caller); got != tc.want {
			t.Errorf("%s on %s = %t; want %t", tc.caller, tc.method, got, tc.want)
		}
	}
	if !slices.Equal(c.dispatcherServices(), []string{app, observer}) {
		t.Fatalf("handler component grants = %v", c.dispatcherServices())
	}
	for name, invalid := range map[string]string{
		"unknown":         strings.Replace(grant, "ListSubscriptions", "Unknown", 1),
		"other service":   strings.Replace(grant, prefix+"ListSubscriptions", "/agentplane.environments.v1.EnvironmentService/GetEnvironment", 1),
		"App-only method": strings.Replace(grant, "ListSubscriptions", "ArchiveSession", 1),
		"invalid caller":  strings.Replace(grant, observer, "spiffe://agentplane/test/identity", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+invalid); err == nil {
				t.Fatal("invalid Dispatcher direct caller grant was accepted")
			}
		})
	}
}

func TestHostProcessTargetsAreAccepted(t *testing.T) {
	settings := strings.Replace(requiredFile, "listen_address: ':8080'", "listen_address: 127.0.0.1:41001", 1)
	settings = strings.Replace(settings, "gateway_target: 'runtime-gateway.agentplane.svc:8082'",
		"gateway_target: 127.0.0.1:41001", 1)
	c, err := loadTestConfig(t, settings)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.settings.GetGatewayTarget(); got != "127.0.0.1:41001" {
		t.Fatalf("host gateway address resolved to %q", got)
	}
}

func TestSettingsFileValuesIgnoreGenericEnvironmentOverrides(t *testing.T) {
	settings := strings.Replace(requiredFile, "listen_address: ':8080'", "listen_address: 127.0.0.1:9000", 1)
	const grant = "service_caller_methods:\n  callers:\n" +
		"    spiffe://agentplane/app: {methods: [/agentplane.runner_gateway.dispatcher.SessionDispatcherService/SubmitInput]}\n"
	c, err := loadTestConfig(t, settings+grant,
		settingPrefix+"RPC__LISTEN_ADDRESS=127.0.0.1:9999",
		settingPrefix+"SERVICE_CALLER_METHODS={}",
	)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetRpc().GetListenAddress() != "127.0.0.1:9000" ||
		!slices.Equal(c.dispatcherServices(), []string{peertls.AppURI}) {
		t.Fatalf("settings file values changed under environment overrides: %v", c.settings)
	}
}

func TestCentralSamplerNeedsItsServerAndTheSessionsSVID(t *testing.T) {
	const svid = `central_sampler:
  target: sampler:8080
  tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/central-sampler, ` + sessionsSVID + `}
`
	c, err := loadTestConfig(t, requiredFile+svid)
	if err != nil {
		t.Fatal(err)
	}
	if sampler := c.settings.GetCentralSampler(); sampler.GetTarget() != "sampler:8080" ||
		sampler.GetTls().GetServerUri() != peertls.CentralSamplerURI || sampler.GetTls().GetClientUri() != peertls.SessionsURI {
		t.Fatalf("configured sampler: %v", sampler)
	}
	for name, file := range map[string]string{
		"another server identity": strings.Replace(svid, peertls.CentralSamplerURI, peertls.PolicyControllerURI, 1),
		"no TLS":                  "central_sampler: {target: sampler:8080}\n",
		"no caller SVID":          strings.Replace(svid, ", "+sessionsSVID, "", 1),
		"another caller SVID":     strings.Replace(svid, "client_uri: spiffe://agentplane/sessions", "client_uri: spiffe://agentplane/app", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+file); err == nil {
				t.Fatal("accepted invalid central sampler settings")
			}
		})
	}
}

func TestGatewayPinsRuntimeGatewayWithTheSessionsSVID(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil || c.runtimeGatewayTLS().ServerURI != peertls.RuntimeProxyURI || c.runtimeGatewayTLS().ClientURI != peertls.SessionsURI {
		t.Fatalf("Gateway peer %+v: %v", c.runtimeGatewayTLS(), err)
	}
	server := "server_uri: " + peertls.RuntimeProxyURI
	for name, file := range map[string]string{
		"the Dispatcher's own SVID": strings.Replace(requiredFile, server, "server_uri: "+peertls.SessionDispatcherURI, 1),
		"unrelated server identity": strings.Replace(requiredFile, server, "server_uri: "+peertls.ActionsURI, 1),
		"another caller SVID":       strings.Replace(requiredFile, "client_uri: spiffe://agentplane/sessions}", "client_uri: spiffe://agentplane/app}", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, file); err == nil {
				t.Fatal("accepted invalid Gateway caller settings")
			}
		})
	}
}

func TestPolicyServiceIsRequiredAndMustBeACompleteMutualTLSCallerAsSessions(t *testing.T) {
	base, _, _ := strings.Cut(requiredFile, "policy_service:")
	configtest.CheckPolicyService(t, peertls.SessionsURI, peertls.SessionDispatcherURI, func(t *testing.T, block string) (string, error) {
		c, err := loadTestConfig(t, base+block)
		return c.settings.GetPolicyService().GetTarget(), err
	})
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	if _, err := loadTestConfig(t, requiredFile+"future_setting: {mode: future}\n"); err != nil {
		t.Fatal(err)
	}
}

func TestSubscriptionLimits(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+"subscription_limits: {active_per_session: 3, sessions_per_identity: 4}\n")
	if limits := c.settings.GetSubscriptionLimits(); err != nil || limits.GetActivePerSession() != 3 || limits.GetSessionsPerIdentity() != 4 {
		t.Fatalf("subscription limits were not loaded: %v", err)
	}
}
