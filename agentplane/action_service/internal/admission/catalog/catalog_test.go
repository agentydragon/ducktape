package catalog

import (
	"errors"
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
	return New(settings.GetActionGroups(), settings.GetExecutionProfiles())
}

func TestResolveFindsOnlyTheActionsOfAvailableGroups(t *testing.T) {
	c, err := parse(`{
		"test-group": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}},
		"test-offline": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
			"available": false}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, group := range c.Groups() {
		group.Actions["test-action"] = ActionDefinition{Description: "the offered Action"}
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

func TestActionNamesRequireExactRPCNames(t *testing.T) {
	actions := map[string]ActionDefinition{
		"ReadMailbox": {RPCMethod: "/agentplane.sessions.Dispatcher/ReadMailbox"},
		"OtherAction": {RPCMethod: "/agentplane.sessions.Dispatcher/OtherAction"},
	}
	group := &Group{
		CallerProfileID: "caller",
		HiddenActions:   map[string]struct{}{"OtherAction": {}},
	}
	offered, err := ApplyGroupProfiles(group, actions)
	if err != nil {
		t.Fatal(err)
	}
	if len(offered) != 2 {
		t.Fatalf("discovery contains aliases as duplicate Actions: %v", offered)
	}
	read, exists := offered["ReadMailbox"]
	if !exists || !slices.Equal(read.AllowedProfiles, []string{"caller"}) {
		t.Fatalf("canonical definition = %+v", read)
	}
	if _, hidden := group.HiddenActions["OtherAction"]; !hidden || len(group.HiddenActions) != 1 {
		t.Fatalf("hidden action changed: %v", group.HiddenActions)
	}
	group.Actions = offered
	group.ResolveDirectTools()
	if profile := group.DirectTools["ReadMailbox"]; profile == nil || *profile != "caller" || len(group.DirectTools) != 1 {
		t.Fatalf("direct tool profile = %v", group.DirectTools)
	}
	if _, ok := offered["read_mailbox"]; ok {
		t.Fatal("legacy alias resolved as a current Action")
	}

	if _, _, err := resolve(&Group{Available: true, Actions: offered}, "sessions", "read_mailbox", false); !errors.Is(err, ErrUnknownAction) {
		t.Fatalf("legacy alias remained submittable: %v", err)
	}

	legacyDirect := &Group{DirectTools: map[string]*string{"read_mailbox": nil}}
	if _, err := ApplyGroupProfiles(legacyDirect, actions); err == nil {
		t.Fatal("accepted a direct tool under a legacy alias")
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
	c, err := New(settings.GetActionGroups(), settings.GetExecutionProfiles())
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
	named := strings.Replace(document, "    service_profile_id:", "    caller_profile_id: test-caller\n    service_profile_id:", 1)
	configured, err := settingstest.Settings(named, profiles)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(configured.GetActionGroups(), configured.GetExecutionProfiles()); err == nil || !strings.Contains(err.Error(), "must allow named Identities") {
		t.Fatalf("reflected caller profile without named Identity opt-in: %v", err)
	}
	profiles["test-caller"].AllowNamedIdentity = new(true)
	configured, err = settingstest.Settings(named, profiles)
	if err != nil {
		t.Fatal(err)
	}
	namedCatalog, err := New(configured.GetActionGroups(), configured.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	namedGroup, _ := namedCatalog.Group("test-sessions")
	offered, err := ApplyGroupProfiles(namedGroup, map[string]ActionDefinition{"Read": {}})
	if err != nil || !slices.Equal(offered["Read"].AllowedProfiles, []string{"test-caller", "test-service"}) {
		t.Fatalf("named caller and legacy service profiles: %v, %v", offered, err)
	}
	callerOnly := strings.Replace(named, "    service_profile_id: test-service\n", "", 1)
	configured, err = settingstest.Settings(callerOnly, profiles)
	if err != nil {
		t.Fatal(err)
	}
	callerCatalog, err := New(configured.GetActionGroups(), configured.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	callerGroup, _ := callerCatalog.Group("test-sessions")
	offered, err = ApplyGroupProfiles(callerGroup, map[string]ActionDefinition{"Read": {}})
	if err != nil || !slices.Equal(offered["Read"].AllowedProfiles, []string{"test-caller"}) {
		t.Fatalf("caller-only reflected Action profiles: %v, %v", offered, err)
	}
	if _, err := settingstest.Settings(strings.Replace(callerOnly, "    caller_profile_id: test-caller\n", "", 1), profiles); err == nil {
		t.Fatal("accepted reflected group without either profile")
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
		return `{"` + key + `": {"title": "t", "description": "d", "executor": ` + executor + `}}`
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
		"oauth_server_id": `{"g": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e", "mcp_config": {"streamable_http": {"url": "https://mcp.test/mcp", "oauth_server_id": "never-print-this"}}}}}`,
		"long title":      `{"g": {"title": "never-print-this` + strings.Repeat("x", 200) + `", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}}}`,
		"direct tool":     `{"g": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}, "direct_tools": ["never-print-this.x"]}}`,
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
	c, err := parse(`{"test-group": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	c.Update("test-group", func(g *Group) { g.Actions["test-action"] = ActionDefinition{Description: "d"} })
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
