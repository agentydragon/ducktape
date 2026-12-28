package mcpexec

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func testMirror(listed []*mcp.Tool) (map[string]tool, skipped, error) {
	return mirror(listed, time.Second)
}

// Execution checks the arguments again against the live schema; a check stricter than admission's would fail a
// request admission let through.
func TestExecutionChecksArgumentsAsAdmissionDoes(t *testing.T) {
	tools, _, err := testMirror([]*mcp.Tool{{Name: "test_tool", InputSchema: json.RawMessage(`{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"type": "object",
		"properties": {"address": {"type": "string", "format": "email"}}
	}`)}})
	if err != nil {
		t.Fatal(err)
	}
	for arguments, valid := range map[string]bool{
		// Neither asserts a format, as Python's jsonschema.validate asserts none.
		`{"address": "test-not-an-address"}`: true,
		`{"address": 1}`:                     false,
	} {
		decoded, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(arguments)))
		if err != nil {
			t.Fatal(err)
		}
		admitted := tools["test_tool"].definition.CheckArguments(t.Context(), decoded) == nil
		if executed := tools["test_tool"].matches(t.Context(), json.RawMessage(arguments)); admitted != valid || executed != valid {
			t.Errorf("%s: admitted %v, executed %v; want %v", arguments, admitted, executed, valid)
		}
	}
}

// An invalid schema remains available with a warning; an ambiguous duplicate is still omitted.
func TestAToolTheCatalogCannotHoldDoesNotTakeTheOthersWithIt(t *testing.T) {
	good := json.RawMessage(`{"type": "object"}`)
	bad := json.RawMessage(`{"type": "object", "properties": {"test": {"type": 1}}}`)
	tools, skip, err := testMirror([]*mcp.Tool{
		{Name: "test_good", InputSchema: good},
		{Name: "test_bad", InputSchema: bad},
		{Name: "test_twice", InputSchema: good},
		{Name: "test_twice", InputSchema: good},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, offered := tools["test_good"]; len(tools) != 2 || !offered {
		t.Errorf("offers %v, want test_good and test_bad", tools)
	}
	if len(skip) != 1 || skip["test_twice"] != "duplicate MCP tool name" {
		t.Errorf("skipped %v, want test_twice", skip)
	}
	badTool := tools["test_bad"]
	if badTool.definition.InputSchemaValidation.GetStatus() != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED || badTool.definition.Arguments != nil {
		t.Fatal("bad schema did not receive an unvalidated warning")
	}
	if !badTool.matches(t.Context(), json.RawMessage(`{"test": 42}`)) || badTool.matches(t.Context(), json.RawMessage(`null`)) {
		t.Error("fallback must accept JSON object arguments only")
	}
	if err := badTool.definition.CheckArguments(t.Context(), map[string]any{"test": 42}); err != nil {
		t.Errorf("admission rejected arguments to unvalidated tool: %v", err)
	}
}

func TestAListOfOnlyToolsWithUnusableSchemasIsOffered(t *testing.T) {
	bad := json.RawMessage(`{"type":"object","properties":{"test":{"pattern":"["}}}`)
	if tools, _, err := testMirror([]*mcp.Tool{{Name: "test_bad", InputSchema: bad}}); err != nil || tools["test_bad"].definition.InputSchemaValidation.GetStatus() != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_NOT_ENFORCED {
		t.Errorf("schema fallback = %v, %v", tools, err)
	}
}

func TestMixedCaseMCPToolNamesAreMirrored(t *testing.T) {
	tools, skipped, err := testMirror([]*mcp.Tool{{Name: "ReadMailbox", InputSchema: json.RawMessage(`{"type":"object"}`)}})
	if err != nil || len(skipped) != 0 || len(tools) != 1 {
		t.Fatalf("mixed-case tool = %v, skipped %v, error %v", tools, skipped, err)
	}
	if _, ok := tools["ReadMailbox"]; !ok {
		t.Fatalf("tools = %v, want ReadMailbox", tools)
	}
}

// The pattern is from Tana search_nodes' published schema. Addresses here are synthetic.
func TestSearchNodesPatternIsOfferedAndChecked(t *testing.T) {
	const schema = `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","properties":{"query":{"type":"object","properties":{"edited":{"type":"object","properties":{"by":{"type":"string","pattern":"^(?!\\.)(?!.*\\.\\.)([A-Za-z0-9_'+\\-\\.]*)[A-Za-z0-9_+-]@([A-Za-z0-9][A-Za-z0-9\\-]*\\.)+[A-Za-z]{2,}$"}}}}}}}`
	tools, skipped, err := testMirror([]*mcp.Tool{{Name: "search_nodes", InputSchema: json.RawMessage(schema)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 0 || len(tools) != 1 {
		t.Fatalf("tools %v skipped %v", tools, skipped)
	}
	tool := tools["search_nodes"]
	if status := tool.definition.InputSchemaValidation.GetStatus(); status != action_servicepb.InputSchemaValidationStatus_INPUT_SCHEMA_VALIDATION_STATUS_ENFORCED {
		t.Fatalf("search_nodes validation status = %v, want enforced", status)
	}
	for email, want := range map[string]bool{
		"r@example.org":              true,
		"first.last+tag@example.org": true,
		".first@example.org":         false,
		"first..last@example.org":    false,
		"first'@example.org":         false,
		"not-an-email":               false,
		"first@example.org\n":        false,
	} {
		value := map[string]any{"query": map[string]any{"edited": map[string]any{"by": email}}}
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		admitted := tool.definition.CheckArguments(t.Context(), value) == nil
		executed := tool.matches(t.Context(), raw)
		if admitted != want || executed != want {
			t.Errorf("%q admitted=%v executed=%v want=%v", email, admitted, executed, want)
		}
	}
}
