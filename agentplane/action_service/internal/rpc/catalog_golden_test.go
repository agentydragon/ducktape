package rpc

import (
	"encoding/json"
	"maps"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/agentydragon/ducktape/agentplane/testing/yamltest"
	"github.com/bazelbuild/rules_go/go/runfiles"
)

var catalogGoldenRlocation string

// executorKindNames are the stable values used in the catalog view contract.
var executorKindNames = map[action_servicepb.ExecutorKind]string{
	action_servicepb.ExecutorKind_EXECUTOR_KIND_MCP:          "mcp",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_POD:          "pod",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY_WAIT: "history_wait",
	action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC:         "grpc",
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
	settings, err := settingstest.Settings(`action_groups:
  test-history:
    title: Service
    description: Service actions
    caller_profile_id: test-caller
    service_profile_id: test-service
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: RPC, endpoint: test-endpoint, service: agentplane.history_service.HistoryService}
  test-waits:
    title: Service
    description: Service actions
    caller_profile_id: test-caller
    service_profile_id: test-service
    executor: {executor_kind: EXECUTOR_KIND_HISTORY_WAIT, description: RPC, endpoint: test-endpoint}
grpc_endpoints:
  test-endpoint:
    target: test-endpoint:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/history-ingress", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
`, map[string]*actionconfig.ExecutionProfile{
		"test-caller":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Use caller authority")},
		"test-service": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Use service authority")},
	})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	views, err := groupViews(t.Context(), groups, false, true)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]action_servicepb.ExecutorKind{}
	for _, view := range views {
		got[view.GetKey()] = view.GetExecutorKind()
	}
	if want := map[string]action_servicepb.ExecutorKind{
		"test-history": action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC, "test-waits": action_servicepb.ExecutorKind_EXECUTOR_KIND_HISTORY_WAIT,
	}; !maps.Equal(got, want) {
		t.Errorf("executor kinds = %v, want %v", got, want)
	}
}
