package rpc

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/agentydragon/ducktape/agentplane/testing/yamltest"
	"github.com/bazelbuild/rules_go/go/runfiles"
)

var catalogGoldenRlocation string

// executorKindNames are the stable values used in the catalog view contract.
var executorKindNames = map[action_servicepb.ExecutorKind]string{
	action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP:                "mcp",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_POD:                "pod",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_POLICY:             "policy",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_ENVIRONMENTS:       "environments",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_SESSION_DISPATCHER: "session_dispatcher",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY:            "history",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_THREADS:            "threads",
}

// The explicit view expectations cover settings accepted by both catalog construction and the API projection.
func TestCatalogViewsMatchTheirContractFixtures(t *testing.T) {
	path, err := runfiles.Rlocation(catalogGoldenRlocation)
	if err != nil {
		t.Fatal(err)
	}
	document, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	type fixture struct {
		ActionGroups []struct {
			Name     string           `json:"name"`
			Input    json.RawMessage  `json:"input"`
			Accepted bool             `json:"accepted_by_go"`
			Views    []map[string]any `json:"views"`
		} `json:"action_groups"`
	}
	golden := jsonassert.Decode[fixture](t, document)
	var compared int
	for _, vector := range golden.ActionGroups {
		if vector.Views == nil {
			continue
		}
		if !vector.Accepted {
			t.Fatalf("%q has view expectations but is not accepted by Go", vector.Name)
		}
		groups, err := parseCatalog(yamltest.JSONInput(t, vector.Input))
		if err != nil {
			t.Fatalf("%q is marked accepted by Go but does not parse: %v", vector.Name, err)
		}
		compared++
		t.Run(vector.Name, func(t *testing.T) {
			views, err := groupViews(t.Context(), groups, false, true)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]any{}
			for _, view := range views {
				got[view.GetKey()] = viewContract(view)
			}
			want := map[string]any{}
			for _, view := range vector.Views {
				actions := map[string]any{}
				for _, action := range view["actions"].([]any) {
					actions[action.(map[string]any)["name"].(string)] = action
				}
				view["actions"] = actions
				// Health is reported by an MCP executor at runtime, not configured in this fixture.
				view["health"] = view["health"] != nil
				want[view["key"].(string)] = view
			}
			jsonassert.SameMarshaledValue(t, "catalog views", got, want)
		})
	}
	if compared == 0 {
		t.Fatal("no catalog view has an explicit contract fixture")
	}
}

// viewContract represents an ActionGroup in the stable catalog view fields, with Actions by name.
func viewContract(view *action_servicepb.ActionGroup) map[string]any {
	actions := map[string]any{}
	for _, action := range view.GetActions() {
		actions[action.GetName()] = map[string]any{
			"group": action.GetGroup(), "name": action.GetName(), "description": action.GetDescription(),
			"input_schema": action.GetInputSchema().AsMap(),
		}
	}
	return map[string]any{
		"key": view.GetKey(), "title": view.GetTitle(), "description": view.GetDescription(),
		"executor_kind": executorKindNames[view.GetExecutorKind()], "executor_description": view.GetExecutorDescription(),
		"available": view.GetAvailable(), "health": view.GetHealth() != nil, "actions": actions,
	}
}

func TestServiceDiscoveryFollowsConfiguredKind(t *testing.T) {
	for key, want := range map[string]action_servicepb.ExecutorKind{
		"policy":       action_servicepb.ExecutorKind_EXECUTOR_KIND_POLICY,
		"environments": action_servicepb.ExecutorKind_EXECUTOR_KIND_ENVIRONMENTS,
		"sessions":     action_servicepb.ExecutorKind_EXECUTOR_KIND_SESSION_DISPATCHER,
		"history":      action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY,
	} {
		groups, err := parseCatalog(fmt.Sprintf(`%s:
  title: Service
  description: Service actions
  executor: {executor_kind: %s, description: RPC}
`, key, want))
		if err != nil {
			t.Fatal(err)
		}
		views, err := groupViews(t.Context(), groups, false, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(views) != 1 || views[0].GetExecutorKind() != want {
			t.Errorf("%s: got %v, want %v", key, views, want)
		}
	}
}
