package contract

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
)

func TestNumericInputBounds(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	launch := inputFor(inputs.LaunchEnvironment)
	for _, number := range []string{"60", "31536000"} {
		raw := `{"name":"test-worker","template":"test-template","idle_suspend_after_seconds":` + number + `}`
		checkInputBoundary(t, launch, raw, true)
	}
	for _, number := range []string{"59", "60.5", "31536001", "null"} {
		raw := `{"name":"test-worker","template":"test-template","idle_suspend_after_seconds":` + number + `}`
		checkInputBoundary(t, launch, raw, false)
	}
}

func TestLaunchRequiresDistinctCanonicalVolumePairOrNeither(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	input := inputFor(inputs.LaunchEnvironment)
	const base = `{"name":"test-worker","template":"test-template"`
	const workspace = `,"workspace_volume_uid":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"`
	const harness = `,"harness_store_uid":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"`
	checkInputBoundary(t, input, base+"}", true)
	checkInputBoundary(t, input, base+workspace+harness+"}", true)
	for _, fields := range []string{
		workspace, harness, workspace + strings.Replace(workspace, "workspace_volume_uid", "harness_store_uid", 1),
		strings.ReplaceAll(workspace, "aaaa", "AAAA") + harness,
		workspace + strings.ReplaceAll(harness, "-", ""),
		workspace + `,"harness_store_uid":"00000000-0000-0000-0000-000000000000"`,
		workspace + `,"harness_store_uid":null`,
		`,"workspace_volume_uid":"","harness_store_uid":""`,
	} {
		checkInputBoundary(t, input, base+fields+"}", false)
	}
}

func TestLaunchRejectsRetiredScript(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	checkInputBoundary(t, inputFor(inputs.LaunchEnvironment), `{"name":"test-worker","template":"test-template","bootstrap":":"}`, false)
}

func TestLaunchArraysKeepUniquenessItemBoundsAndGrantEnum(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	input := inputFor(inputs.LaunchEnvironment)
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
		base + `,"launcher_grants":["submit_input"]}`,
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
