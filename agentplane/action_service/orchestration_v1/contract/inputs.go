// Package contract defines the orchestration_v1 Actions and the wire types that decode their inputs.
package contract

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	dispatchercontract "github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher/contract"
	"github.com/invopop/jsonschema"
	"k8s.io/apimachinery/pkg/types"
)

const (
	ActionListLaunchPresets = "list_launch_presets"
	ActionLaunchSandbox     = "launch_sandbox"
	GrantSendMessage        = "send_message"
)

type NoArgs struct{}

type EnvironmentRef struct {
	Name string    `json:"name,omitempty" jsonschema:"minLength=1,maxLength=57,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	UID  types.UID `json:"uid" jsonschema:"pattern=^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"`
}

type LaunchArgs struct {
	WorkspaceVolumeUID      string   `json:"workspace_volume_uid,omitempty" jsonschema_description:"Existing pooled workspace Volume UUID. Supply both Volume UUIDs or neither. They must be distinct." jsonschema:"pattern=^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"`
	HarnessStoreUID         string   `json:"harness_store_uid,omitempty" jsonschema_description:"Existing pooled harness store Volume UUID. Required with workspace_volume_uid and distinct from it." jsonschema:"pattern=^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$"`
	Name                    string   `json:"name" jsonschema_description:"The new Sandbox's name, a DNS label no Sandbox in the namespace has." jsonschema:"minLength=1,maxLength=57,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	Template                string   `json:"template" jsonschema_description:"The SandboxTemplate it runs from. When using a reviewed launch preset, copy its launch fields from list_launch_presets; Actions do not infer or merge a preset." jsonschema:"minLength=1"`
	PolicySets              []string `json:"policy_sets,omitempty" jsonschema_description:"The complete PolicySet grant list for the new Sandbox Identity. No implicit deployment defaults are added." jsonschema:"uniqueItems=true"`
	InboxTags               []string `json:"inbox_tags,omitempty" jsonschema_description:"Groups its Session inboxes take messages as." jsonschema:"uniqueItems=true"`
	WakeOnSend              bool     `json:"wake_on_send,omitempty" jsonschema_description:"Whether an inbox message or a submitted input resumes it once it is suspended."`
	IdleSuspendAfterSeconds *int     `json:"idle_suspend_after_seconds,omitempty" jsonschema_description:"How long its runner stays idle before it is suspended. Absent, it never is." jsonschema:"minimum=60,maximum=31536000"`
	LauncherGrants          []string "json:\"launcher_grants,omitempty\" jsonschema_description:\"What you may then do to this Sandbox without asking again, bound to your authenticated ServiceAccount or Identity incarnation and deleted with the Sandbox: `send_message` to its Session inboxes, session_read or session_control over all Sessions of the launched Identity, session_create including discovery and placement on this Sandbox.\" jsonschema:\"uniqueItems=true\""
}

type SessionSpec struct {
	Harness         dispatchercontract.Harness `json:"harness"`
	Model           string                     `json:"model" jsonschema:"minLength=1"`
	Cwd             string                     "json:\"cwd\" jsonschema_description:\"The working directory; `{session_id}` in it becomes the Session's ID.\" jsonschema:\"minLength=1\""
	ReasoningEffort string                     `json:"reasoning_effort,omitempty" jsonschema:"minLength=1"`
	Instructions    string                     `json:"instructions,omitempty" jsonschema_description:"Standing instructions, fixed for the Session's life. When using a reviewed launch preset, copy its complete create_session.spec, including these instructions; Actions do not add preset instructions automatically."`
}

type Inputs struct {
	ListLaunchPresets catalog.Input[NoArgs]
	LaunchEnvironment catalog.Input[LaunchArgs]
}

// patternBudget bounds each input schema's regex matches, as catalog.CompileSchema takes it.
func NewInputs(patternBudget time.Duration) (Inputs, error) {
	var inputs Inputs
	var err error
	if inputs.ListLaunchPresets, err = catalog.NewServiceInput[NoArgs](patternBudget, ActionListLaunchPresets, fmt.Sprintf("The reviewed launch presets, each as the %s and %s fields it stands for. Copy them into those Actions' arguments, adding your own name, launcher_grants, target and session_id: a preset is not an argument of either, so what you launch is what you name.", ActionLaunchSandbox, "sessions/create"), "List launch presets", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	inputs.LaunchEnvironment, err = launchInput(patternBudget)
	if err != nil {
		return Inputs{}, fmt.Errorf("%s input: %w", ActionLaunchSandbox, err)
	}
	return inputs, nil
}

func launchInput(patternBudget time.Duration) (catalog.Input[LaunchArgs], error) {
	return catalog.NewInput[LaunchArgs](catalog.InputOptions{
		PatternBudget: patternBudget, Name: ActionLaunchSandbox, Title: new("Launch Session Sandbox"),
		Description: "Launch a Session Sandbox running from a template, with an acting Identity bound to the PolicySets named, and grant yourself what launcher_grants names on it. This workflow writes Identity, PolicySet and PolicyBinding records through the Action Service's PolicyService authority; it does not accept a caller_identity execution profile. Answers with its name and UID once it exists, before it is Ready; Use sessions/create to open a Session. Repeating the same launch as the same caller answers with the same Sandbox; any other launch of a taken name is refused.",
		Annotations: &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)},
		Configure:   configureLauncherGrants,
		Validate:    validateVolumes,
	})
}

func validateVolumes(raw json.RawMessage) error {
	var args LaunchArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return catalog.ErrInvalidArguments
	}
	workspace, store := args.WorkspaceVolumeUID, args.HarnessStoreUID
	if workspace == "" && store == "" {
		return nil
	}
	const zero = "00000000-0000-0000-0000-000000000000"
	if workspace == "" || store == "" || workspace == store || workspace == zero || store == zero {
		return catalog.ErrInvalidArguments
	}
	return nil
}

func configureLauncherGrants(schema *jsonschema.Schema) error {
	property, ok := schema.Properties.Get("launcher_grants")
	if !ok || property.Items == nil {
		return fmt.Errorf("launcher_grants is absent from the reflected input")
	}
	property.Items.Enum = []any{GrantSendMessage, "session_read", "session_control", "session_create"}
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

func (inputs Inputs) Actions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.ListLaunchPresets.Name(): inputs.ListLaunchPresets.Definition(),
		inputs.LaunchEnvironment.Name(): inputs.LaunchEnvironment.Definition(),
	}
}
