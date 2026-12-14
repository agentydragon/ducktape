package contract

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
)

func TestEnvironmentInputsUseApprovedActionNamesAndSchemas(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if GroupEnvironments != "environments" {
		t.Fatalf("environment group = %q", GroupEnvironments)
	}
	actions := inputs.EnvironmentActions()
	if got, want := slices.Sorted(maps.Keys(actions)), []string{"get", "list", "resume"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("environment actions = %v, want %v", got, want)
	}
	executortest.AssertProperties(t, inputs.ListEnvironments.Definition().InputSchema, []string{"limit", "page_token"}, []string{"limit"})
	executortest.AssertProperties(t, inputs.GetEnvironment.Definition().InputSchema, []string{"target"}, []string{"target"})
	executortest.AssertProperties(t, inputs.ResumeEnvironment.Definition().InputSchema, []string{"resume_token", "target"}, []string{"resume_token", "target"})
}

func TestListEnvironmentsInputUsesRPCPageTokenAndBounds(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"limit":1}`,
		`{"limit":100,"page_token":"cursor-1"}`,
		`{"limit":1,"page_token":""}`,
	} {
		if _, err := inputs.ListEnvironments.Decode(t.Context(), json.RawMessage(raw)); err != nil {
			t.Errorf("ListEnvironments.Decode(%s) = %v", raw, err)
		}
	}
	for _, raw := range []string{
		`{"limit":0}`,
		`{"limit":101}`,
		`{"limit":1,"after":"historical-cursor"}`,
		`{"limit":1,"page_token":"cursor-1","after":"historical-cursor"}`,
	} {
		if _, err := inputs.ListEnvironments.Decode(t.Context(), json.RawMessage(raw)); err == nil {
			t.Errorf("ListEnvironments.Decode(%s) unexpectedly succeeded", raw)
		}
	}
	for _, arguments := range []map[string]any{
		{"limit": 1, "after": "historical-cursor"},
		{"limit": 1, "page_token": "cursor-1", "after": "historical-cursor"},
	} {
		if err := inputs.ListEnvironments.Definition().CheckArguments(t.Context(), arguments); err == nil {
			t.Errorf("ListEnvironments admission accepted the retired after field: %v", arguments)
		}
	}
	if err := inputs.ListEnvironments.Definition().CheckArguments(t.Context(), map[string]any{"limit": 1, "page_token": ""}); err != nil {
		t.Errorf("ListEnvironments admission rejected an empty page_token: %v", err)
	}
}

func TestResumeEnvironmentRejectsOversizedToken(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	arguments, err := json.Marshal(map[string]any{
		"target":       map[string]string{"namespace": "test-namespace", "name": "sandbox-one", "uid": "uid-1"},
		"resume_token": strings.Repeat("x", 2049),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inputs.ResumeEnvironment.Decode(t.Context(), arguments); err == nil {
		t.Fatal("ResumeEnvironment.Decode accepted an oversized token")
	}
}
