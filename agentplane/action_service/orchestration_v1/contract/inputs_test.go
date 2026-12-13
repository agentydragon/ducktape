package contract

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
)

func TestSubmitInputRequiresText(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	base := `"sandbox":{"name":"test-worker","uid":"00000000-0000-0000-0000-000000000000"},` +
		`"session_id":"00000000-0000-0000-0000-000000000000","command_id":"00000000-0000-0000-0000-000000000000",`
	input := inputFor(inputs.SubmitInput)
	checkInputBoundary(t, input, `{`+base+`"text":"hello"}`, true)
	checkInputBoundary(t, input, `{`+base[:len(base)-1]+`}`, false)
}

func TestNumericInputBounds(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	launch := inputFor(inputs.LaunchSandbox)
	for _, number := range []string{"60", "31536000"} {
		raw := `{"name":"test-worker","template":"test-template","idle_suspend_after_seconds":` + number + `}`
		checkInputBoundary(t, launch, raw, true)
	}
	for _, number := range []string{"59", "60.5", "31536001", "null"} {
		raw := `{"name":"test-worker","template":"test-template","idle_suspend_after_seconds":` + number + `}`
		checkInputBoundary(t, launch, raw, false)
	}
}

func TestLaunchArraysKeepUniquenessItemBoundsAndGrantEnum(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	input := inputFor(inputs.LaunchSandbox)
	base := `{"name":"test-worker","template":"test-template"`
	checkInputBoundary(t, input, base+`}`, true)
	for _, invalid := range []string{
		base + `,"policy_sets":["policy","policy"]}`,
		base + `,"policy_sets":[""]}`,
		base + `,"inbox_tags":["tag","tag"]}`,
		base + `,"inbox_tags":[""]}`,
		base + `,"inbox_tags":["` + strings.Repeat("x", 64) + `"]}`,
		base + `,"launcher_grants":["send_message","send_message"]}`,
		base + `,"launcher_grants":["unknown_action"]}`,
	} {
		checkInputBoundary(t, input, invalid, false)
	}
}

type commandInput struct {
	name       string
	definition catalog.ActionDefinition
	decode     func(context.Context, json.RawMessage) error
}

func checkInputBoundary(t *testing.T, input commandInput, raw string, accepted bool) {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		t.Fatal(err)
	}
	schemaErr := input.definition.CheckArguments(t.Context(), value)
	decodeErr := input.decode(t.Context(), json.RawMessage(raw))
	if (schemaErr == nil) != accepted || (decodeErr == nil) != accepted {
		t.Errorf("%s boundary for %s: schema error %v, decode error %v, accepted=%t", input.name, raw, schemaErr, decodeErr, accepted)
	}
}

func inputFor[T any](input catalog.Input[T]) commandInput {
	return commandInput{
		name: input.Name(), definition: input.Definition(), decode: func(ctx context.Context, raw json.RawMessage) error {
			_, err := input.Decode(ctx, raw)
			return err
		},
	}
}

func TestHiddenLauncherGrantsAffectAdmissionOnly(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	admission, err := inputs.LaunchForAdmission(time.Second, map[string]struct{}{ActionSubmitInput: {}})
	if err != nil {
		t.Fatal(err)
	}
	old := `{"name":"test-worker","template":"test-template","launcher_grants":["submit_input"]}`
	checkInputBoundary(t, inputFor(admission), old, false)
	checkInputBoundary(t, inputFor(inputs.LaunchSandbox), old, true)
	checkInputBoundary(t, inputFor(admission), `{"name":"test-worker","template":"test-template","launcher_grants":["session_create","session_control","session_read","send_message"]}`, true)
}
