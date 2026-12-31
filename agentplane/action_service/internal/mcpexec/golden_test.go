package mcpexec

import (
	_ "embed"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// golden.json holds MCP binding configs, tool lists, and tool results with their expected Go behavior.
//
//go:embed golden.json
var goldenJSON []byte

type golden struct {
	Configs []struct {
		Name   string          `json:"name"`
		Config json.RawMessage `json:"config"`
		Valid  bool            `json:"valid"`
	} `json:"configs"`
	Tools []struct {
		Name    string            `json:"name"`
		Tools   []json.RawMessage `json:"tools"`
		Invalid bool              `json:"invalid"`
		Actions json.RawMessage   `json:"actions"`
	} `json:"tools"`
	Results []struct {
		Name    string          `json:"name"`
		Result  json.RawMessage `json:"result"`
		Stored  json.RawMessage `json:"stored"`
		Unknown bool            `json:"unknown"`
	} `json:"results"`
}

func TestBindingsMatchExpectedAcceptance(t *testing.T) {
	for _, vector := range jsonassert.Decode[golden](t, goldenJSON).Configs {
		t.Run(vector.Name, func(t *testing.T) {
			_, err := parseLegacyServer(vector.Config)
			if (err == nil) != vector.Valid {
				t.Fatalf("valid = %v; parseServer error = %v", vector.Valid, err)
			}
			// A config can hold a credential, so a refusal names fields, never a value but the words of the
			// transport and auth vocabularies.
			for _, value := range stringValues(t, vector.Config) {
				if err != nil && value != "" && !slices.Contains(vocabulary, value) && strings.Contains(err.Error(), value) {
					t.Errorf("the refusal %q quotes the value %q", err, value)
				}
			}
		})
	}
}

var vocabulary = []string{"stdio", "streamable-http", "none", "oauth", "static_bearer"}

// stringValues are the strings a JSON document holds as values.
func stringValues(t *testing.T, document json.RawMessage) []string {
	t.Helper()
	var values []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			values = append(values, v)
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(jsonassert.Decode[any](t, document))
	return values
}

func TestToolsAreMirroredAsActions(t *testing.T) {
	for _, vector := range jsonassert.Decode[golden](t, goldenJSON).Tools {
		t.Run(vector.Name, func(t *testing.T) {
			listed := make([]*mcp.Tool, len(vector.Tools))
			for i, wire := range vector.Tools {
				if err := json.Unmarshal(wire, &listed[i]); err != nil {
					t.Fatal(err)
				}
			}
			tools, _, err := mirror(listed, time.Second)
			if vector.Invalid {
				if _, refused := err.(*invalidCatalogError); !refused {
					t.Fatalf("mirror() = %v, %v; expected invalid catalog", tools, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]any{}
			for name, tool := range tools {
				got[name] = actionView(tool)
			}
			jsonassert.SameMarshaledValue(t, "mirrored actions", got, vector.Actions)
		})
	}
}

// actionView is the JSON view of a mirrored tool's ActionDefinition.
func actionView(tool tool) map[string]any {
	d := tool.definition
	var annotations map[string]any
	if a := d.Annotations; a != nil {
		annotations = map[string]any{
			"title": a.Title, "read_only_hint": a.ReadOnlyHint, "destructive_hint": a.DestructiveHint,
			"idempotent_hint": a.IdempotentHint, "open_world_hint": a.OpenWorldHint,
		}
	}
	return map[string]any{
		"description": d.Description, "input_schema": d.InputSchema, "title": d.Title, "annotations": annotations,
	}
}

func TestResultsAreKeptAsStored(t *testing.T) {
	for _, vector := range jsonassert.Decode[golden](t, goldenJSON).Results {
		t.Run(vector.Name, func(t *testing.T) {
			var result mcp.CallToolResult
			if err := json.Unmarshal(vector.Result, &result); err != nil {
				t.Fatal(err)
			}
			stored, err := storedResult(&result)
			if err != nil {
				t.Fatal(err)
			}
			jsonassert.SameValue(t, stored, vector.Stored)
			if unknown := reportsUnknownOutcome(&result); unknown != vector.Unknown {
				t.Errorf("reports an unknown outcome: got %t, want %t", unknown, vector.Unknown)
			}
		})
	}
}
