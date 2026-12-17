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
  test-caller: {mode: caller_identity, description: Use the caller's authority.}
  test-service: {mode: action_service, description: Use the service's authority.}
`

// svidPeer is a ServicePeer block calling server as client over mutual TLS.
func svidPeer(field, server, client string) string {
	return field + `:
  target: peer.test:8443
  request_timeout_s: 5
  tls: {ca_file: /test/ca.pem, server_uri: "` + server + `", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "` + client + `"}
`
}

func group(key, executor string, extra ...string) string {
	return "  " + key + ":\n    title: Test group\n    description: A test group.\n    executor: {kind: " + executor +
		", description: A test executor.}\n" + strings.Join(extra, "")
}

func podGroup(key, extra string) string {
	return "  " + key + ":\n    title: Test group\n    description: A test group.\n" +
		"    executor: {kind: pod, description: A test executor., namespace: test-boxes" + extra + "}\n"
}

const (
	orchestrationGroup = "action_groups:\n  orchestration_v1:\n    title: Test group\n    description: A test group.\n" +
		"    executor: {kind: orchestration_v1, description: A test executor., namespace: test-agentplane}\n"
	directTool   = "    actions:\n      get: {description: A direct tool., allowed_profiles: [test-caller, test-service]}\n    direct_tools: [get]\n"
	testServer   = "mcp_servers:\n  test-server: {server_id: test-server, server_url: \"https://mcp.test/mcp\", redirect_uri: \"https://app.test/callback\""
	testMetadata = "mcp_client_metadata: {url: \"https://actions.test/oauth/client-metadata.json\", client_name: Test}\n"
)

var orchestration = orchestrationGroup + svidPeer("session_dispatcher", peertls.SessionDispatcherURI, peertls.ActionsURI) +
	svidPeer("history_service", peertls.HistoryIngressURI, peertls.ActionsURI)

// violatedRules is the rule IDs config.proto's protovalidate rules report for schemaBase plus document.
func violatedRules(t *testing.T, document string) []string {
	t.Helper()
	settings := &actionconfig.Settings{}
	if err := protoyaml.Unmarshal([]byte(schemaBase+document), settings); err != nil {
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

func TestTheSchemaAcceptsEachKindOfConfiguration(t *testing.T) {
	for name, document := range map[string]string{
		"no groups":                    "",
		"orchestration with its peers": orchestration,
		"service groups": "action_groups:\n" + group("sessions", "session_dispatcher") + group("history", "history") +
			group("environments", "environments"),
		"mcp, pod and direct tools": "action_groups:\n" +
			"  test-mcp:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {kind: mcp, description: A test executor., presentation_binding_id: test-binding, presentation_contracts: {get: family.get}}\n" +
			podGroup("test-pod", ", templates: {test-box: A box.}") +
			group("test-direct", "mcp", "    actions:\n"+
				"      get: {description: Get., allowed_profiles: [test-caller], direct_tool_profile_id: test-caller}\n"+
				"      pinned: {allowed_profiles: [test-caller, test-service], direct_tool_profile_id: test-service}\n"+
				"    direct_tools: [get, pinned]\n    hidden_actions: [old]\n"),
		"registered MCP clients": testServer + ", client_id: test-client}\n" +
			"  test-file: {server_id: test-file, server_url: \"https://mcp.test/mcp\", redirect_uri: \"https://app.test/callback\", client_id_file: /test/client_id}\n",
		"shared CIMD with its metadata":                testServer + ", use_shared_cimd: true}\n" + testMetadata,
		"shared_cimd with its metadata":                testServer + ", shared_cimd: {}}\n" + testMetadata,
		"registered client with use_shared_cimd false": testServer + ", client_id: test-client, use_shared_cimd: false}\n",
		"pinned SVID peers": svidPeer("environment_service", peertls.SandboxControllerURI, peertls.ActionsURI) +
			svidPeer("session_service_dispatcher", peertls.SessionDispatcherURI, peertls.ActionsURI) +
			svidPeer("session_service_history", peertls.HistoryIngressURI, peertls.ActionsURI) +
			svidPeer("session_delegation_dispatcher", peertls.SessionDispatcherURI, peertls.ActionsURI),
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
		{"orchestration without session_dispatcher", orchestrationGroup +
			svidPeer("history_service", peertls.HistoryIngressURI, peertls.ActionsURI), "settings.session_dispatcher"},
		{
			"history_service without orchestration",
			svidPeer("history_service", peertls.HistoryIngressURI, peertls.ActionsURI), "settings.history_service",
		},
		{
			"orchestration in another namespace", strings.Replace(orchestration, "namespace: test-agentplane", "namespace: other-test", 1),
			"settings.orchestration_namespace",
		},
		{"service executor under another group", "action_groups:\n" + group("history", "session_dispatcher"), "settings.service_group"},
		{
			"separator in a direct-tool group key", "action_groups:\n" + group("test__group", "mcp", directTool),
			"settings.direct_tool_separator",
		},
		{"unconfigured profile", "action_groups:\n" + group("test-group", "mcp",
			"    actions:\n      get: {allowed_profiles: [test-missing]}\n"), "settings.allowed_profiles"},
		{"shared CIMD without metadata", testServer + ", use_shared_cimd: true}\n", "settings.mcp_client_metadata"},
		{"shared_cimd without metadata", testServer + ", shared_cimd: {}}\n", "settings.mcp_client_metadata"},
		{"metadata without a shared CIMD server", testMetadata, "settings.mcp_client_metadata"},
		{
			"server_id other than its key", strings.Replace(testServer, "test-server:", "test-other:", 1) + ", client_id: test-client}\n",
			"settings.mcp_server_id",
		},
		{
			"environment_service at another service",
			svidPeer("environment_service", peertls.SessionDispatcherURI, peertls.ActionsURI), "settings.environment_service",
		},
		{
			"session_service_dispatcher at another service",
			svidPeer("session_service_dispatcher", peertls.HistoryIngressURI, peertls.ActionsURI), "settings.session_service_dispatcher",
		},
		{
			"peer presenting another service's SVID",
			svidPeer("session_delegation_history", peertls.HistoryIngressURI, peertls.AppURI), "service_peer.caller",
		},
		{"peer without the Action Service SVID", "session_delegation_history: {target: \"p:1\", request_timeout_s: 5}\n", "service_peer.caller"},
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
			"pod executor with an MCP field", "action_groups:\n" + podGroup("test-group", ", templates: {test-box: A box.}, presentation_binding_id: b"),
			"executor.mcp_fields",
		},
		{"presentation binding without contracts", "action_groups:\n  test-group:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {kind: mcp, description: A test executor., presentation_binding_id: test-binding}\n", "executor.presentation"},
		{"pod executor without templates", "action_groups:\n" + podGroup("test-group", ""), "executor.pod_fields"},
		{"mcp executor with a pod limit", "action_groups:\n  test-group:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {kind: mcp, description: A test executor., max_output_bytes: 10}\n", "executor.pod_fields"},
		{"mcp executor with a namespace", "action_groups:\n  test-group:\n    title: Test group\n    description: A test group.\n" +
			"    executor: {kind: mcp, description: A test executor., namespace: test-boxes}\n", "executor.namespace"},
		{
			"pod executor with presets", "action_groups:\n" + podGroup("test-group", ", templates: {test-box: A box.}, presets: {test-preset: {}}"),
			"executor.presets",
		},
		{"Action without a description or profiles", "action_groups:\n" + group("test-group", "mcp",
			"    actions:\n      get: {title: Get}\n"), "action.profile_override"},
		{"client_id and shared CIMD", testServer + ", client_id: test-client, use_shared_cimd: true}\n", "mcp_server.client"},
		{"shared_cimd and use_shared_cimd", testServer + ", shared_cimd: {}, use_shared_cimd: true}\n" + testMetadata, "mcp_server.client"},
		{"no client", testServer + "}\n", "mcp_server.client"},
		{
			"shared_cimd with a client secret", testServer + ", shared_cimd: {}, client_secret_file: /test/secret}\n" + testMetadata,
			"mcp_server.shared_cimd_secret",
		},
		{
			"shared CIMD with a client secret", testServer + ", use_shared_cimd: true, client_secret_file: /test/secret}\n" + testMetadata,
			"mcp_server.shared_cimd_secret",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if rules := violatedRules(t, test.document); !slices.Contains(rules, test.rule) {
				t.Errorf("violations %v; want %s", rules, test.rule)
			}
		})
	}
}

func TestAnExecutionProfileSetsExactlyOneModeForm(t *testing.T) {
	for name, profile := range map[string]string{
		"both forms": "{mode: caller_identity, execution_mode: EXECUTION_PROFILE_MODE_CALLER_IDENTITY, description: Both.}",
		"neither":    "{description: Neither.}",
	} {
		t.Run(name, func(t *testing.T) {
			settings := &actionconfig.Settings{}
			if err := protoyaml.Unmarshal([]byte(requiredFile+"execution_profiles:\n  test-profile: "+profile+"\n"), settings); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if rules := validationRules(t, settings); !slices.Contains(rules, "message.oneof") {
				t.Errorf("violations %v; want message.oneof", rules)
			}
		})
	}
}
