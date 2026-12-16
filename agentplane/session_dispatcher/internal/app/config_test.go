package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const databaseURLEnv = settingPrefix + "DISPATCHER_DATABASE_URL=postgres://user:never-print-this@queue/dispatcher"

const requiredFile = `sandbox_namespace: agentplane
policy_namespace: agentplane
identity_claims: disabled
runner_token_file: /var/run/token
runner_control_target_template: 'environments.{namespace}.svc:8082'
gateway_tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/session-dispatcher}
rpc:
  listen_address: ':8080'
  tls: {cert_file: /tmp/workload-cert, key_file: /tmp/workload-key}
  auth:
    - {mode: spiffe, ca_file: /tmp/workload-ca}
policy_service:
  target: policy-controller.test:8443
  tls:
    ca_file: /test/workload-ca
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /test/sessions-client-cert
    key_file: /test/sessions-client-key
    client_uri: spiffe://agentplane/sessions
`

const sessionsSVID = "cert_file: /tmp/sessions-cert, key_file: /tmp/sessions-key, client_uri: spiffe://agentplane/sessions"

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestSettingsLoadWithTheirDefaults(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	s := c.settings
	if s.GetMaxQueuedPerSession() != 1000 || s.GetDispatcherWatchLeaseSeconds() != 300 ||
		s.GetMailboxMessageBodyLimitBytes() != 32*1024 || s.GetUnacknowledgedMailboxMessagesPerSender() != 128 ||
		s.GetMailboxNoticeQuietSeconds() != 2 || s.GetMailboxNoticeMaxWaitSeconds() != 10 ||
		s.GetRunnerRequestTimeoutSeconds() != 10 {
		t.Errorf("omitted settings did not take their defaults: %v", s)
	}
	if got := c.environmentServiceTarget(); got != "environments.agentplane.svc:8082" {
		t.Errorf("default EnvironmentService target = %q", got)
	}
	if c.databaseURL != "postgres://user:never-print-this@queue/dispatcher" {
		t.Error("database URL was not read from its Secret variable")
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
		"disabled with an interval":  {disabled + "identity_claim_sync_interval_seconds: 60\n", false},
		"disabled with a timeout":    {disabled + "identity_claim_timeout_seconds: 10\n", false},
		"enabled without settings":   {enabled, false},
		"enabled without a timeout":  {enabled + "identity_claim_sync_interval_seconds: 60\n", false},
		"enabled":                    {enabled + "identity_claim_sync_interval_seconds: 60\nidentity_claim_timeout_seconds: 10\n", true},
		"enabled, timeout past sync": {enabled + "identity_claim_sync_interval_seconds: 10\nidentity_claim_timeout_seconds: 60\n", false},
		"enabled, zero timeout":      {enabled + "identity_claim_sync_interval_seconds: 10\nidentity_claim_timeout_seconds: 0\n", false},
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
		"no queue":                       requiredFile + "max_queued_per_session: 0\n",
		"no message body":                requiredFile + "mailbox_message_body_limit_bytes: 0\n",
		"negative notice quiet period":   requiredFile + "mailbox_notice_quiet_seconds: -1\n",
		"no notice wait":                 requiredFile + "mailbox_notice_max_wait_seconds: 0\n",
		"no unacknowledged messages":     requiredFile + "unacknowledged_mailbox_messages_per_sender: 0\n",
		"per-Sandbox EnvironmentService": requiredFile + "environment_service_target: '{sandbox}.test.invalid:8082'\n",
		"empty policy_namespace":         strings.Replace(requiredFile, "policy_namespace: agentplane", `policy_namespace: ""`, 1),
		"no policy_namespace":            strings.Replace(requiredFile, "policy_namespace: agentplane\n", "", 1),
		"no sandbox_namespace":           strings.Replace(requiredFile, "sandbox_namespace: agentplane\n", "", 1),
		"no Gateway caller credential":   strings.Replace(requiredFile, "runner_token_file: /var/run/token\n", "", 1),
		"listener SVID without TLS":      strings.Replace(requiredFile, "  tls: {cert_file: /tmp/workload-cert, key_file: /tmp/workload-key}\n", "", 1),
		"listener without SPIFFE":        strings.Replace(requiredFile, "    - {mode: spiffe, ca_file: /tmp/workload-ca}\n", "", 1),
		"invalid service caller":         requiredFile + "dispatcher_service_callers: [not-an-account]\n",
		"partial subscription limits":    requiredFile + "subscription_limits: {active_per_session: 2}\n",
		"negative subscription limit":    requiredFile + "subscription_limits: {sessions_per_identity: 2, active_per_session: -1}\n",
		"two documents":                  requiredFile + "---\n",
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
	if _, err := configtest.Load(t, settingPrefix, loadConfig, []string{databaseURLEnv}); err == nil {
		t.Fatal("started without a settings file path")
	}
	if _, err := configtest.Load(t, settingPrefix, loadConfig, []string{
		settingPrefix + "CONFIG_FILE=/settings/file/does/not/exist", databaseURLEnv,
	}); err == nil {
		t.Fatal("started without the required settings file")
	}
}

func TestDispatcherServiceDelegationIsScopedToServiceMethodsAndActionActors(t *testing.T) {
	base := `dispatcher_service_delegation:
  actors: [{spiffe_id: "spiffe://agentplane/actions"}]
  methods: [/agentplane.runner_gateway.dispatcher.SessionDispatcher/SubmitInput]
`
	c, err := loadTestConfig(t, requiredFile+base)
	if err != nil {
		t.Fatal(err)
	}
	d := c.settings.GetDispatcherServiceDelegation()
	if len(d.GetActors()) != 1 || d.GetActors()[0].GetSpiffeId() != peertls.ActionsURI ||
		!slices.Equal(d.GetMethods(), []string{"/agentplane.runner_gateway.dispatcher.SessionDispatcher/SubmitInput"}) {
		t.Fatalf("Dispatcher service delegation = %v", d)
	}

	for name, settings := range map[string]string{
		"EnvironmentService method": strings.Replace(base, "/agentplane.runner_gateway.dispatcher.SessionDispatcher/SubmitInput", "/agentplane.environments.v1.EnvironmentService/ListEnvironments", 1),
		"unknown method":            strings.Replace(base, "/agentplane.runner_gateway.dispatcher.SessionDispatcher/SubmitInput", "/agentplane.runner_gateway.dispatcher.SessionDispatcher/NotAnRPC", 1),
		"Connection provenance":     strings.Replace(base, `spiffe_id: "spiffe://agentplane/actions"`, `spiffe_id: "spiffe://agentplane/actions", connection_provenance: true`, 1),
		"Identity URI actor":        strings.Replace(base, "spiffe://agentplane/actions", "spiffe://agentplane/test/sandbox/credential-id", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+settings); err == nil {
				t.Fatal("invalid Dispatcher service delegation was accepted")
			}
		})
	}
}

func TestHostProcessTargetsAreAccepted(t *testing.T) {
	settings := strings.Replace(requiredFile, "listen_address: ':8080'", "listen_address: 127.0.0.1:41001", 1)
	settings = strings.Replace(settings, "runner_control_target_template: 'environments.{namespace}.svc:8082'",
		"runner_control_target_template: 127.0.0.1:41001", 1)
	if _, err := loadTestConfig(t, settings); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsFileValuesIgnoreGenericEnvironmentOverrides(t *testing.T) {
	settings := strings.Replace(requiredFile, "listen_address: ':8080'", "listen_address: 127.0.0.1:9000", 1)
	c, err := loadTestConfig(t, settings+"dispatcher_service_callers: [spiffe://agentplane/app]\n",
		settingPrefix+"RPC__LISTEN_ADDRESS=127.0.0.1:9999",
		settingPrefix+"DISPATCHER_SERVICE_CALLERS=spiffe://agentplane/actions",
	)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetRpc().GetListenAddress() != "127.0.0.1:9000" ||
		!slices.Equal(c.settings.GetDispatcherServiceCallers(), []string{peertls.AppURI}) {
		t.Fatalf("settings file values changed under environment overrides: %v", c.settings)
	}
}

func TestCentralSamplerNeedsItsServerAndExactlyOneSessionsCallerCredential(t *testing.T) {
	const bearer = `central_sampler:
  target: sampler:8080
  token_file: /run/token
  tls: {ca_file: /run/ca.pem, server_uri: spiffe://agentplane/central-sampler}
`
	c, err := loadTestConfig(t, requiredFile+bearer)
	if err != nil {
		t.Fatal(err)
	}
	if sampler := c.settings.GetCentralSampler(); sampler.GetTarget() != "sampler:8080" ||
		sampler.GetTls().GetServerUri() != peertls.CentralSamplerURI {
		t.Fatalf("configured sampler: %v", sampler)
	}
	const svid = `central_sampler:
  target: sampler:8080
  tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/central-sampler, ` + sessionsSVID + `}
`
	if _, err := loadTestConfig(t, requiredFile+svid); err != nil {
		t.Fatalf("Sessions SVID sampler caller: %v", err)
	}
	for name, file := range map[string]string{
		"another server identity": strings.Replace(bearer, peertls.CentralSamplerURI, peertls.PolicyControllerURI, 1),
		"no caller credential":    "central_sampler: {target: sampler:8080}\n",
		"SVID with a token":       strings.Replace(svid, "  tls:", "  token_file: /run/token\n  tls:", 1),
		"another caller SVID":     strings.Replace(svid, "client_uri: spiffe://agentplane/sessions", "client_uri: spiffe://agentplane/app", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+file); err == nil {
				t.Fatal("accepted invalid central sampler settings")
			}
		})
	}
}

func TestGatewayAcceptsEachCutoverReceiverAndExactlyOneSessionsCallerCredential(t *testing.T) {
	tokenless := strings.Replace(requiredFile, "runner_token_file: /var/run/token\n", "", 1)
	for _, uri := range []string{peertls.SessionDispatcherURI, peertls.SandboxControllerURI} {
		svid := strings.Replace(tokenless,
			"gateway_tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/session-dispatcher}",
			"gateway_tls: {ca_file: /tmp/workload-ca, server_uri: "+uri+", "+sessionsSVID+"}", 1)
		c, err := loadTestConfig(t, svid)
		if err != nil || c.gatewayTLS().ServerURI != uri || c.gatewayTLS().ClientURI != peertls.SessionsURI ||
			c.settings.GetRunnerTokenFile() != "" {
			t.Fatalf("Runtime proxy peer %q: %v", uri, err)
		}
	}
	svid := strings.Replace(requiredFile,
		"gateway_tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/session-dispatcher}",
		"gateway_tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/session-dispatcher, "+sessionsSVID+"}", 1)
	for name, file := range map[string]string{
		"unrelated server identity": strings.Replace(requiredFile, peertls.SessionDispatcherURI, peertls.ActionsURI, 1),
		"SVID with a token":         svid,
		"another caller SVID": strings.Replace(strings.Replace(svid, "runner_token_file: /var/run/token\n", "", 1),
			"client_uri: spiffe://agentplane/sessions}", "client_uri: spiffe://agentplane/app}", 1),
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
