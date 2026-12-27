package contract

import (
	"encoding/json"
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
	executortest.AssertProperties(t, inputs.GetEnvironment.Definition().InputSchema, []string{"target"}, []string{"target"})
	executortest.AssertProperties(t, inputs.ResumeEnvironment.Definition().InputSchema, []string{"resume_token", "target"}, []string{"resume_token", "target"})
}

func TestResumeEnvironmentRejectsOversizedToken(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	arguments, err := json.Marshal(map[string]any{
		"target":       map[string]string{"name": "sandbox-one", "uid": "uid-1"},
		"resume_token": strings.Repeat("x", 2049),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inputs.ResumeEnvironment.Decode(t.Context(), arguments); err == nil {
		t.Fatal("ResumeEnvironment.Decode accepted an oversized token")
	}
}
