package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"buf.build/go/protovalidate"
	"buf.build/go/protoyaml"
	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

// schemaBase is a valid settings file with two execution profiles, before a case's additions.
const schemaBase = requiredFile + `execution_profiles:
  test-caller: {execution_mode: EXECUTION_PROFILE_MODE_CALLER_IDENTITY, description: Use the caller's authority.}
  test-service: {execution_mode: EXECUTION_PROFILE_MODE_ACTION_SERVICE, description: Use the service's authority.}
`

// svidPeer is a ServicePeer block calling server as client over mutual TLS.
func svidPeer(field, server, client string) string {
	return field + `:
  target: peer.test:8443
  request_timeout: 5s
  tls: {ca_file: /test/ca.pem, server_uri: "` + server + `", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "` + client + `"}
`
}

func group(key, executor string, extra ...string) string {
	return "  " + key + ":\n    title: Test group\n    description: A test group.\n    executor: {executor_kind: EXECUTOR_KIND_" + strings.ToUpper(executor) +
		", description: A test executor.}\n" + strings.Join(extra, "")
}

// endpointBlock is a grpc_endpoints block with one entry, test-endpoint.
const endpointBlock = "grpc_endpoints:\n  test-endpoint:\n    target: peer.test:8443\n    request_timeout: 5s\n" +
	"    tls: {ca_file: /test/ca.pem, server_uri: \"spiffe://agentplane/history-ingress\", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: \"spiffe://agentplane/actions\"}\n"

// serviceGroup is a group of executor kind on test-endpoint, offered under both test profiles.
func serviceGroup(key, executor string) string {
	return "  " + key + ":\n    title: Test group\n    description: A test group.\n" +
		"    caller_profile_id: test-caller\n    service_profile_id: test-service\n    executor: {" + executor + "}\n"
}

func podGroup(key, extra string) string {
	return "  " + key + ":\n    title: Test group\n    description: A test group.\n" +
		"    executor: {executor_kind: EXECUTOR_KIND_POD, description: A test executor., namespace: test-boxes" + extra + "}\n"
}

const (
	directTool   = "    actions:\n      get: {description: A direct tool., allowed_profiles: [test-caller, test-service]}\n    direct_tools: [get]\n"
	testServer   = "mcp_servers:\n  test-server: {server_id: test-server, server_url: \"https://mcp.test/mcp\", redirect_uri: \"https://app.test/callback\""
	testMetadata = "mcp_client_metadata: {url: \"https://actions.test/oauth/client-metadata.json\", client_name: Test}\n"
)

// violatedRules is the rule IDs config.proto's protovalidate rules report for schemaBase plus document.
func violatedRules(t *testing.T, document string) []string {
	t.Helper()
	return documentRules(t, schemaBase+document)
}

func documentRules(t *testing.T, document string) []string {
	t.Helper()
	settings := &actionconfig.Settings{}
	if err := protoyaml.Unmarshal([]byte(document), settings); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return validationRules(t, settings)
}

// validationRules is the rule IDs protovalidate reports for settings.
func validationRules(t *testing.T, settings *actionconfig.Settings) []string {
	t.Helper()
	err := protovalidate.Validate(settings)
	if err == nil {
		return nil
	}
	var invalid *protovalidate.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("validate: %v", err)
	}
	var rules []string
	for _, violation := range invalid.Violations {
		rules = append(rules, violation.Proto.GetRuleId())
	}
	return rules
}

var ownDelegation = "service_delegation: {actors: [{spiffe_id: \"" + peertls.ActionsURI + "\"}]}\n"

func TestTheSchemaAcceptsEachKindOfConfiguration(t *testing.T) {
	for name, document := range map[string]string{
		"no groups": "",
		"service groups": "action_groups:\n" +
			serviceGroup("test-history", "executor_kind: EXECUTOR_KIND_GRPC, description: A test executor., endpoint: test-endpoint, service: agentplane.history_service.HistoryService") +
			serviceGroup("test-waits", "executor_kind: EXECUTOR_KIND_HISTORY_WAIT, description: A test executor., endpoint: test-endpoint") + endpointBlock,
		"mixed-case Action names": "action_groups:\n" + group("test-direct", "mcp",
			"    actions:\n      ReadMailbox: {description: Read a mailbox., allowed_profiles: [test-caller], direct_tool_profile_id: test-caller}\n"+
				"    direct_tools: [ReadMailbox]\n    hidden_actions: [ListMailbox]\n"),
		"mcp, pod and direct tools": "action_groups:\n" +
			"  test-mcp:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {executor_kind: EXECUTOR_KIND_MCP, description: A test executor., presentation_binding_id: test-binding, presentation_contracts: {get: family.get}}\n" +
			podGroup("test-pod", ", templates: {test-box: A box.}, max_timeout: 1800s") +
			group("test-direct", "mcp", "    actions:\n"+
				"      get: {description: Get., allowed_profiles: [test-caller], direct_tool_profile_id: test-caller}\n"+
				"      pinned: {allowed_profiles: [test-caller, test-service], direct_tool_profile_id: test-service}\n"+
				"    direct_tools: [get, pinned]\n    hidden_actions: [old]\n"),
		"registered MCP clients": testServer + ", client_id: test-client}\n" +
			"  test-file: {server_id: test-file, server_url: \"https://mcp.test/mcp\", redirect_uri: \"https://app.test/callback\", client_id_file: /test/client_id}\n",
		"shared CIMD with its metadata": testServer + ", use_shared_cimd: true}\n" + testMetadata,
		"pinned SVID peer":              svidPeer("subscription_dispatcher", peertls.SessionDispatcherURI, peertls.ActionsURI),
		"own delegation":                ownDelegation,
	} {
		t.Run(name, func(t *testing.T) {
			if rules := violatedRules(t, document); len(rules) > 0 {
				t.Errorf("violations %v", rules)
			}
		})
	}
}

func TestTheSchemaRefusesInconsistentConfiguration(t *testing.T) {
	for _, test := range []struct {
		name, document, rule string
	}{
		{"mixed-case group key", "action_groups:\n" + group("Sessions", "mcp"), "string.pattern"},
		{
			"history_wait executor without an endpoint",
			"action_groups:\n" + serviceGroup("test-waits", "executor_kind: EXECUTOR_KIND_HISTORY_WAIT, description: A test executor."), "executor.grpc",
		},
		{
			"mcp executor naming an endpoint",
			"action_groups:\n  test-group:\n    title: Test group\n    description: A test group.\n" +
				"    executor: {executor_kind: EXECUTOR_KIND_MCP, description: A test executor., endpoint: test-endpoint}\n" + endpointBlock,
			"executor.grpc",
		},
		{
			"separator in a direct-tool group key", "action_groups:\n" + group("test__group", "mcp", directTool),
			"settings.direct_tool_separator",
		},
		{"unconfigured profile", "action_groups:\n" + group("test-group", "mcp",
			"    actions:\n      get: {allowed_profiles: [test-missing]}\n"), "settings.allowed_profiles"},
		{"shared CIMD without metadata", testServer + ", use_shared_cimd: true}\n", "settings.mcp_client_metadata"},
		{"metadata without a shared CIMD server", testMetadata, "settings.mcp_client_metadata"},
		{
			"server_id other than its key", strings.Replace(testServer, "test-server:", "test-other:", 1) + ", client_id: test-client}\n",
			"settings.mcp_server_id",
		},
		{
			"subscription_dispatcher at another service",
			svidPeer("subscription_dispatcher", peertls.HistoryIngressURI, peertls.ActionsURI), "settings.subscription_dispatcher",
		},
		{
			"peer presenting another service's SVID",
			svidPeer("github_observer", peertls.GitHubObserverURI, peertls.AppURI), "service_peer.caller",
		},
		{"peer without the Action Service SVID", "github_observer: {target: \"p:1\", request_timeout: 5s}\n", "service_peer.caller"},
		{
			"profile selected for an Action that is not a direct tool", "action_groups:\n" + group("test-group", "mcp",
				"    actions:\n      get: {allowed_profiles: [test-caller], direct_tool_profile_id: test-caller}\n"),
			"action_group.direct_tool_profile",
		},
		{
			"direct tool selecting a profile it does not allow", "action_groups:\n" + group("test-group", "mcp",
				"    actions:\n      get: {allowed_profiles: [test-caller], direct_tool_profile_id: test-service}\n    direct_tools: [get]\n"),
			"action_group.direct_tool_profile",
		},
		{
			"direct tool with two profiles and no selection", "action_groups:\n" + group("test-group", "mcp", directTool),
			"action_group.direct_tool_profile_required",
		},
		{
			"hidden direct tool", "action_groups:\n" + group("test-group", "mcp", "    direct_tools: [get]\n    hidden_actions: [get]\n"),
			"action_group.hidden_direct_tool",
		},
		{
			"pod executor with an MCP field", "action_groups:\n" + podGroup("test-group", ", templates: {test-box: A box.}, max_timeout: 1800s, presentation_binding_id: b"),
			"executor.mcp_fields",
		},
		{"presentation binding without contracts", "action_groups:\n  test-group:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {executor_kind: EXECUTOR_KIND_MCP, description: A test executor., presentation_binding_id: test-binding}\n", "executor.presentation"},
		{"pod executor without templates", "action_groups:\n" + podGroup("test-group", ""), "executor.pod_fields"},
		{"mcp executor with a pod limit", "action_groups:\n  test-group:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {executor_kind: EXECUTOR_KIND_MCP, description: A test executor., max_output_bytes: 10}\n", "executor.pod_fields"},
		{"mcp executor with a namespace", "action_groups:\n  test-group:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {executor_kind: EXECUTOR_KIND_MCP, description: A test executor., namespace: test-boxes}\n", "executor.namespace"},
		{"Action without a description or profiles", "action_groups:\n" + group("test-group", "mcp",
			"    actions:\n      get: {title: Get}\n"), "action.profile_override"},
		{"client_id and shared CIMD", testServer + ", client_id: test-client, use_shared_cimd: true}\n", "mcp_server.client"},
		{
			"shared CIMD with a client secret", testServer + ", use_shared_cimd: true, client_secret_file: /test/secret}\n" + testMetadata,
			"mcp_server.shared_cimd_secret",
		},
		{
			"own delegation listing a method",
			strings.Replace(ownDelegation, "]}", "], methods: [/agentplane.action_service.ActionService/GetActionRequest]}", 1),
			"settings.service_delegation",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if rules := violatedRules(t, test.document); !slices.Contains(rules, test.rule) {
				t.Errorf("violations %v; want %s", rules, test.rule)
			}
		})
	}
}

func TestAnExecutionProfileRequiresAMode(t *testing.T) {
	settings := &actionconfig.Settings{}
	if err := protoyaml.Unmarshal([]byte(requiredFile+"execution_profiles:\n  test-profile: {description: No mode.}\n"), settings); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if rules := validationRules(t, settings); !slices.Contains(rules, "required") {
		t.Errorf("violations %v; want required", rules)
	}
}
