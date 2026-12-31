package catalog

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/agentydragon/ducktape/agentplane/testing/yamltest"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"google.golang.org/protobuf/encoding/protojson"
)

// golden.json holds explicit catalog and argument-validation contract vectors for this Go service.
//
//go:embed golden.json
var contractVectors []byte

func TestActionGroupsMatchGoContract(t *testing.T) {
	type fixture struct {
		ActionGroups []struct {
			Name     string          `json:"name"`
			Input    json.RawMessage `json:"input"`
			Accepted bool            `json:"accepted_by_go"`
			Held     json.RawMessage `json:"held"`
		} `json:"action_groups"`
	}
	for _, vector := range jsonassert.Decode[fixture](t, contractVectors).ActionGroups {
		t.Run(vector.Name, func(t *testing.T) {
			c, err := parse(yamltest.JSONInput(t, vector.Input))
			accepted := err == nil
			if accepted != vector.Accepted {
				t.Fatalf("accepted = %v, parse error = %v; want accepted = %v", accepted, err, vector.Accepted)
			}
			if !accepted {
				return
			}
			if len(vector.Held) == 0 {
				t.Fatal("accepted vector has no expected catalog")
			}
			jsonassert.SameMarshaledValue(t, "catalog", dump(t, c), vector.Held)
		})
	}
}

// dump is the catalog's settings with defaults and absent values made explicit.
func dump(t *testing.T, c *Catalog) map[string]any {
	t.Helper()
	groups := map[string]any{}
	for key, g := range c.groups {
		var executor map[string]any
		switch binding := g.Executor.(type) {
		case MCPBinding:
			config, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(binding.Config)
			if err != nil {
				t.Fatal(err)
			}
			executor = map[string]any{"kind": "mcp", "description": binding.Description, "config": json.RawMessage(config)}
		case PodBinding:
			executor = map[string]any{
				"kind": "pod", "description": binding.Description, "namespace": binding.Namespace,
				"templates": binding.Templates, "max_timeout_seconds": binding.MaxTimeoutSeconds,
				"max_output_bytes": binding.MaxOutputBytes,
			}
		}
		actions := map[string]any{}
		for name, action := range g.Actions {
			var annotations map[string]any
			if a := action.Annotations; a != nil {
				annotations = map[string]any{
					"title": a.Title, "read_only_hint": a.ReadOnlyHint, "destructive_hint": a.DestructiveHint,
					"idempotent_hint": a.IdempotentHint, "open_world_hint": a.OpenWorldHint,
				}
			}
			actions[name] = map[string]any{
				"description": action.Description, "input_schema": action.InputSchema, "title": action.Title,
				"annotations": annotations,
			}
		}
		var directTools []string
		for tool := range g.DirectTools {
			directTools = append(directTools, tool)
		}
		slices.Sort(directTools)
		groups[key] = map[string]any{
			"title": g.Title, "description": g.Description, "executor": executor, "available": g.Available,
			"actions": actions, "direct_tools": directTools,
		}
	}
	return groups
}

func TestArgumentsMatchGoContract(t *testing.T) {
	type fixture struct {
		Arguments []struct {
			Name      string          `json:"name"`
			Schema    json.RawMessage `json:"schema"`
			Arguments json.RawMessage `json:"arguments"`
			Outcome   string          `json:"go_outcome"`
		} `json:"arguments"`
	}
	for _, vector := range jsonassert.Decode[fixture](t, contractVectors).Arguments {
		t.Run(vector.Name, func(t *testing.T) {
			arguments, err := jsonschema.UnmarshalJSON(bytes.NewReader(vector.Arguments))
			if err != nil {
				t.Fatal(err)
			}
			var got string
			validation, compiled := inspectSchema(vector.Schema, testPatternBudget)
			definition := ActionDefinition{InputSchema: vector.Schema, InputSchemaValidation: validation, Arguments: compiled}
			switch err := definition.CheckArguments(t.Context(), arguments); {
			case err == nil:
				got = "satisfied"
			case errors.Is(err, ErrInvalidArguments):
				got = "not_satisfied"
			default:
				got = "fault"
			}
			if got != vector.Outcome {
				t.Errorf("got %s; want %s", got, vector.Outcome)
			}
		})
	}
}
