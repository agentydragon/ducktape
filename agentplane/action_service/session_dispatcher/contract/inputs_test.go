package contract

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

func TestSessionInputsUseApprovedActionNamesAndSchemas(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if GroupSessions != "sessions" {
		t.Fatalf("session group = %q", GroupSessions)
	}
	actions := inputs.SessionActions()
	if got, want := slices.Sorted(maps.Keys(actions)), []string{"attach", "cancel_input", "change_model", "change_reasoning_effort", "create", "get_dispatch", "get_github_watch", "get_session", "interrupt_turn", "list_sessions", "submit_input"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("session actions = %v, want %v", got, want)
	}
	attachFields := []string{"environment_name", "environment_uid", "expected_generation", "session_id"}
	executortest.AssertProperties(t, inputs.AttachSession.Definition().InputSchema, attachFields, []string{"environment_uid", "expected_generation", "session_id"})
	executortest.AssertProperties(t, inputs.CreateSession.Definition().InputSchema,
		[]string{"additional_instructions", "execution_identity", "session_id", "setup_script", "spec", "target"},
		[]string{"session_id", "spec", "target"})
	executortest.AssertProperties(t, inputs.SubmitInput.Definition().InputSchema,
		[]string{"command_id", "session_id", "text"}, []string{"command_id", "session_id", "text"})
	executortest.AssertProperties(t, inputs.DispatcherSession.Definition().InputSchema, []string{"session_id"}, []string{"session_id"})
	executortest.AssertProperties(t, inputs.ListSessions.Definition().InputSchema, []string{"limit", "page_token"}, nil)
	executortest.AssertProperties(t, inputs.GetDispatch.Definition().InputSchema, []string{"command_id"}, []string{"command_id"})
	executortest.AssertProperties(t, inputs.CancelInput.Definition().InputSchema, []string{"command_id", "session_id"}, []string{"command_id", "session_id"})
	executortest.AssertProperties(t, inputs.InterruptTurn.Definition().InputSchema,
		[]string{"command_id", "session_id", "turn_id"}, []string{"command_id", "session_id", "turn_id"})
	executortest.AssertProperties(t, inputs.ChangeModel.Definition().InputSchema,
		[]string{"command_id", "model", "session_id"}, []string{"command_id", "model", "session_id"})
	executortest.AssertProperties(t, inputs.ChangeEffort.Definition().InputSchema,
		[]string{"command_id", "effort", "session_id"}, []string{"command_id", "effort", "session_id"})
}

func TestSessionInputDecoderRejectsUnknownFieldsAndInvalidEnums(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"session_id":"11111111-1111-4111-8111-111111111111","command_id":"22222222-2222-4222-8222-222222222222","surprise":true}`,
		`{"session_id":"not-a-uuid","command_id":"22222222-2222-4222-8222-222222222222"}`,
		// Both are accepted by uuid.Parse but outside the Action's canonical wire format.
		`{"session_id":"AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA","command_id":"22222222-2222-4222-8222-222222222222"}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","command_id":"22222222222242228222222222222222"}`,
	} {
		if _, err := inputs.CancelInput.Decode(t.Context(), json.RawMessage(raw)); err == nil {
			t.Errorf("CancelInput.Decode(%s) unexpectedly succeeded", raw)
		}
	}
	for _, harness := range []sessionpb.Harness{
		sessionpb.Harness_HARNESS_CLAUDE,
		sessionpb.Harness_HARNESS_CODEX,
		sessionpb.Harness_HARNESS_CENTRAL_SAMPLER,
	} {
		arguments, err := json.Marshal(map[string]any{
			"target":     map[string]string{"name": "sandbox-one", "uid": "uid-1"},
			"session_id": "11111111-1111-4111-8111-111111111111",
			"spec":       map[string]any{"harness": harness.String(), "model": "model", "cwd": "/workspace"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := inputs.CreateSession.Decode(t.Context(), arguments); err != nil {
			t.Errorf("CreateSession.Decode rejected offered harness %s: %v", harness, err)
		}
	}
	const invalidHarness = `{"target":{"name":"sandbox-one","uid":"uid-1"},"session_id":"11111111-1111-4111-8111-111111111111","spec":{"harness":"HARNESS_UNSPECIFIED","model":"model","cwd":"/workspace"}}`
	if _, err := inputs.CreateSession.Decode(t.Context(), json.RawMessage(invalidHarness)); err == nil {
		t.Fatal("CreateSession.Decode accepted the unspecified harness")
	}
}
