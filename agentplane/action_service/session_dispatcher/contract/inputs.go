// Package contract defines the reviewed Actions on existing Sessions.
package contract

import (
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"github.com/invopop/jsonschema"
)

const (
	GroupSessions = "sessions"

	ActionAttachSession     = "attach"
	ActionCreateSession     = "create"
	ActionSubmitInput       = "submit_input"
	ActionDispatcherSession = "get_session"
	ActionListSessions      = "list_sessions"
	ActionGitHubWatch       = "get_github_watch"
	ActionGetDispatch       = "get_dispatch"
	ActionCancelInput       = "cancel_input"
	ActionInterruptTurn     = "interrupt_turn"
	ActionChangeModel       = "change_model"
	ActionChangeEffort      = "change_reasoning_effort"
)

// Harness is a named protobuf Harness enum value, as JSON Schema exposes it to a tool caller.
type Harness string

func (Harness) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{
		Type: "string",
		Enum: []any{
			sessionpb.Harness_HARNESS_CLAUDE.String(),
			sessionpb.Harness_HARNESS_CODEX.String(),
			sessionpb.Harness_HARNESS_CENTRAL_SAMPLER.String(),
		},
	}
}

func (h Harness) Proto() (sessionpb.Harness, error) {
	value, ok := sessionpb.Harness_value[string(h)]
	if !ok || value == int32(sessionpb.Harness_HARNESS_UNSPECIFIED) {
		return sessionpb.Harness_HARNESS_UNSPECIFIED, fmt.Errorf("unsupported harness enum value")
	}
	return sessionpb.Harness(value), nil
}

type SessionSpec struct {
	Harness         Harness `json:"harness"`
	Model           string  `json:"model" jsonschema:"minLength=1"`
	Cwd             string  `json:"cwd" jsonschema_description:"Absolute working directory for the Session." jsonschema:"minLength=1"`
	ReasoningEffort string  `json:"reasoning_effort,omitempty" jsonschema:"minLength=1"`
}

type ExecutionIdentity struct {
	Name string    `json:"name,omitempty" jsonschema:"minLength=1"`
	UID  uuid.UUID `json:"uid"`
}

type TargetRef struct {
	Name string `json:"name,omitempty" jsonschema:"minLength=1,maxLength=253"`
	UID  string `json:"uid" jsonschema_description:"The exact Environment UID returned by environments__list or environments__get." jsonschema:"minLength=1"`
}

type CreateSessionArgs struct {
	ExecutionIdentity      *ExecutionIdentity `json:"execution_identity,omitempty"`
	Target                 TargetRef          `json:"target"`
	SessionID              uuid.UUID          `json:"session_id" jsonschema_description:"Caller-minted UUID. Repeating this exact request recovers the original Session; conflicting reuse fails."`
	Spec                   SessionSpec        `json:"spec"`
	AdditionalInstructions string             `json:"additional_instructions,omitempty" jsonschema_description:"Standing instructions added to the Session. This field does not submit input or start a model turn. After creation, call sessions__submit_input with the task to start work."`
	SetupScript            *string            `json:"setup_script,omitempty" jsonschema:"maxLength=65536"`
}

type AttachSessionArgs struct {
	SessionID  uuid.UUID `json:"session_id"`
	Generation int64     `json:"expected_generation" jsonschema:"minimum=1"`
	Name       string    `json:"environment_name,omitempty" jsonschema:"minLength=1,maxLength=253"`
	UID        uuid.UUID `json:"environment_uid"`
}

type GitHubWatchArgs struct {
	SessionID      string    `json:"session_id" jsonschema:"minLength=1,maxLength=200"`
	SubscriptionID uuid.UUID `json:"subscription_id"`
}

type CancelInputArgs struct {
	SessionID uuid.UUID `json:"session_id"`
	CommandID uuid.UUID `json:"command_id"`
}

type Inputs struct {
	AttachSession catalog.Input[AttachSessionArgs]
	CreateSession catalog.Input[CreateSessionArgs]
	GitHubWatch   catalog.Input[GitHubWatchArgs]
	CancelInput   catalog.Input[CancelInputArgs]
}

// patternBudget bounds each input schema's regex matches, as catalog.CompileSchema takes it.
func NewInputs(patternBudget time.Duration) (Inputs, error) {
	var inputs Inputs
	var err error
	if inputs.CreateSession, err = catalog.NewServiceInput[CreateSessionArgs](patternBudget, ActionCreateSession,
		"Request a Session in one exact Environment. Caller Identity requires create on the execution Identity and bind_session on the Environment. Supply execution_identity (UID) to create as another Identity; otherwise it defaults to the caller. Action Service requires its own Dispatcher authority and creates the Session as the target Environment’s live Identity. Supply the target UID, runtime settings, and a caller-minted `session_id`. For a central sampler Session, use `HARNESS_CENTRAL_SAMPLER` and a central model name supplied by the operator; environment discovery lists native configurations. `additional_instructions` only adds standing guidance and never starts a turn. Creation does not submit task input, so call `sessions__submit_input` separately to start work. The result is the typed Dispatcher Session resource; after an uncertain reply, look it up by the same Session ID rather than minting another ID.",
		"Create session", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.AttachSession, err = catalog.NewServiceInput[AttachSessionArgs](patternBudget, ActionAttachSession,
		"Resume a detached native Session on an exact Environment with its original Identity and retained storage. Supply the destination UID. If you omit environment_name, the Action reads the Environment to resolve its name. Queued work resumes. Retry only the same generation and destination after an uncertain result.",
		"Attach native Session", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	readOnly := &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}
	if inputs.GitHubWatch, err = catalog.NewServiceInput[GitHubWatchArgs](patternBudget, ActionGitHubWatch,
		"Read the last observed branch head or PR state, mergeability, checks and reviews from an active GitHub subscription owned by your Identity. Use the Session ID and subscription ID from notifications. Check each freshness timestamp; missing or stale data is advisory. Does not refresh GitHub.",
		"Read GitHub watch", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.CancelInput, err = catalog.NewServiceInput[CancelInputArgs](patternBudget, ActionCancelInput,
		"Cancel an input only while its exact Dispatch is still queued and before delivery starts. Supply both the Session UUID and command UUID; the backend receipt must show that the command belongs to this Session and is a submitted input. The result is the typed Dispatcher receipt, and a stale or mismatched command is refused. If the reply is uncertain, recover the Dispatch by the same command ID with `sessions__get_dispatch`; this Action never retries cancellation.",
		"Cancel queued input", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(true), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	return inputs, nil
}

func (inputs Inputs) SessionActions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.AttachSession.Name(): inputs.AttachSession.Definition(),
		inputs.CreateSession.Name(): inputs.CreateSession.Definition(),
		inputs.GitHubWatch.Name():   inputs.GitHubWatch.Definition(),
		inputs.CancelInput.Name():   inputs.CancelInput.Definition(),
	}
}
