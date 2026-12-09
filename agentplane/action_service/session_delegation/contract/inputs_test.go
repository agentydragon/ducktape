package contract

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
)

func TestInputsUseApprovedActionNamesAndSchemas(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	environments := inputs.EnvironmentActions()
	sessions := inputs.SessionActions()
	history := inputs.HistoryActions()
	if got, want := slices.Sorted(maps.Keys(environments)), []string{"get", "list", "resume"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("environment actions = %v, want %v", got, want)
	}
	if got, want := slices.Sorted(maps.Keys(sessions)), []string{"cancel_input", "change_model", "change_reasoning_effort", "create", "get", "get_dispatch", "get_session", "interrupt_turn", "list_sessions", "observe_input", "read_turns", "submit_input"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("session actions = %v, want %v", got, want)
	}
	if got, want := slices.Sorted(maps.Keys(history)), []string{"get_session_summary", "read_session_events"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("history actions = %v, want %v", got, want)
	}
	assertProperties(t, inputs.ListEnvironments.Definition().InputSchema, []string{"limit", "page_token"}, []string{"limit"})
	assertProperties(t, inputs.GetEnvironment.Definition().InputSchema,
		[]string{"target"}, []string{"target"})
	assertProperties(t, inputs.ResumeEnvironment.Definition().InputSchema, []string{"resume_token", "target"}, []string{"resume_token", "target"})
	assertProperties(t, inputs.CreateSession.Definition().InputSchema,
		[]string{"additional_instructions", "session_id", "setup_script", "spec", "target"},
		[]string{"session_id", "spec", "target"})
	assertProperties(t, inputs.SubmitInput.Definition().InputSchema,
		[]string{"command_id", "session_id", "target", "text"}, []string{"command_id", "session_id", "target", "text"})
	assertProperties(t, inputs.ObserveInput.Definition().InputSchema,
		[]string{"command_id", "resume_token", "session_id", "wait_seconds"}, []string{"command_id", "session_id", "wait_seconds"})
	assertProperties(t, inputs.GetSession.Definition().InputSchema, []string{"session_id"}, []string{"session_id"})
	assertProperties(t, inputs.ReadTurns.Definition().InputSchema,
		[]string{"count", "page_cursor", "session_id"}, []string{"count", "session_id"})
	assertProperties(t, inputs.CancelInput.Definition().InputSchema,
		[]string{"command_id", "session_id"}, []string{"command_id", "session_id"})
	assertProperties(t, inputs.InterruptTurn.Definition().InputSchema,
		[]string{"command_id", "session_id", "target", "turn_id"}, []string{"command_id", "session_id", "target", "turn_id"})
	assertProperties(t, inputs.GetSessionSummary.Definition().InputSchema, []string{"session_id"}, []string{"session_id"})
	assertProperties(t, inputs.ReadSessionEvents.Definition().InputSchema,
		[]string{"after_cursor", "limit", "session_id"}, []string{"limit", "session_id"})
}

func TestReadSessionEventsAcceptsLosslessUint64CursorStringsAndBoundsThePage(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	const arguments = `{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"18446744073709551615","limit":1000}`
	got, err := inputs.ReadSessionEvents.Decode(t.Context(), json.RawMessage(arguments))
	if err != nil {
		t.Fatal(err)
	}
	if got.AfterCursor == nil || *got.AfterCursor != "18446744073709551615" || got.Limit != 1000 {
		t.Fatalf("read arguments = %+v; cursor must remain an exact string", got)
	}
	withoutCursor, err := inputs.ReadSessionEvents.Decode(t.Context(), json.RawMessage(
		`{"session_id":"11111111-1111-4111-8111-111111111111","limit":1}`,
	))
	if err != nil || withoutCursor.AfterCursor != nil {
		t.Fatalf("omitted cursor = %+v, error = %v; the request defaults to zero", withoutCursor, err)
	}
	for _, invalid := range []string{
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":18446744073709551615,"limit":1}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"01","limit":1}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"0","limit":0}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"0","limit":1001}`,
	} {
		if _, err := inputs.ReadSessionEvents.Decode(t.Context(), json.RawMessage(invalid)); err == nil {
			t.Errorf("ReadSessionEvents.Decode(%s) unexpectedly succeeded", invalid)
		}
	}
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

func TestInputDecoderRejectsUnknownFieldsAndInvalidEnums(t *testing.T) {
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
	resumeArguments, err := json.Marshal(map[string]any{
		"target":       map[string]string{"namespace": "test-namespace", "name": "sandbox-one", "uid": "uid-1"},
		"resume_token": strings.Repeat("x", 2049),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inputs.ResumeEnvironment.Decode(t.Context(), resumeArguments); err == nil {
		t.Fatal("ResumeEnvironment.Decode accepted an oversized token")
	}
	for _, harness := range []sessionpb.Harness{
		sessionpb.Harness_HARNESS_CLAUDE,
		sessionpb.Harness_HARNESS_CODEX,
		sessionpb.Harness_HARNESS_CENTRAL_SAMPLER,
	} {
		arguments, err := json.Marshal(map[string]any{
			"target":     map[string]string{"namespace": "test-namespace", "name": "sandbox-one", "uid": "uid-1"},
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
	const invalidHarness = `{"target":{"namespace":"test-namespace","name":"sandbox-one","uid":"uid-1"},"session_id":"11111111-1111-4111-8111-111111111111","spec":{"harness":"HARNESS_UNSPECIFIED","model":"model","cwd":"/workspace"}}`
	if _, err := inputs.CreateSession.Decode(t.Context(), json.RawMessage(invalidHarness)); err == nil {
		t.Fatal("CreateSession.Decode accepted the unspecified harness")
	}
}

func assertProperties(t *testing.T, schema json.RawMessage, wantProperties, wantRequired []string) {
	t.Helper()
	var object struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
		Additional *bool                      `json:"additionalProperties"`
	}
	if err := json.Unmarshal(schema, &object); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	if got := slices.Sorted(maps.Keys(object.Properties)); !reflect.DeepEqual(got, wantProperties) {
		t.Errorf("schema properties = %v, want %v", got, wantProperties)
	}
	gotRequired := append([]string(nil), object.Required...)
	wantRequiredSorted := append([]string(nil), wantRequired...)
	slices.Sort(gotRequired)
	slices.Sort(wantRequiredSorted)
	if !reflect.DeepEqual(gotRequired, wantRequiredSorted) {
		t.Errorf("schema required = %v, want %v", gotRequired, wantRequired)
	}
	if object.Additional == nil || *object.Additional {
		t.Errorf("schema additionalProperties = %v, want false", object.Additional)
	}
}
