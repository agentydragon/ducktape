package app

import (
	"context"
	"errors"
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
runner_control_target_template: 'environments.{namespace}.svc:8082'
gateway_tls: {ca_file: /tmp/workload-ca, server_uri: spiffe://agentplane/sandbox-controller, ` + sessionsSVID + `}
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

const sessionsSVID = "cert_file: /tmp/sessions-cert, key_file: /tmp/sessions-key, client_uri: spiffe://agentplane/sessions"

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestSettingsLoadWithTheirDefaults(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	s := c.settings
	if s.GetMaxQueuedPerSession() != 1000 ||
		s.GetMailboxMessageBodyLimitBytes() != 32*1024 || s.GetUnacknowledgedMailboxMessagesPerSender() != 128 {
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
		"no queue":                       requiredFile + "max_queued_per_session: 0\n",
		"no message body":                requiredFile + "mailbox_message_body_limit_bytes: 0\n",
		"negative notice quiet period":   requiredFile + "mailbox_notice_quiet: -1s\n",
		"no notice wait":                 requiredFile + "mailbox_notice_max_wait: 0s\n",
		"no unacknowledged messages":     requiredFile + "unacknowledged_mailbox_messages_per_sender: 0\n",
		"per-Sandbox EnvironmentService": requiredFile + "environment_service_target: '{sandbox}.test.invalid:8082'\n",
		"empty policy_namespace":         strings.Replace(requiredFile, "policy_namespace: agentplane", `policy_namespace: ""`, 1),
		"no policy_namespace":            strings.Replace(requiredFile, "policy_namespace: agentplane\n", "", 1),
		"no sandbox_namespace":           strings.Replace(requiredFile, "sandbox_namespace: agentplane\n", "", 1),
		"no Gateway caller SVID":         strings.Replace(requiredFile, ", "+sessionsSVID+"}", "}", 1),
		"listener SVID without TLS":      strings.Replace(requiredFile, "  tls: {cert_file: /tmp/workload-cert, key_file: /tmp/workload-key}\n", "", 1),
		"listener without SPIFFE":        strings.Replace(requiredFile, "  spiffe: {ca_file: /tmp/workload-ca}\n", "", 1),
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

func TestGatewayPinsTheEnvironmentsServiceWithTheSessionsSVID(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil || c.gatewayTLS().ServerURI != peertls.SandboxControllerURI || c.gatewayTLS().ClientURI != peertls.SessionsURI {
		t.Fatalf("Gateway peer %+v: %v", c.gatewayTLS(), err)
	}
	server := "server_uri: " + peertls.SandboxControllerURI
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

func TestEmbeddedRequiresSeparateSettings(t *testing.T) {
	t.Setenv("AGENTPLANE_ENVIRONMENTS_CONFIG_FILE", "")
	if _, err := loadTestConfig(t, requiredFile+"embed_environments: true\n"); err == nil || !strings.Contains(err.Error(), "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE") {
		t.Fatalf("expected missing Environments settings, got %v", err)
	}
}

func TestCombinedFailureDrainsSibling(t *testing.T) {
	failure := errors.New("listener failed")
	drained := make(chan struct{})
	err := runTogether(t.Context(), func(ctx context.Context) error {
		<-ctx.Done()
		close(drained)
		return ctx.Err()
	}, func(context.Context) error { return failure })
	if !errors.Is(err, failure) {
		t.Fatalf("lost startup error: %v", err)
	}
	select {
	case <-drained:
	default:
		t.Fatal("returned before Dispatcher drained")
	}
}

func TestShadowExcludesActiveController(t *testing.T) {
	const shadow = "environment_shadow: {interval: 30s, page_size: 10}\n"
	if _, err := loadTestConfig(t, requiredFile+shadow); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTestConfig(t, requiredFile+shadow+"embed_environments: true\n"); err == nil || err.Error() != "invalid Runner Gateway settings" {
		t.Fatalf("expected conflicting mode error, got %v", err)
	}
}

func TestManagementOnlyExcludesReconciliation(t *testing.T) {
	t.Setenv("AGENTPLANE_ENVIRONMENTS_CONFIG_FILE", "")
	const api = "embed_environment_api_only: true\n"
	if _, err := loadTestConfig(t, requiredFile+api); err == nil || !strings.Contains(err.Error(), "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE") {
		t.Fatalf("API mode must load the Environment listener settings: %v", err)
	}
	for _, mode := range []string{"embed_environments: true", "environment_shadow: {interval: 30s, page_size: 10}"} {
		if _, err := loadTestConfig(t, requiredFile+api+mode+"\n"); err == nil || err.Error() != "invalid Runner Gateway settings" {
			t.Fatalf("expected conflicting mode %s to fail validation: %v", mode, err)
		}
	}
}
