package catalog

import (
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// parse decodes document as the service decodes its settings file, and builds the catalog.
func parse(document string) (*Catalog, error) {
	var settings Settings
	decoder := yaml.NewDecoder(strings.NewReader(document))
	decoder.KnownFields(true)
	if err := decoder.Decode(&settings); err != nil {
		return nil, err
	}
	return New(settings, nil, testPatternBudget)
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
	var settings Settings
	if err := yaml.Unmarshal([]byte(`
sessions:
  title: Sessions
  description: Control a Session
  executor: {kind: session_dispatcher, description: Dispatcher}
  direct_tools: [change_model]
`), &settings); err != nil {
		t.Fatal(err)
	}
	profiles := ExecutionProfiles{
		"user":     {Mode: "caller_identity", Description: "Use caller authority"},
		"operator": {Mode: "action_service", Description: "Use service authority"},
	}
	for _, tc := range []struct {
		allowed []string
		pin     *string
		valid   bool
	}{
		{[]string{"user"}, nil, true},
		{[]string{"user", "operator"}, nil, false},
		{[]string{"user", "operator"}, new("user"), true},
		{[]string{"operator"}, new("user"), false},
	} {
		group := settings["sessions"]
		group.Actions = map[string]actionSettings{"change_model": {AllowedProfiles: &tc.allowed, DirectToolProfileID: tc.pin}}
		settings["sessions"] = group
		if _, err := New(settings, profiles, testPatternBudget); (err == nil) != tc.valid {
			t.Errorf("direct tool with profiles %v: err = %v", tc.allowed, err)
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

// New's own refusals of what yaml.v3 decodes; config_test holds yaml.v3's.
func TestRefusalsDoNotEchoValues(t *testing.T) {
	for name, document := range map[string]string{
		"server_id":                 `{"g": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e", "config": {"server_id": "never-print-this"}}}}`,
		"server_id of another type": `{"g": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e", "config": {"server_id": ["never-print-this"]}}}}`,
		"long title":                `{"g": {"title": "never-print-this` + strings.Repeat("x", 200) + `", "description": "d", "executor": {"kind": "mcp", "description": "e"}}}`,
		"direct tool":               `{"g": {"title": "t", "description": "d", "executor": {"kind": "mcp", "description": "e"}, "direct_tools": ["never-print-this.x"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			var settings Settings
			if err := yaml.Unmarshal([]byte(document), &settings); err != nil {
				t.Fatal(err)
			}
			_, err := New(settings, nil, testPatternBudget)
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
