package codex

import (
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
)

func TestServerCommandAppliesRetriesAndConfigOverrides(t *testing.T) {
	command, err := ServerCommand(
		harness.LaunchConfig{Binary: "/bin/codex", BaseURL: "http://models.test/v1"},
		harness.CodexSettings{RequestMaxRetries: 7, StreamMaxRetries: 9, Config: map[string]any{
			"model_providers.agentplane.stream_idle_timeout_ms": float64(600000),
			"projects_note": []any{"a", true},
		}},
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"model_providers.agentplane.request_max_retries=7",
		"model_providers.agentplane.stream_max_retries=9",
		"model_providers.agentplane.stream_idle_timeout_ms=600000",
		`projects_note=["a",true]`,
		"approval_policy=\"never\"",
	} {
		if !slices.Contains(command, want) {
			t.Errorf("command lacks -c %s: %q", want, command)
		}
	}
}

func TestValidateConfig(t *testing.T) {
	if err := ValidateConfig(map[string]any{"web_search_x": "live", "a.b": []any{1.0, "x"}}); err != nil {
		t.Fatal(err)
	}
	for name, config := range map[string]map[string]any{
		"fixed key":                 {"approval_policy": "on-request"},
		"fixed provider field":      {"model_providers.agentplane.base_url": "http://elsewhere.test"},
		"ancestor of fixed keys":    {"features": true},
		"ancestor of fixed section": {"model_providers.agentplane": "x"},
		"typed retries":             {"model_providers.agentplane.stream_max_retries": 1.0},
		"empty segment":             {"a..b": 1.0},
		"equals sign":               {"a=b": 1.0},
		"object value":              {"a": map[string]any{"b": 1.0}},
		"null value":                {"a": nil},
		"nested array":              {"a": []any{[]any{1.0}}},
	} {
		t.Run(name, func(t *testing.T) {
			if ValidateConfig(config) == nil {
				t.Fatalf("ValidateConfig(%v) accepted", config)
			}
		})
	}
}
