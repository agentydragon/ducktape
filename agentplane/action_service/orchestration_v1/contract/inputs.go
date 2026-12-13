// Package contract defines the orchestration_v1 Actions and the wire types that decode their inputs.
package contract

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"github.com/invopop/jsonschema"
	"k8s.io/apimachinery/pkg/types"
)

const (
	ActionListLaunchPresets = "list_launch_presets"
	ActionLaunchSandbox     = "launch_sandbox"
	ActionSubmitInput       = "submit_input"
	GrantSendMessage        = "send_message"
)

type NoArgs struct{}

type SandboxRef struct {
	Name string    `json:"name" jsonschema:"minLength=1,maxLength=57,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	UID  types.UID `json:"uid" jsonschema:"pattern=^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"`
}

type Harness string

func (Harness) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "string",
		Enum: []any{sessionpb.Harness_HARNESS_CLAUDE.String(), sessionpb.Harness_HARNESS_CODEX.String(), sessionpb.Harness_HARNESS_CENTRAL_SAMPLER.String()},
	}
}

type LaunchArgs struct {
	Name                    string   `json:"name" jsonschema_description:"The new Sandbox's name, a DNS label no Sandbox in the namespace has." jsonschema:"minLength=1,maxLength=57,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	Template                string   `json:"template" jsonschema_description:"The SandboxTemplate it runs from. When using a reviewed launch preset, copy its launch fields from list_launch_presets; Actions do not infer or merge a preset." jsonschema:"minLength=1"`
	PolicySets              []string `json:"policy_sets,omitempty" jsonschema_description:"The complete PolicySet grant list for the new Sandbox Identity. No implicit deployment defaults are added." jsonschema:"uniqueItems=true"`
	InboxTags               []string `json:"inbox_tags,omitempty" jsonschema_description:"Groups its Session inboxes take messages as." jsonschema:"uniqueItems=true"`
	Bootstrap               string   `json:"bootstrap,omitempty" jsonschema_description:"Shell source its runner runs once, before its first Session." jsonschema:"maxLength=65536"`
	WakeOnSend              bool     `json:"wake_on_send,omitempty" jsonschema_description:"Whether an inbox message or a submitted input resumes it once it is suspended."`
	IdleSuspendAfterSeconds *int     `json:"idle_suspend_after_seconds,omitempty" jsonschema_description:"How long its runner stays idle before it is suspended. Absent, it never is." jsonschema:"minimum=60,maximum=31536000"`
	LauncherGrants          []string "json:\"launcher_grants,omitempty\" jsonschema_description:\"What you may then do to this Sandbox without asking again, bound to your authenticated ServiceAccount or Identity incarnation and deleted with the Sandbox: `send_message` to its Session inboxes, session_read or session_control over all Sessions of the launched Identity, session_create including placement on this Sandbox, or individual broker Actions.\" jsonschema:\"uniqueItems=true\""
}

type SessionSpec struct {
	Harness         Harness `json:"harness"`
	Model           string  `json:"model" jsonschema:"minLength=1"`
	Cwd             string  "json:\"cwd\" jsonschema_description:\"The working directory; `{session_id}` in it becomes the Session's ID.\" jsonschema:\"minLength=1\""
	ReasoningEffort string  `json:"reasoning_effort,omitempty" jsonschema:"minLength=1"`
	Instructions    string  `json:"instructions,omitempty" jsonschema_description:"Standing instructions, fixed for the Session's life. When using a reviewed launch preset, copy its complete create_session.spec, including these instructions; Actions do not add preset instructions automatically."`
}

type SessionTarget struct {
	Sandbox   SandboxRef `json:"sandbox" jsonschema_description:"The Sandbox as launch_sandbox returned it: its name and the UID of that incarnation. A Sandbox deleted and launched again under the name is another one, and is refused."`
	SessionID uuid.UUID  `json:"session_id" jsonschema_description:"The Session's ID, as supplied to sessions/create."`
}

type SessionCommand struct {
	SessionTarget
	CommandID uuid.UUID `json:"command_id" jsonschema_description:"A fresh UUID you mint for this command. Repeating a call with the same ID and fields does not send it twice; the same ID with other fields is refused."`
}

type SubmitInputArgs struct {
	SessionCommand
	Text string `json:"text" jsonschema:"minLength=1"`
}

type Inputs struct {
	ListLaunchPresets catalog.Input[NoArgs]
	LaunchSandbox     catalog.Input[LaunchArgs]
	SubmitInput       catalog.Input[SubmitInputArgs]
}

// patternBudget bounds each input schema's regex matches, as catalog.CompileSchema takes it.
func NewInputs(patternBudget time.Duration) (Inputs, error) {
	var inputs Inputs
	var err error
	sandboxNote := fmt.Sprintf("The Sandbox is the one %s returned, by name and UID.", ActionLaunchSandbox)
	commandNote := "Answers with the command's Dispatch once the Session Dispatcher has queued it, not once it ran; a " +
		"suspended Sandbox with wake_on_send resumes for it. " + sandboxNote
	if inputs.ListLaunchPresets, err = catalog.NewServiceInput[NoArgs](patternBudget, ActionListLaunchPresets, fmt.Sprintf("The reviewed launch presets, each as the %s and %s fields it stands for. Copy them into those Actions' arguments, adding your own name, launcher_grants, target and session_id: a preset is not an argument of either, so what you launch is what you name.", ActionLaunchSandbox, "sessions/create"), "List launch presets", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.SubmitInput, err = catalog.NewServiceInput[SubmitInputArgs](patternBudget, ActionSubmitInput, "Send a user message to a Session. "+commandNote, "Submit Session input", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	inputs.LaunchSandbox, err = launchInput(patternBudget, inputs.SandboxActions())
	if err != nil {
		return Inputs{}, fmt.Errorf("%s input: %w", ActionLaunchSandbox, err)
	}
	return inputs, nil
}

// LaunchForAdmission omits hidden broker operations from new requests. Execution still
// decodes launches admitted against the earlier, complete grant vocabulary.
func (inputs Inputs) LaunchForAdmission(patternBudget time.Duration, hidden map[string]struct{}) (catalog.Input[LaunchArgs], error) {
	grants := inputs.SandboxActions()
	visible := grants[:0]
	for _, grant := range grants {
		if _, ok := hidden[grant]; !ok {
			visible = append(visible, grant)
		}
	}
	if len(visible) == len(grants) {
		return inputs.LaunchSandbox, nil
	}
	return launchInput(patternBudget, visible)
}

func launchInput(patternBudget time.Duration, grants []string) (catalog.Input[LaunchArgs], error) {
	return catalog.NewInput[LaunchArgs](catalog.InputOptions{
		PatternBudget: patternBudget, Name: ActionLaunchSandbox, Title: new("Launch Session Sandbox"),
		Description: "Launch a Session Sandbox running from a template, with an acting Identity bound to the PolicySets named, and grant yourself what launcher_grants names on it. This workflow writes Identity, PolicySet and PolicyBinding records through the Action Service's PolicyService authority; it does not accept a caller_identity execution profile. Answers with its name and UID once it exists, before it is Ready; Use sessions/create to open a Session. Repeating the same launch as the same caller answers with the same Sandbox; any other launch of a taken name is refused.",
		Annotations: &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)},
		Configure:   configureLauncherGrants(grants),
	})
}

func configureLauncherGrants(grants []string) func(*jsonschema.Schema) error {
	return func(schema *jsonschema.Schema) error {
		property, ok := schema.Properties.Get("launcher_grants")
		if !ok || property.Items == nil {
			return fmt.Errorf("launcher_grants is absent from the reflected input")
		}
		property.Items.Enum = []any{GrantSendMessage, "session_read", "session_control", "session_create"}
		for _, grant := range grants {
			property.Items.Enum = append(property.Items.Enum, grant)
		}
		policySets, ok := schema.Properties.Get("policy_sets")
		if !ok || policySets.Items == nil {
			return fmt.Errorf("policy_sets is absent from the reflected input")
		}
		policySets.Items.MinLength = new(uint64(1))
		inboxTags, ok := schema.Properties.Get("inbox_tags")
		if !ok || inboxTags.Items == nil {
			return fmt.Errorf("inbox_tags is absent from the reflected input")
		}
		inboxTags.Items.MinLength = new(uint64(1))
		inboxTags.Items.MaxLength = new(uint64(63))
		return nil
	}
}

func (inputs Inputs) Actions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.ListLaunchPresets.Name(): inputs.ListLaunchPresets.Definition(),
		inputs.LaunchSandbox.Name():     inputs.LaunchSandbox.Definition(),
		inputs.SubmitInput.Name():       inputs.SubmitInput.Definition(),
	}
}

func (inputs Inputs) SandboxActions() []string {
	return []string{inputs.SubmitInput.Name()}
}
