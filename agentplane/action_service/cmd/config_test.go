package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"google.golang.org/protobuf/proto"
)

const databaseURLEnv = settingPrefix + "DATABASE_URL=postgres://test-user:never-print-this@test-database/actions"

const databasePool = "database_pool: {max_open: 6, max_idle: 4}\n"

// requiredFile is a deployment's settings file with every setting that has no default.
const requiredRPC = `rpc:
  listen_address: "0.0.0.0:8080"
  tls:
    cert_file: /test/actions.crt
    key_file: /test/actions.key
  spiffe:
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

const requiredMigrations = `background_migrations:
  lease: 60s
  lock_timeout: 1s
  batch_delay: 0s
  pass_delay: 0s
  poll: 1s
  max_retained_wal_bytes: 1073741824
  status_interval: 1s
`

const requiredFile = requiredRPC + requiredPolicyService + requiredMigrations + databasePool + customWorkerTiming + `policy_namespace: test-agentplane
caller_service_account_namespaces: [test-agentplane]
`

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestMCPSettingsRejectAmbiguousBindings(t *testing.T) {
	const group = requiredFile + `action_groups:
  test-group:
    title: Test group
    description: Test description
    executor:
      executor_kind: EXECUTOR_KIND_MCP
      description: Test executor
`
	const http = "      mcp_config: {streamable_http: {url: 'https://mcp.test/mcp', no_auth: {}}}\n"
	if _, err := loadTestConfig(t, group+http); err != nil {
		t.Fatal(err)
	}
	for name, settings := range map[string]string{
		"legacy config":   "      config: {transport: stdio, command: test-command}\n",
		"both transports": strings.Replace(http, "streamable_http:", "stdio: {command: test-command}, streamable_http:", 1),
		"both auth modes": strings.Replace(http, "no_auth: {}", "no_auth: {}, static_bearer_file: /test/bearer", 1),
		"misspelled key":  strings.Replace(http, "no_auth:", "headerz: {}, no_auth:", 1),
		"wrong OAuth ID":  strings.Replace(http, "no_auth: {}", "oauth_server_id: test-other-group", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, group+settings); err == nil {
				t.Fatal("accepted invalid MCP settings")
			}
		})
	}
}

func TestWhatADeploymentLeavesUnsetTakesItsDefault(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.databaseURL == "" || c.settings.GetRpc().GetListenAddress() != "0.0.0.0:8080" || c.settings.GetOperatorOidc() != nil ||
		c.argumentPatternBudget() != time.Second {
		t.Errorf("settings: %v", c.settings)
	}
}

func TestExecutionProfileSettingsTakeTheIDFromTheMapKey(t *testing.T) {
	const settings = requiredFile + `execution_profiles:
  broker:
    execution_mode: EXECUTION_PROFILE_MODE_ACTION_SERVICE
    description: Use service authority.
`
	c, err := loadTestConfig(t, settings)
	if err != nil {
		t.Fatal(err)
	}
	if profile, found := c.actionGroups.Profile("broker"); !found || profile.GetId() != "broker" {
		t.Fatalf("profile = %+v, found = %v", profile, found)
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
		"requires SPIFFE listener": strings.Replace(requiredFile, "  spiffe:\n    ca_file: /test/workload-ca.crt\n", "", 1) + "session_delegation_service: " + peertls.CentralSamplerURI + "\n",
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
      executor_kind: EXECUTOR_KIND_MCP
      description: Test MCP executor.
      mcp_config:
        streamable_http:
          url: https://mcp.test/mcp
          oauth_server_id: test-group
          headers: {X-Test-Header: test}
`

func TestActionGroupsAreReadFromTheFileWithTheirKeysAsWritten(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+testActionGroups)
	if err != nil {
		t.Fatal(err)
	}
	group, ok := c.actionGroups.Group("test-group")
	if !ok || len(group.Actions) != 0 {
		t.Fatal("expected an empty group before discovery")
	}
	binding := group.Executor.(catalog.MCPBinding)
	if got := binding.Config.GetStreamableHttp().GetHeaders()["X-Test-Header"]; got != "test" {
		t.Errorf("MCP header = %q, want test", got)
	}
}

func TestRetiredStaticActionsCannotPopulateTheCatalog(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+testActionGroups+"    actions: {read: {description: Read}}\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.actionGroups.Resolve(t.Context(), "test-group", "read"); !errors.Is(err, catalog.ErrUnknownAction) {
		t.Fatalf("Resolve before discovery = %v, want unknown Action", err)
	}
}

func TestWithoutActionGroupsNoActionResolves(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.actionGroups.Resolve(t.Context(), "test-group", "test-action"); !errors.Is(err, catalog.ErrUnknownAction) {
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
		JWKSTimeout: 10 * time.Second, TokenProfile: operator.ProfileAuthentik,
	}
	if got := operator.SettingsFromConfig(c.settings.GetOperatorOidc()); got != wantOperators {
		t.Errorf("operator settings: %+v", got)
	}
}

func TestThePolicySettingsAreRead(t *testing.T) {
	c, err := loadTestConfig(t, requiredRPC+requiredPolicyService+requiredMigrations+databasePool+customWorkerTiming+`policy_namespace: test-policies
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
	_, key, _ := settingstest.WebPush(t)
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

func TestTheMCPServersAreRead(t *testing.T) {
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
    use_shared_cimd: true
    redirect_uri: https://test-app.example/mcp-linkage/callback
    scopes: [test-write]
`, settingPrefix+"MCP_SERVERS__TEST_REGISTERED__CLIENT_ID=ignored-environment-client")
	if err != nil {
		t.Fatal(err)
	}
	want := &actionconfig.Settings{McpServers: map[string]*actionconfig.McpServer{
		"test_registered": {
			ServerId: new("test_registered"), ServerUrl: new("https://test-mcp.example/mcp"), ClientId: new("test-client"),
			ClientSecretFile: new("/test/client-secret"), RedirectUri: new("https://test-app.example/mcp-linkage/callback"),
			Scopes: []string{"test-read"},
		},
		"test_shared": {
			ServerId: new("test_shared"), ServerUrl: new("https://test-other-mcp.example/mcp"),
			TokenEndpoint: new("https://test-other-mcp.example/token"), UseSharedCimd: new(true),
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
		"missing worker timing":        strings.Replace(requiredFile, customWorkerTiming, "", 1),
		"missing database pool":        strings.Replace(requiredFile, databasePool, "", 1),
		"missing listener":             strings.Replace(requiredFile, requiredRPC, "", 1),
		"no migration settings":        strings.Replace(requiredFile, requiredMigrations, "", 1),
		"no policy namespace":          strings.Replace(requiredFile, "policy_namespace: test-agentplane\n", "", 1),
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
  profile: never-print-this
`,
		"action group":                       requiredFile + strings.Replace(testActionGroups, "oauth_server_id: test-group", "oauth_server_id: never-print-this", 1),
		"MCP OAuth ID of another type":       requiredFile + strings.Replace(testActionGroups, "oauth_server_id: test-group", "oauth_server_id: [never-print-this]", 1),
		"action group field of another type": requiredFile + strings.Replace(testActionGroups, "available: true", "available: never-print-this", 1),
		"executor kind":                      requiredFile + strings.Replace(testActionGroups, "executor_kind: EXECUTOR_KIND_MCP", "executor_kind: never-print-this", 1),
		"executor field of another kind":     requiredFile + strings.Replace(testActionGroups, "executor_kind: EXECUTOR_KIND_MCP", "executor_kind: EXECUTOR_KIND_MCP\n      namespace: never-print-this", 1),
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

func TestAGRPCGroupNamesAnEndpointAServiceAndOnlyItsServiceProfile(t *testing.T) {
	const grpcGroup = `execution_profiles:
  self:
    execution_mode: EXECUTION_PROFILE_MODE_CALLER_IDENTITY
    description: Use the caller's Identity.
  broker:
    execution_mode: EXECUTION_PROFILE_MODE_ACTION_SERVICE
    description: Use service authority.
grpc_endpoints:
  test-backend:
    target: test-backend.agentplane.svc:8080
    request_timeout: 12s
    tls:
      ca_file: /trust/ca.pem
      server_uri: spiffe://agentplane/threads
      cert_file: /svid/actions.crt
      key_file: /svid/actions.key
      client_uri: spiffe://agentplane/actions
action_groups:
  test-threads:
    title: Test threads
    description: Threads on the test backend.
    service_profile_id: broker
    executor:
      executor_kind: EXECUTOR_KIND_GRPC
      description: Calls the test backend.
      endpoint: test-backend
      service: agentplane.thread_service.api.threads.ThreadService
`
	c, err := loadTestConfig(t, requiredFile+grpcGroup)
	if err != nil {
		t.Fatal(err)
	}
	group, _ := c.actionGroups.Group("test-threads")
	if binding := group.Executor.(catalog.ServiceBinding); binding.Endpoint != "test-backend" || binding.Service != "agentplane.thread_service.api.threads.ThreadService" {
		t.Fatalf("test-threads executor = %+v", binding)
	}
	for name, invalid := range map[string]string{
		"unknown endpoint":    strings.Replace(grpcGroup, "endpoint: test-backend", "endpoint: missing", 1),
		"no service":          strings.Replace(grpcGroup, "      service: agentplane.thread_service.api.threads.ThreadService\n", "", 1),
		"no service profile":  strings.Replace(grpcGroup, "    service_profile_id: broker\n", "", 1),
		"caller profile":      strings.Replace(grpcGroup, "    service_profile_id: broker\n", "    caller_profile_id: self\n    service_profile_id: broker\n", 1),
		"caller-mode profile": strings.Replace(grpcGroup, "service_profile_id: broker", "service_profile_id: self", 1),
		"unused endpoint":     grpcGroup[:strings.Index(grpcGroup, "action_groups:\n")],
		"foreign caller":      strings.Replace(grpcGroup, peertls.ActionsURI, peertls.AppURI, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+invalid); err == nil {
				t.Fatal("accepted an invalid grpc group")
			}
		})
	}
}

func TestListenerRequiresExplicitAddressAndAuthentication(t *testing.T) {
	for _, fragment := range []string{
		"rpc: {listen_address: ':8080', tls: {cert_file: /tls/cert, key_file: /tls/key}}\n",
		"rpc: {listen_address: ':8080'}\n",
		"rpc: {listen_address: ':8080', spiffe: {ca_file: /trust/ca.crt}}\n",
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
	const source = requiredFile + `execution_profiles:
  self: {execution_mode: EXECUTION_PROFILE_MODE_CALLER_IDENTITY, description: Use the caller's Identity.}
  broker: {execution_mode: EXECUTION_PROFILE_MODE_ACTION_SERVICE, description: Use service authority.}
action_groups:
  test-sessions:
    title: Test Sessions
    description: Sessions on the test backend.
    service_profile_id: broker
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: Calls the test backend., endpoint: test-backend, service: agentplane.runner_gateway.dispatcher.SessionDispatcherService}
grpc_endpoints:
  test-backend:
    target: test-backend:8443
    request_timeout: 10s
    tls:
      ca_file: /trust/ca.pem
      server_uri: spiffe://agentplane/session-dispatcher
      cert_file: /svid/tls.crt
      key_file: /svid/tls.key
      client_uri: spiffe://agentplane/actions
`
	c, err := loadTestConfig(t, source)
	if err != nil {
		t.Fatal(err)
	}
	if endpoint := c.settings.GetGrpcEndpoints()["test-backend"]; requestTimeout(endpoint) != 10*time.Second || endpoint.GetTls().GetClientUri() != peertls.ActionsURI {
		t.Fatalf("test-backend = %v", endpoint)
	}
	for name, invalid := range map[string]string{
		"missing target":  strings.Replace(source, "    target: test-backend:8443\n", "", 1),
		"missing timeout": strings.Replace(source, "    request_timeout: 10s\n", "", 1),
		"missing SVID":    source[:strings.Index(source, "    tls:\n")],
		"wrong role":      strings.Replace(source, "client_uri: spiffe://agentplane/actions", "client_uri: spiffe://agentplane/app", 1),
		"partial":         strings.Replace(source, "      key_file: /svid/tls.key\n", "", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, invalid); err == nil {
				t.Fatal("accepted invalid caller authentication")
			}
		})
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
