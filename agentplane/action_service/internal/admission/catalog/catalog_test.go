package catalog

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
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
		"test-group": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e"},
			"actions": {"test-action": {"description": "the offered Action"}}},
		"test-offline": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e"},
			"available": false, "actions": {"test-action": {"description": "d"}}}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	group, action, err := c.Resolve("test-group", "test-action")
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
		if _, _, err := c.Resolve(unresolved.group, unresolved.action); !errors.Is(err, unresolved.want) {
			t.Errorf("Resolve(%s, %s) = %v, want %v", unresolved.group, unresolved.action, err, unresolved.want)
		}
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
  executor: {kind: session_dispatcher, description: Dispatcher}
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
	c, err := parse(`{"sessions": {"title": "Sessions", "description": "delegated Sessions",
		"executor": {"kind": "session_dispatcher", "description": "forward caller identity"},
		"actions": {"create": {"description": "create a Session"}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	group, _, err := c.Resolve("sessions", "create")
	if err != nil {
		t.Fatal(err)
	}
	if binding, ok := group.Executor.(ServiceBinding); !ok || binding.Kind != SessionDispatcher || binding.Description != "forward caller identity" {
		t.Fatalf("executor = %#v, want a typed Session Dispatcher binding", group.Executor)
	}
	if _, err := parse(`{"sessions": {"title": "Sessions", "description": "delegated Sessions",
		"executor": {"kind": "session_dispatcher", "description": "forward caller identity", "namespace": "unexpected"}}}`); err == nil {
		t.Fatal("accepted an unsupported service executor field")
	}
	if _, err := parse(`{"sessions": {"title": "Sessions", "description": "delegated Sessions",
		"executor": {"kind": "session_delegation", "description": "forward caller identity"}}}`); err == nil {
		t.Fatal("accepted the retired shared executor kind")
	}
}

// CLEANUP(added 2026-12-17): drop the kind string forms once the field is reserved.
func TestExecutorKindReadsEitherFormButNotBoth(t *testing.T) {
	group := func(key, executor string) string {
		return `{"` + key + `": {"title": "t", "description": "d", "executor": ` + executor + `, "actions": {"a": {"description": "an action"}}}}`
	}
	for _, tc := range []struct {
		executor string
		want     Binding
	}{
		{`{"kind": "session_dispatcher", "description": "e"}`, ServiceBinding{Kind: SessionDispatcher, Description: "e"}},
		{`{"executor_kind": "EXECUTOR_KIND_SESSION_DISPATCHER", "description": "e"}`, ServiceBinding{Kind: SessionDispatcher, Description: "e"}},
	} {
		c, err := parse(group("sessions", tc.executor))
		if err != nil {
			t.Fatalf("%s: %v", tc.executor, err)
		}
		if got, _, _ := c.Resolve("sessions", "a"); got.Executor != tc.want {
			t.Errorf("%s read as %#v, want %#v", tc.executor, got.Executor, tc.want)
		}
	}
	for _, kind := range []string{`"kind": "pod"`, `"executor_kind": "EXECUTOR_KIND_POD"`} {
		c, err := parse(group("boxes", `{`+kind+`, "description": "e", "namespace": "test-boxes", "templates": {"box": "test-box"}}`))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if got, _, _ := c.Resolve("boxes", "a"); got.Executor.(PodBinding).Namespace != "test-boxes" {
			t.Errorf("%s read as %#v", kind, got.Executor)
		}
	}
	for _, tc := range []struct{ key, executor, rule string }{
		{"sessions", `{"kind": "session_dispatcher", "executor_kind": "EXECUTOR_KIND_SESSION_DISPATCHER", "description": "e"}`, "executor.kind.one_form"},
		{"sessions", `{"description": "e"}`, "executor.kind.one_form"},
		{"sessions", `{"executor_kind": "EXECUTOR_KIND_SESSION_DELEGATION", "description": "e"}`, "enum.in"},
		{"boxes", `{"executor_kind": "EXECUTOR_KIND_POD", "description": "e", "namespace": "test-boxes"}`, "executor.pod_fields"},
		{"sessions", `{"executor_kind": "EXECUTOR_KIND_ENVIRONMENTS", "description": "e"}`, "settings.service_group"},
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
		"server_id":                 `{"g": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e", "config": {"server_id": "never-print-this"}}}}`,
		"server_id of another type": `{"g": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e", "config": {"server_id": ["never-print-this"]}}}}`,
		"long title":                `{"g": {"title": "never-print-this` + strings.Repeat("x", 200) + `", "description": "d", "executor": {"kind": "mcp", "description": "e"}}}`,
		"direct tool":               `{"g": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e"}, "direct_tools": ["never-print-this.x"]}}`,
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
	c, err := parse(`{"test-group": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e"},
		"actions": {"test-action": {"description": "d"}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	changed := c.Changed()
	held, _, err := c.Resolve("test-group", "test-action")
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
	if _, _, err := c.Resolve("test-group", "test-action"); !errors.Is(err, ErrUnavailable) {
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
    kind: mcp
    description: First mailbox
    presentation_binding_id: mailbox
    presentation_contracts: {threads_get: gmail.threads_get}
second:
  title: Second
  description: Second mailbox
  executor:
    kind: mcp
    description: Second mailbox
    presentation_binding_id: mailbox
    presentation_contracts: {threads_get: gmail.threads_get}
`)
	if err == nil || !strings.Contains(err.Error(), "presentation_binding_id already used") {
		t.Fatalf("expected duplicate binding to be refused, got %v", err)
	}
}

func TestServiceExecutorCannotExposeAnotherGroupsActions(t *testing.T) {
	if _, err := parse(`{"sessions":{"title":"Sessions","description":"Session operations","executor":{"kind":"history","description":"History"}}}`); err == nil {
		t.Fatal("accepted history executor for sessions")
	}
}
