package main

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"google.golang.org/protobuf/proto"
)

const databaseURLEnv = settingPrefix + "DATABASE_URL=postgres://test-user:never-print-this@test-database/actions"

// requiredFile is a deployment's settings file with every setting that has no default.
const requiredRPC = `rpc:
  listen_address: "0.0.0.0:8080"
  tls:
    cert_file: /test/actions.crt
    key_file: /test/actions.key
  auth:
    - mode: spiffe
      ca_file: /test/workload-ca.crt
`

const requiredPolicyService = `policy_service:
  target: test-policy-controller:8443
  tls:
    ca_file: /test/workload-ca.crt
    server_uri: ` + peertls.PolicyControllerURI + `
    cert_file: /test/actions.crt
    key_file: /test/actions.key
    client_uri: ` + peertls.ActionsURI + `
`

const requiredFile = requiredRPC + requiredPolicyService + `policy_namespace: test-agentplane
caller_service_account_namespaces: [test-agentplane]
`

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestWhatADeploymentLeavesUnsetTakesItsDefault(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.databaseURL == "" || c.settings.GetRpc().GetListenAddress() != "0.0.0.0:8080" || c.settings.GetOperatorOidc() != nil ||
		c.directWait() != 30*time.Second || c.argumentPatternBudget() != time.Second {
		t.Errorf("settings: %v", c.settings)
	}
}

func TestExecutionProfileSettingsTakeTheIDFromTheMapKey(t *testing.T) {
	const settings = requiredFile + `execution_profiles:
  broker:
    mode: action_service
    description: Use service authority.
`
	c, err := loadTestConfig(t, settings)
	if err != nil {
		t.Fatal(err)
	}
	if profile, found := c.actionGroups.Profile("broker"); !found || profile.ID != "broker" {
		t.Fatalf("profile = %+v, found = %v", profile, found)
	}
}

func TestExecutionProfileModeReadsEitherForm(t *testing.T) {
	const settings = requiredFile + `execution_profiles:
  test-string: {mode: caller_identity, description: Use caller authority.}
  test-enum: {execution_mode: EXECUTION_PROFILE_MODE_ACTION_SERVICE, description: Use service authority.}
`
	c, err := loadTestConfig(t, settings)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]executionprofile.Mode{
		"test-string": executionprofile.CallerIdentity, "test-enum": executionprofile.ActionService,
	} {
		if profile, _ := c.actionGroups.Profile(id); profile.Mode != want {
			t.Errorf("profile %s mode = %q, want %q", id, profile.Mode, want)
		}
	}
}

func TestSessionDelegationServiceIsOptionalAndNamesOnlyTheCentralSampler(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.SessionDelegationService != nil {
		t.Fatalf("unset session_delegation_service = %q", c.settings.GetSessionDelegationService())
	}

	withSPIFFE := requiredFile
	c, err = loadTestConfig(t, withSPIFFE+"session_delegation_service: "+peertls.CentralSamplerURI+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetSessionDelegationService() != peertls.CentralSamplerURI {
		t.Fatalf("session_delegation_service = %q", c.settings.GetSessionDelegationService())
	}

	for name, file := range map[string]string{
		"requires SPIFFE listener": strings.Replace(requiredFile, "    - mode: spiffe\n      ca_file: /test/workload-ca.crt\n", "", 1) + "session_delegation_service: " + peertls.CentralSamplerURI + "\n",
		"another valid service":    withSPIFFE + "session_delegation_service: " + peertls.MCPEdgeURI + "\n",
		"malformed service":        withSPIFFE + "session_delegation_service: not-a-service\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, file); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestGenericEnvironmentVariablesDoNotOverrideTheFile(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile, settingPrefix+"RPC__LISTEN_ADDRESS=127.0.0.1:9001")
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetRpc().GetListenAddress() != "0.0.0.0:8080" {
		t.Errorf("environment overrode static file settings: %v", c.settings)
	}
}

// A group as the deployment's settings file holds it, keys of every case included.
const testActionGroups = `action_groups:
  test-group:
    title: Test group
    description: A group of the settings file.
    available: true
    executor:
      kind: mcp
      description: Test MCP executor.
      config:
        server_id: test-group
        headers: {X-Test-Header: test}
    actions:
      test-action:
        description: Test Action.
        input_schema:
          type: object
          properties: {testName: {type: string}}
          additionalProperties: false
`

func TestActionGroupsAreReadFromTheFileWithTheirKeysAsWritten(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+testActionGroups)
	if err != nil {
		t.Fatal(err)
	}
	group, action, err := c.actionGroups.Resolve("test-group", "test-action")
	if err != nil {
		t.Fatal(err)
	}
	if binding := group.Executor.(catalog.MCPBinding); !strings.Contains(string(binding.Config), `"X-Test-Header"`) {
		t.Errorf("the MCP configuration is read as %s", binding.Config)
	}
	for _, key := range []string{`"additionalProperties"`, `"testName"`} {
		if !strings.Contains(string(action.InputSchema), key) {
			t.Errorf("the input schema is read as %s", action.InputSchema)
		}
	}
}

func TestWithoutActionGroupsNoActionResolves(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.actionGroups.Resolve("test-group", "test-action"); !errors.Is(err, catalog.ErrUnknownAction) {
		t.Errorf("Resolve = %v", err)
	}
}

func TestOperatorIssuerIsRead(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+`operator_oidc:
  issuer: https://issuer.test.example/
  jwks_uri: https://issuer.test.example/jwks/
  audience: test-actions-audience
`)
	if err != nil {
		t.Fatal(err)
	}
	wantOperators := operator.Settings{
		Issuer: "https://issuer.test.example/", Audience: "test-actions-audience", JWKSURI: "https://issuer.test.example/jwks/",
		TokenProfile: operator.ProfileAuthentik,
	}
	if got := operator.SettingsFromConfig(c.settings.GetOperatorOidc()); got != wantOperators {
		t.Errorf("operator settings: %+v", got)
	}
}

func TestThePolicySettingsAreRead(t *testing.T) {
	c, err := loadTestConfig(t, requiredRPC+requiredPolicyService+`policy_namespace: test-policies
caller_service_account_namespaces: [test-callers, test-more-callers]
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetPolicyNamespace() != "test-policies" ||
		!slices.Equal(c.settings.GetCallerServiceAccountNamespaces(), []string{"test-callers", "test-more-callers"}) {
		t.Errorf("settings: %v", c.settings)
	}
}

func TestWorkloadCallerNamespacesAreOptionalForServiceOnlyInstallations(t *testing.T) {
	file := strings.Replace(requiredFile, "caller_service_account_namespaces: [test-agentplane]\n", "", 1)
	c, err := loadTestConfig(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if namespaces := c.settings.GetCallerServiceAccountNamespaces(); len(namespaces) != 0 {
		t.Errorf("unset caller_service_account_namespaces = %v, want empty", namespaces)
	}
}

// testWebPush is a deployment's Web Push settings but the private key, a Secret it sets in the environment.
const testWebPush = `web_push:
  subject: mailto:test-vapid@agentplane.test
  public_base_url: https://app.test/
  allowed_push_hosts: [push.test, other-push.test]
`

func TestWebPushIsOffUnlessConfiguredAndReadsItsKeyFromTheEnvironment(t *testing.T) {
	if c, err := loadTestConfig(t, requiredFile); err != nil || c.settings.GetWebPush() != nil {
		t.Errorf("Web Push without settings: %v, %v", c.settings.GetWebPush(), err)
	}
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	key := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	c, err := loadTestConfig(t, requiredFile+testWebPush, webPushPrivateKeyEnv+"="+key)
	if err != nil {
		t.Fatal(err)
	}
	want := &actionconfig.WebPush{
		Subject: new("mailto:test-vapid@agentplane.test"), PublicBaseUrl: new("https://app.test/"),
		AllowedPushHosts: []string{"push.test", "other-push.test"},
	}
	if !proto.Equal(c.settings.GetWebPush(), want) || c.webPushPrivateKey != key {
		t.Errorf("Web Push settings: %v", c.settings.GetWebPush())
	}
	if _, err := loadTestConfig(t, requiredFile, webPushPrivateKeyEnv+"="+key); err == nil {
		t.Error("accepted a Web Push key without web_push")
	}
}

// CLEANUP(added 2026-12-17): drop the use_shared_cimd form once it is reserved.
func TestTheMCPServersAreRead(t *testing.T) {
	for _, sharedCIMD := range []string{"use_shared_cimd: true", "shared_cimd: {}"} {
		t.Run(sharedCIMD, func(t *testing.T) { testTheMCPServersAreRead(t, sharedCIMD) })
	}
}

func testTheMCPServersAreRead(t *testing.T, sharedCIMD string) {
	c, err := loadTestConfig(t, requiredFile+`mcp_client_metadata:
  url: https://test-actions.example/oauth/client-metadata.json
  client_name: Test application
mcp_servers:
  test_registered:
    server_id: test_registered
    server_url: https://test-mcp.example/mcp
    client_id: test-client
    client_secret_file: /test/client-secret
    redirect_uri: https://test-app.example/mcp-linkage/callback
    scopes: [test-read]
  test_shared:
    server_id: test_shared
    server_url: https://test-other-mcp.example/mcp
    token_endpoint: https://test-other-mcp.example/token
    `+sharedCIMD+`
    redirect_uri: https://test-app.example/mcp-linkage/callback
    scopes: [test-write]
`, settingPrefix+"MCP_SERVERS__TEST_REGISTERED__CLIENT_ID=ignored-environment-client")
	if err != nil {
		t.Fatal(err)
	}
	want := &actionconfig.Settings{McpServers: map[string]*actionconfig.McpServer{
		"test_registered": {
			ServerId: new("test_registered"), ServerUrl: new("https://test-mcp.example/mcp"), Client: &actionconfig.McpServer_ClientId{ClientId: "test-client"},
			ClientSecretFile: new("/test/client-secret"), RedirectUri: new("https://test-app.example/mcp-linkage/callback"),
			Scopes: []string{"test-read"},
		},
		"test_shared": {
			ServerId: new("test_shared"), ServerUrl: new("https://test-other-mcp.example/mcp"),
			TokenEndpoint: new("https://test-other-mcp.example/token"), Client: &actionconfig.McpServer_SharedCimd_{SharedCimd: &actionconfig.McpServer_SharedCimd{}},
			RedirectUri: new("https://test-app.example/mcp-linkage/callback"), Scopes: []string{"test-write"},
		},
	}, McpClientMetadata: &actionconfig.McpClientMetadata{
		Url: new("https://test-actions.example/oauth/client-metadata.json"), ClientName: new("Test application"),
	}}
	got := &actionconfig.Settings{McpServers: c.settings.GetMcpServers(), McpClientMetadata: c.settings.GetMcpClientMetadata()}
	if !proto.Equal(got, want) {
		t.Errorf("MCP settings: %v", got)
	}
}

func TestSettingsAreRefusedWithoutEchoingTheirValues(t *testing.T) {
	for name, file := range map[string]string{
		"listener without its address": strings.Replace(requiredFile, "  listen_address: \"0.0.0.0:8080\"", "  unknown: never-print-this", 1),
		"missing listener":             strings.Replace(requiredFile, requiredRPC, "", 1),
		"no policy namespace":          strings.Replace(requiredFile, "policy_namespace: test-agentplane\n", "", 1),
		"value of another type":        requiredFile + "direct_wait_seconds: never-print-this\n",
		"operator issuer without its audience": requiredFile + `operator_oidc:
  issuer: https://never-print-this.test.example/
  jwks_uri: https://issuer.test.example/jwks/
`,
		"operator keys over plain http": requiredFile + `operator_oidc:
  issuer: https://issuer.test.example/
  audience: test-actions-audience
  jwks_uri: http://never-print-this.test.example/jwks/
`,
		"unknown token profile": requiredFile + `operator_oidc:
  issuer: https://issuer.test.example/
  audience: test-actions-audience
  jwks_uri: https://issuer.test.example/jwks/
  token_profile: never-print-this
`,
		"action group":                       requiredFile + strings.Replace(testActionGroups, "server_id: test-group", "server_id: never-print-this", 1),
		"action group field of another type": requiredFile + strings.Replace(testActionGroups, "available: true", "available: never-print-this", 1),
		"executor kind":                      requiredFile + strings.Replace(testActionGroups, "kind: mcp", "kind: never-print-this", 1),
		"executor field of another kind":     requiredFile + strings.Replace(testActionGroups, "kind: mcp", "kind: mcp\n      namespace: never-print-this", 1),
		"web push without its key":           requiredFile + testWebPush,
		"MCP server without a client": requiredFile + `mcp_servers:
  test_server:
    server_id: test_server
    server_url: https://never-print-this.example/mcp
    redirect_uri: https://test-app.example/mcp-linkage/callback
`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestConfig(t, file)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), "never-p") {
				t.Errorf("the error carries a setting's value: %v", err)
			}
		})
	}
	if _, err := loadTestConfig(t, requiredFile, settingPrefix+"DATABASE_URL="); err == nil {
		t.Error("accepted without a database URL")
	}
	for _, variable := range []string{"ACTION_GROUPS={}", "ACTION_GROUPS__TEST_GROUP__AVAILABLE=false"} {
		if _, err := loadTestConfig(t, requiredFile+testActionGroups, settingPrefix+variable); err != nil {
			t.Errorf("unused environment override affected the file: %v", err)
		}
	}
}

func TestInvalidDirectWaitsAreRefused(t *testing.T) {
	for _, file := range []string{
		"direct_wait_seconds: -1\n",
		"direct_wait_seconds: .inf\n",
		"direct_wait_seconds: .nan\n",
	} {
		if _, err := loadTestConfig(t, requiredFile+file); err == nil {
			t.Fatalf("accepted %s", file)
		}
	}
}

func TestInvalidArgumentPatternBudgetsAreRefused(t *testing.T) {
	for _, file := range []string{
		"argument_pattern_budget_seconds: 0\n",
		"argument_pattern_budget_seconds: -1\n",
		"argument_pattern_budget_seconds: .inf\n",
		"argument_pattern_budget_seconds: .nan\n",
	} {
		if _, err := loadTestConfig(t, requiredFile+file); err == nil {
			t.Fatalf("accepted %s", file)
		}
	}
	c, err := loadTestConfig(t, requiredFile+"argument_pattern_budget_seconds: 0.5\n")
	if err != nil || c.argumentPatternBudget() != 500*time.Millisecond {
		t.Fatalf("loadTestConfig() = %v, %v; want a 500 ms pattern budget", c.argumentPatternBudget(), err)
	}
}

func TestTheOrchestrationPeersAreSetExactlyWhenAnOrchestrationGroupCallsThem(t *testing.T) {
	const orchestration = `action_groups:
  test-orchestration:
    title: Test orchestration
    description: test group description
    executor: {kind: orchestration_v1, description: test executor, namespace: test-agentplane}
`
	const dispatcher = `session_dispatcher:
  target: test-dispatcher:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/session-dispatcher", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 15
`
	const history = `history_service:
  target: test-history:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/history-ingress", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 10
`
	c, err := loadTestConfig(t, requiredFile+orchestration+dispatcher+history)
	if err != nil {
		t.Fatal(err)
	}
	if peer := c.settings.GetSessionDispatcher(); peer.GetTarget() != "test-dispatcher:8080" || peer.GetRequestTimeoutS() != 15 ||
		peer.GetTls().GetServerUri() != peertls.SessionDispatcherURI || peer.GetTls().GetClientUri() != peertls.ActionsURI {
		t.Errorf("session_dispatcher = %v", peer)
	}
	if peer := c.settings.GetHistoryService(); peer.GetTarget() != "test-history:8080" || peer.GetRequestTimeoutS() != 10 ||
		peer.GetTls().GetServerUri() != peertls.HistoryIngressURI || peer.GetTls().GetClientUri() != peertls.ActionsURI {
		t.Errorf("history_service = %v", peer)
	}
	for name, file := range map[string]string{
		"an orchestration group without the Dispatcher": orchestration + history,
		"an orchestration group without History":        orchestration + dispatcher,
		"the peers without an orchestration group":      dispatcher + history,
		"a peer without a timeout":                      orchestration + dispatcher + strings.Replace(history, "  request_timeout_s: 10\n", "", 1),
		"a group launching in another namespace":        strings.Replace(orchestration, "namespace: test-agentplane", "namespace: test-other", 1) + dispatcher + history,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+file); err == nil {
				t.Error("accepted")
			}
		})
	}
}

func TestSessionDelegationPeersAreSetExactlyWhenADelegationGroupCallsThem(t *testing.T) {
	const group = `action_groups:
  environments:
    title: Environments
    description: same-principal environments
    executor: {kind: environments, description: forwards the caller}
`
	const dispatcher = `session_delegation_dispatcher:
  target: test-dispatcher:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/session-dispatcher", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 40
`
	const history = `session_delegation_history:
  target: test-history:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/history-ingress", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 40
`
	const historyGroup = `action_groups:
  history:
    title: History
    description: Retained history
    executor: {kind: history, description: forwards the caller}
`
	if _, err := loadTestConfig(t, requiredFile+historyGroup+history); err != nil {
		t.Fatal(err)
	}
	c, err := loadTestConfig(t, requiredFile+group+dispatcher)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetSessionDelegationDispatcher().GetTarget() != "test-dispatcher:8080" || c.settings.GetSessionDelegationHistory() != nil {
		t.Fatalf("delegation peers: dispatcher=%v history=%v", c.settings.GetSessionDelegationDispatcher(), c.settings.GetSessionDelegationHistory())
	}
	for name, file := range map[string]string{
		"delegation group missing the shared dispatcher peer": group + history,
		"history missing its peer":                            historyGroup + dispatcher,
		"unused History":                                      group + dispatcher + history,
		"delegation peers without a delegation group":         dispatcher + history,
		"delegate peer without the Action Service SVID":       group + strings.Replace(dispatcher, `client_uri: "spiffe://agentplane/actions"`, "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+file); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestOrchestrationCallerProfilesRequireOnlyDelegatedPeers(t *testing.T) {
	const profiles = `execution_profiles:
  caller:
    mode: caller_identity
    description: Use the submitting Identity.
  broker:
    mode: action_service
    description: Use Action Service authority.
action_groups:
  orchestration_v1:
    title: Orchestration
    description: Launch and drive a Session Sandbox.
    executor: {kind: orchestration_v1, description: brokered orchestration, namespace: test-agentplane}
    actions:
      launch_sandbox: {description: Create a Sandbox, allowed_profiles: [broker]}
      submit_input: {description: Submit input, allowed_profiles: [caller, broker]}
`
	const orchestrationPeers = `session_dispatcher:
  target: test-dispatcher:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/session-dispatcher", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 15
history_service:
  target: test-history:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/history-ingress", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 15
`
	const callerPeers = `session_delegation_dispatcher:
  target: test-dispatcher:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/session-dispatcher", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 40
session_delegation_history:
  target: test-history:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/history-ingress", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 40
`
	c, err := loadTestConfig(t, requiredFile+profiles+orchestrationPeers+callerPeers)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := c.actionGroups.Profile("caller"); !found {
		t.Fatal("caller profile is not in the Action catalog")
	}
	if _, err := loadTestConfig(t, requiredFile+profiles+orchestrationPeers); err == nil ||
		!strings.Contains(err.Error(), "session_delegation_dispatcher is required") {
		t.Fatalf("load without caller peers = %v, want delegated peer requirement", err)
	}
}

func TestEnvironmentServicePeerIsOptionalAndPinsControllerSVID(t *testing.T) {
	if c, err := loadTestConfig(t, requiredFile); err != nil || c.settings.GetEnvironmentService() != nil {
		t.Fatalf("omitted environment_service = %v, error = %v", c.settings.GetEnvironmentService(), err)
	}

	const environment = `environment_service:
  target: sandbox-controller.agentplane.svc:8082
  request_timeout_s: 12
  tls:
    ca_file: /trust/ca.pem
    server_uri: spiffe://agentplane/sandbox-controller
    cert_file: /svid/actions.crt
    key_file: /svid/actions.key
    client_uri: spiffe://agentplane/actions
`
	c, err := loadTestConfig(t, requiredFile+environment)
	if err != nil {
		t.Fatal(err)
	}
	if environment := c.settings.GetEnvironmentService(); environment.GetTarget() != "sandbox-controller.agentplane.svc:8082" ||
		environment.GetRequestTimeoutS() != 12 || environment.GetTls().GetServerUri() != peertls.SandboxControllerURI ||
		environment.GetTls().GetClientUri() != peertls.ActionsURI {
		t.Fatalf("environment_service = %v", environment)
	}

	for name, invalid := range map[string]string{
		"missing target":    strings.Replace(environment, "  target: sandbox-controller.agentplane.svc:8082\n", "", 1),
		"missing timeout":   strings.Replace(environment, "  request_timeout_s: 12\n", "", 1),
		"missing SVID":      strings.Replace(environment, "  tls:\n    ca_file: /trust/ca.pem\n    server_uri: spiffe://agentplane/sandbox-controller\n    cert_file: /svid/actions.crt\n    key_file: /svid/actions.key\n    client_uri: spiffe://agentplane/actions\n", "", 1),
		"wrong server URI":  strings.Replace(environment, peertls.SandboxControllerURI, peertls.SessionDispatcherURI, 1),
		"wrong caller SVID": strings.Replace(environment, peertls.ActionsURI, peertls.AppURI, 1),
		"partial SVID":      strings.Replace(environment, "    key_file: /svid/actions.key\n", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+invalid); err == nil {
				t.Fatal("accepted invalid environment_service configuration")
			}
		})
	}
}

func TestServiceProfileRequiresOnlyTheDirectPeersItsActionCalls(t *testing.T) {
	const profile = `execution_profiles:
  selected:
    mode: action_service
    description: Use service authority.
action_groups:
  %s:
    title: Existing operations
    description: Operate on an existing resource.
    executor: {kind: %s, description: Existing resources}
    actions:
      %s: {allowed_profiles: [selected]}
`
	const delegatedPeer = `%s:
  target: test-peer:8080
  tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/session-dispatcher", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
  request_timeout_s: 10
`
	settingsFor := func(group, action string) string {
		kind := group
		if group == "sessions" {
			kind = "session_dispatcher"
		}
		settings := requiredFile + fmt.Sprintf(profile, group, kind, action)
		switch group {
		case "sessions":
			settings += fmt.Sprintf(delegatedPeer, "session_delegation_dispatcher")
		case "history":
			settings += fmt.Sprintf(delegatedPeer, "session_delegation_history")
		}
		return settings
	}
	peer := func(key, server string) string {
		return fmt.Sprintf(`%s:
  target: test-peer:8080
  request_timeout_s: 10
  tls:
    ca_file: /trust/ca.pem
    server_uri: %s
    cert_file: /svid/actions.crt
    key_file: /svid/actions.key
    client_uri: spiffe://agentplane/actions
`, key, server)
	}
	environment := peer("environment_service", peertls.SandboxControllerURI)
	dispatcher := peer("session_service_dispatcher", peertls.SessionDispatcherURI)
	history := peer("session_service_history", peertls.HistoryIngressURI)
	for _, test := range []struct {
		group, action  string
		peers, missing string
	}{
		{"environments", "list", environment, "environment_service"},
		{"sessions", "create", environment + dispatcher, "environment_service"},
		{"sessions", "cancel_input", dispatcher, "session_service_dispatcher"},
		{"history", "read_turns", history, "session_service_history"},
		{"sessions", "get_dispatch", dispatcher, "session_service_dispatcher"},
		{"history", "wait_for_turn", history, "session_service_history"},
		{"history", "get_session_summary", history, "session_service_history"},
		{"history", "read_session_events", history, "session_service_history"},
	} {
		t.Run(test.group+"/"+test.action, func(t *testing.T) {
			settings := settingsFor(test.group, test.action)
			// The dedicated Environment peer also carries delegated calls.
			withPeers := settings + test.peers
			if test.group == "environments" {
				settings += fmt.Sprintf(delegatedPeer, "session_delegation_dispatcher")
			}
			if _, err := loadTestConfig(t, withPeers); err != nil {
				t.Fatal(err)
			}
			if _, err := loadTestConfig(t, settings); err == nil || !strings.HasPrefix(err.Error(), test.missing+" is required") {
				t.Fatalf("load without direct peers = %v, want required %s", err, test.missing)
			}
		})
	}
	readTurns := settingsFor("history", "read_turns")
	if _, err := loadTestConfig(t, readTurns+history+dispatcher); err == nil || !strings.HasPrefix(err.Error(), "session_service_dispatcher is set") {
		t.Fatalf("load with unused Dispatcher peer = %v", err)
	}
	wrongHistory := peer("session_service_history", peertls.AppURI)
	if _, err := loadTestConfig(t, readTurns+wrongHistory); err == nil || !strings.Contains(err.Error(), "session_service_history.tls.server_uri") {
		t.Fatalf("load with untrusted History peer = %v", err)
	}
}

func TestListenerRequiresExplicitAddressAndAuthentication(t *testing.T) {
	for _, fragment := range []string{
		"rpc: {auth: [{mode: kubernetes_bearer, audiences: [test-actions]}]}\n",
		"rpc: {listen_address: ':8080'}\n",
		"rpc: {listen_address: ':8080', auth: [{mode: spiffe, ca_file: /trust/ca.crt}]}\n",
	} {
		if _, err := loadTestConfig(t, strings.Replace(requiredFile, requiredRPC, fragment, 1)); err == nil {
			t.Fatalf("accepted invalid RPC listener: %s", fragment)
		}
	}
}

func TestSettingsFileIsRequiredAndContainsOneDocument(t *testing.T) {
	for _, path := range []string{"", "/not-a-settings-file"} {
		_, err := configtest.Load(t, settingPrefix, loadConfig, []string{databaseURLEnv, settingPrefix + "CONFIG_FILE=" + path})
		if err == nil {
			t.Fatalf("accepted config file %q", path)
		}
	}
	_, err := loadTestConfig(t, requiredFile+"---\npolicy_namespace: replacement\n")
	if err == nil || !strings.Contains(err.Error(), "must contain one YAML document") {
		t.Errorf("expected single-document error, got %v", err)
	}
	if _, err := loadTestConfig(t, requiredFile+"---\n]\n"); err == nil {
		t.Error("accepted a malformed trailing document")
	}
}

func TestMCPClientIDCanComeFromItsProjectedSecretFile(t *testing.T) {
	clientID := configtest.WriteSettings(t, "registered-client\n")
	file := requiredFile + "mcp_servers:\n  github:\n    server_id: github\n    server_url: https://mcp.example/mcp\n    redirect_uri: https://app.example/callback\n    client_id_file: " + clientID + "\n"
	c, err := loadTestConfig(t, file)
	if err != nil || c.settings.GetMcpServers()["github"].GetClientId() != "registered-client" {
		t.Fatalf("projected client ID was not resolved: %v", err)
	}
	for _, invalid := range []string{
		strings.Replace(file, clientID, "/missing-client-id", 1),
		file + "    client_id: conflicting-client\n",
		file + "    use_shared_cimd: true\n",
		strings.Replace(file, clientID, configtest.WriteSettings(t, ""), 1),
	} {
		if _, err := loadTestConfig(t, invalid); err == nil {
			t.Fatal("accepted invalid projected client ID configuration")
		}
	}
}

func TestActionsPeersPresentTheActionServiceSVID(t *testing.T) {
	const group = `action_groups:
  environments:
    title: Environments
    description: same-principal environments
    executor: {kind: environments, description: forwards the caller}
`
	const peer = `
  target: peer:8443
  request_timeout_s: 10
  tls:
    ca_file: /trust/ca.pem
    server_uri: spiffe://agentplane/session-dispatcher
    cert_file: /svid/tls.crt
    key_file: /svid/tls.key
    client_uri: spiffe://agentplane/actions
`
	source := requiredFile + group + "session_delegation_dispatcher:" + peer
	if _, err := loadTestConfig(t, source); err != nil {
		t.Fatal(err)
	}
	for name, invalid := range map[string]string{
		"wrong role": strings.Replace(source, "client_uri: spiffe://agentplane/actions", "client_uri: spiffe://agentplane/app", 1),
		"partial":    strings.Replace(source, "    key_file: /svid/tls.key\n", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, invalid); err == nil {
				t.Fatal("accepted invalid caller authentication")
			}
		})
	}
	// Orchestration peers share the same validation and service role.
	source = strings.ReplaceAll(source, "session_delegation_dispatcher:", "session_dispatcher:")
	source += "history_service:" + peer
	source = strings.Replace(source, "kind: environments, description: forwards the caller", "kind: orchestration_v1, description: test executor, namespace: test-agentplane", 1)
	if _, err := loadTestConfig(t, source); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyServiceMustBeACompleteMutualTLSCallerAsActions(t *testing.T) {
	configtest.CheckPolicyService(t, peertls.ActionsURI, peertls.MCPEdgeURI, func(t *testing.T, block string) (string, error) {
		c, err := loadTestConfig(t, strings.Replace(requiredFile, requiredPolicyService, block, 1))
		return c.settings.GetPolicyService().GetTarget(), err
	})
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	if _, err := loadTestConfig(t, requiredFile+"future_setting: {mode: future}\n"); err != nil {
		t.Fatal(err)
	}
}
