package catalog

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	protosettingstest "github.com/agentydragon/ducktape/agentplane/protosettings/settingstest" // collides with the Action Service settingstest
)

// parse decodes document, the `action_groups` setting, as the service decodes and checks its settings file, and builds
// the catalog.
func parse(document string) (*Catalog, error) { return parseWith(document, nil) }

func parseWith(document string, profiles map[string]*actionconfig.ExecutionProfile) (*Catalog, error) {
	settings, err := settingstest.ActionGroups(document, profiles)
	if err != nil {
		return nil, err
	}
	return New(settings.GetActionGroups(), settings.GetExecutionProfiles(), testPatternBudget)
}

func TestResolveFindsOnlyTheActionsOfAvailableGroups(t *testing.T) {
	c, err := parse(`{
		"test-group": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
			"actions": {"test-action": {"description": "the offered Action"}}},
		"test-offline": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
			"available": false, "actions": {"test-action": {"description": "d"}}}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	group, action, err := c.Resolve(t.Context(), "test-group", "test-action")
	if err != nil || group.Title != "t" || action.Description != "the offered Action" {
		t.Errorf("Resolve = %+v, %+v, %v", group, action, err)
	}
	for _, unresolved := range []struct {
		group, action string
		want          error
	}{
		{"test-unknown", "test-action", ErrUnknownAction},
		{"test-group", "test-unknown", ErrUnknownAction},
		{"test-offline", "test-action", ErrUnavailable},
		{"test-offline", "test-unknown", ErrUnavailable},
	} {
		if _, _, err := c.Resolve(t.Context(), unresolved.group, unresolved.action); !errors.Is(err, unresolved.want) {
			t.Errorf("Resolve(%s, %s) = %v, want %v", unresolved.group, unresolved.action, err, unresolved.want)
		}
	}
}

func TestActionNamesAllowRPCMethodCaseWithoutChangingKeyValidation(t *testing.T) {
	for _, name := range []string{"ReadMailbox", "create_session", "A", "a1-B"} {
		if !IsActionName(name) {
			t.Errorf("IsActionName(%q) = false", name)
		}
	}
	for _, name := range []string{"", "1Read", "read mailbox", "Read.Mailbox", "RéadMailbox", strings.Repeat("A", maxKeyLength+1)} {
		if IsActionName(name) {
			t.Errorf("IsActionName(%q) = true", name)
		}
	}
	for _, name := range []string{"sessions", "test-group"} {
		if !IsKey(name) {
			t.Errorf("IsKey(%q) = false", name)
		}
	}
	for _, name := range []string{"Sessions", "ReadMailbox"} {
		if IsKey(name) {
			t.Errorf("IsKey(%q) = true; group and profile keys remain lowercase", name)
		}
	}
}

func TestAliasesShareOneDiscoveryEntryAndNormalizeConfiguration(t *testing.T) {
	actions := map[string]ActionDefinition{
		"ReadMailbox": {Aliases: []string{"read_mailbox"}, RPCMethod: "/agentplane.sessions.Dispatcher/ReadMailbox"},
		"OtherAction": {Aliases: []string{"other_action"}, RPCMethod: "/agentplane.sessions.Dispatcher/OtherAction"},
	}
	group := &Group{
		ActionProfileOverrides: map[string][]string{"read_mailbox": {"caller"}},
		HiddenActions:          map[string]struct{}{"other_action": {}},
		DirectTools:            map[string]*string{"read_mailbox": nil},
		DirectToolProfilePins:  map[string]*string{"read_mailbox": nil},
	}
	offered, err := ApplyActionProfileOverrides(group, actions)
	if err != nil {
		t.Fatal(err)
	}
	if len(offered) != 2 {
		t.Fatalf("discovery contains aliases as duplicate Actions: %v", offered)
	}
	read, exists := offered["ReadMailbox"]
	if !exists || read.CanonicalName != "ReadMailbox" || !slices.Equal(read.AllowedProfiles, []string{"caller"}) {
		t.Fatalf("canonical definition = %+v", read)
	}
	if _, hidden := group.HiddenActions["OtherAction"]; !hidden || len(group.HiddenActions) != 1 {
		t.Fatalf("hidden aliases were not normalized: %v", group.HiddenActions)
	}
	if profile := group.DirectTools["ReadMailbox"]; profile == nil || *profile != "caller" || len(group.DirectTools) != 1 {
		t.Fatalf("direct tool profile = %v", group.DirectTools)
	}
	canonical, resolved, ok := FindAction(offered, "read_mailbox")
	if !ok || canonical != "ReadMailbox" || resolved.RPCMethod != read.RPCMethod {
		t.Fatalf("alias resolved to %q, %+v, %v", canonical, resolved, ok)
	}

	hiddenAlias := &Group{Available: true, Actions: offered, HiddenActions: map[string]struct{}{"read_mailbox": {}}}
	if _, _, err := resolve(hiddenAlias, "sessions", "ReadMailbox", false); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("hidden alias was newly submittable: %v", err)
	}
	if _, historical, err := resolve(hiddenAlias, "sessions", "read_mailbox", true); err != nil || historical.RPCMethod != read.RPCMethod {
		t.Fatalf("hidden admitted alias lost its RPC route: %+v, %v", historical, err)
	}

	conflictingProfiles := &Group{ActionProfileOverrides: map[string][]string{
		"ReadMailbox": {"caller"}, "read_mailbox": {"service"},
	}}
	if _, err := ApplyActionProfileOverrides(conflictingProfiles, actions); err == nil {
		t.Fatal("accepted conflicting profile settings through Action aliases")
	}
	hiddenDirect := &Group{
		HiddenActions: map[string]struct{}{"read_mailbox": {}},
		DirectTools:   map[string]*string{"ReadMailbox": nil},
	}
	if _, err := ApplyActionProfileOverrides(hiddenDirect, actions); err == nil {
		t.Fatal("accepted a direct tool hidden through its RPC alias")
	}
}

func TestDirectToolsResolveTheConfiguredProfile(t *testing.T) {
	profiles := map[string]*actionconfig.ExecutionProfile{
		"user":     {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Use caller authority")},
		"operator": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Use service authority")},
	}
	for _, tc := range []struct {
		allowed, pin string
		want         *string
	}{
		{allowed: "[user]", want: new("user")},
		{allowed: "[user, operator]"},
		{allowed: "[user, operator]", pin: "user", want: new("user")},
		{allowed: "[operator]", pin: "user"},
	} {
		pin := ""
		if tc.pin != "" {
			pin = ", direct_tool_profile_id: " + tc.pin
		}
		c, err := parseWith(fmt.Sprintf(`
sessions:
  title: Sessions
  description: Control a Session
  executor: {executor_kind: EXECUTOR_KIND_MCP, description: Test executor}
  actions: {change_model: {allowed_profiles: %s%s}}
  direct_tools: [change_model]
`, tc.allowed, pin), profiles)
		if (err == nil) != (tc.want != nil) {
			t.Errorf("direct tool with profiles %s pinned to %q: err = %v", tc.allowed, tc.pin, err)
			continue
		}
		if err != nil {
			continue
		}
		if group, _ := c.Group("sessions"); *group.DirectTools["change_model"] != *tc.want {
			t.Errorf("direct tool with profiles %s pinned to %q uses %q", tc.allowed, tc.pin, *group.DirectTools["change_model"])
		}
	}
}

func TestServiceBindingIsStrictAndTyped(t *testing.T) {
	profiles := map[string]*actionconfig.ExecutionProfile{
		"test-caller":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Use caller authority")},
		"test-service": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Use service authority")},
	}
	const document = `action_groups:
  test-sessions:
    title: Sessions
    description: Sessions on the test endpoint
    caller_profile_id: test-caller
    service_profile_id: test-service
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: forward caller identity, endpoint: test-endpoint, service: agentplane.runner_gateway.dispatcher.SessionDispatcherService}
grpc_endpoints:
  test-endpoint:
    target: test-endpoint:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/session-dispatcher", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
`
	settings, err := settingstest.Settings(document, profiles)
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(settings.GetActionGroups(), settings.GetExecutionProfiles(), testPatternBudget)
	if err != nil {
		t.Fatal(err)
	}
	group, _ := c.Group("test-sessions")
	want := ServiceBinding{
		Kind: action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC, Description: "forward caller identity",
		Endpoint: "test-endpoint", Service: "agentplane.runner_gateway.dispatcher.SessionDispatcherService",
	}
	if binding, ok := group.Executor.(ServiceBinding); !ok || binding != want {
		t.Fatalf("executor = %#v, want %#v", group.Executor, want)
	}
	if _, err := settingstest.Settings(strings.Replace(document, "endpoint: test-endpoint,", "endpoint: test-endpoint, namespace: unexpected,", 1), profiles); err == nil {
		t.Fatal("accepted an unsupported service executor field")
	}
	if _, err := parse(`{"sessions": {"title": "Sessions", "description": "delegated Sessions",
		"executor": {"executor_kind": "EXECUTOR_KIND_SESSION_DELEGATION", "description": "forward caller identity"}}}`); err == nil {
		t.Fatal("accepted the retired shared executor kind")
	}
}

func TestExecutorKindValidation(t *testing.T) {
	group := func(key, executor string) string {
		return `{"` + key + `": {"title": "t", "description": "d", "executor": ` + executor + `, "actions": {"a": {"description": "an action"}}}}`
	}
	for _, tc := range []struct{ key, executor, rule string }{
		{"sessions", `{"description": "e"}`, "required"},
		{"sessions", `{"executor_kind": 4, "description": "e"}`, "enum.in"},
		{"boxes", `{"executor_kind": "EXECUTOR_KIND_POD", "description": "e", "namespace": "test-boxes"}`, "executor.pod_fields"},
	} {
		_, err := parse(group(tc.key, tc.executor))
		if got := protosettingstest.RuleIDs(t, err); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%s violated %v, want [%s]", tc.executor, got, tc.rule)
		}
	}
}

// Refusals of the schema and of New.
func TestRefusalsDoNotEchoValues(t *testing.T) {
	for name, document := range map[string]string{
		"server_id":                 `{"g": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e", "config": {"server_id": "never-print-this"}}}}`,
		"server_id of another type": `{"g": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e", "config": {"server_id": ["never-print-this"]}}}}`,
		"long title":                `{"g": {"title": "never-print-this` + strings.Repeat("x", 200) + `", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}}}`,
		"direct tool":               `{"g": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}, "direct_tools": ["never-print-this.x"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parse(document)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), "never-print-this") {
				t.Errorf("the error carries a value: %v", err)
			}
		})
	}
}

func TestAnUpdateReplacesTheGroupAndWakesTheReadersWaitingForIt(t *testing.T) {
	c, err := parse(`{"test-group": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
		"actions": {"test-action": {"description": "d"}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	changed := c.Changed()
	held, _, err := c.Resolve(t.Context(), "test-group", "test-action")
	if err != nil {
		t.Fatal(err)
	}
	c.Update("test-group", func(group *Group) { group.Available = false })
	select {
	case <-changed:
	default:
		t.Error("the Update woke no reader")
	}
	if !held.Available {
		t.Error("the group a reader held changed under it")
	}
	if _, _, err := c.Resolve(t.Context(), "test-group", "test-action"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Resolve after the Update = %v, want %v", err, ErrUnavailable)
	}
	select {
	case <-c.Changed():
		t.Error("a reader waiting from now on is woken before the next Update")
	default:
	}
}

func TestPresentationBindingsMustBeUniqueAcrossMounts(t *testing.T) {
	_, err := parse(`
first:
  title: First
  description: First mailbox
  executor:
    executor_kind: EXECUTOR_KIND_MCP
    description: First mailbox
    presentation_binding_id: mailbox
    presentation_contracts: {threads_get: gmail.threads_get}
second:
  title: Second
  description: Second mailbox
  executor:
    executor_kind: EXECUTOR_KIND_MCP
    description: Second mailbox
    presentation_binding_id: mailbox
    presentation_contracts: {threads_get: gmail.threads_get}
`)
	if err == nil || !strings.Contains(err.Error(), "presentation_binding_id already used") {
		t.Fatalf("expected duplicate binding to be refused, got %v", err)
	}
}
