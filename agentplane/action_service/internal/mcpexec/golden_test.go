package mcpexec

import (
	_ "embed"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// golden.json holds MCP tool lists and tool results with their expected Go behavior.
//
//go:embed golden.json
var goldenJSON []byte

type golden struct {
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

func TestHTTPTransportRejectsUnsafeEndpointsAndHeaders(t *testing.T) {
	const endpoint = "https://mcp.test/mcp"
	for _, test := range []struct {
		name    string
		url     string
		headers map[string]string
	}{
		{name: "scheme", url: "ftp://mcp.test/mcp"},
		{name: "missing host", url: "https:///mcp"},
		{name: "URL credentials", url: "https://test-user:mcp-test-password@mcp.test/mcp"},
		{name: "query", url: endpoint + "?test=1"},
		{name: "fragment", url: endpoint + "#test"},
		{name: "Authorization header", url: endpoint, headers: map[string]string{"authorization": "Bearer test-token"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := checkedHTTPServer(httpServer{URL: test.url, Headers: test.headers})
			if err == nil {
				t.Fatal("accepted unsafe settings")
			}
			for _, secret := range []string{"mcp-test-password", "test-token"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("configuration error contains a credential: %q", err)
				}
			}
		})
	}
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
