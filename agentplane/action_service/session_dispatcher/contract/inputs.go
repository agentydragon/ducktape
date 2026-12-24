// Package contract defines the reviewed Actions on existing Sessions.
package contract

import (
	"fmt"
	"time"

	environmentcontract "github.com/agentydragon/ducktape/agentplane/action_service/environments/contract"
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

type CreateSessionArgs struct {
	ExecutionIdentity      *ExecutionIdentity            `json:"execution_identity,omitempty"`
	Target                 environmentcontract.TargetRef `json:"target"`
	SessionID              uuid.UUID                     `json:"session_id" jsonschema_description:"Caller-minted UUID. Repeating this exact request recovers the original Session; conflicting reuse fails."`
	Spec                   SessionSpec                   `json:"spec"`
	AdditionalInstructions string                        `json:"additional_instructions,omitempty" jsonschema_description:"Standing instructions added to the Session. This field does not submit input or start a model turn. After creation, call sessions__submit_input with the task to start work."`
	SetupScript            *string                       `json:"setup_script,omitempty" jsonschema:"maxLength=65536"`
}

type AttachSessionArgs struct {
	SessionID  uuid.UUID `json:"session_id"`
	Generation int64     `json:"expected_generation" jsonschema:"minimum=1"`
	Name       string    `json:"environment_name,omitempty" jsonschema:"minLength=1,maxLength=253"`
	UID        uuid.UUID `json:"environment_uid"`
}

type SessionCommand struct {
	SessionID uuid.UUID `json:"session_id"`
	CommandID uuid.UUID `json:"command_id" jsonschema_description:"Caller-minted UUID. Reuse it only to recover this exact command."`
}

type SubmitInputArgs struct {
	SessionCommand
	Text string `json:"text" jsonschema:"minLength=1"`
}

type DispatcherSessionArgs struct {
	SessionID string `json:"session_id" jsonschema:"minLength=1"`
}

type GitHubWatchArgs struct {
	SessionID      string    `json:"session_id" jsonschema:"minLength=1,maxLength=200"`
	SubscriptionID uuid.UUID `json:"subscription_id"`
}

type GetDispatchArgs struct {
	CommandID string `json:"command_id" jsonschema:"minLength=1"`
}

type ListSessionsArgs struct {
	Limit     uint32 `json:"limit,omitempty" jsonschema:"maximum=100" jsonschema_description:"Page size; zero or omission selects the Dispatcher default of 50."`
	PageToken string `json:"page_token,omitempty" jsonschema_description:"Opaque next_page_token from the previous Dispatcher page."`
}

type CancelInputArgs struct {
	SessionID uuid.UUID `json:"session_id"`
	CommandID uuid.UUID `json:"command_id"`
}

type InterruptTurnArgs struct {
	SessionCommand
	TurnID string `json:"turn_id" jsonschema_description:"The exact active turn returned by a Session observation." jsonschema:"minLength=1"`
}

type ChangeModelArgs struct {
	SessionCommand
	Model string `json:"model" jsonschema:"minLength=1"`
}

type ChangeReasoningEffortArgs struct {
	SessionCommand
	Effort string `json:"effort" jsonschema:"minLength=1"`
}

type Inputs struct {
	AttachSession     catalog.Input[AttachSessionArgs]
	CreateSession     catalog.Input[CreateSessionArgs]
	SubmitInput       catalog.Input[SubmitInputArgs]
	DispatcherSession catalog.Input[DispatcherSessionArgs]
	ListSessions      catalog.Input[ListSessionsArgs]
	GitHubWatch       catalog.Input[GitHubWatchArgs]
	GetDispatch       catalog.Input[GetDispatchArgs]
	CancelInput       catalog.Input[CancelInputArgs]
	InterruptTurn     catalog.Input[InterruptTurnArgs]
	ChangeModel       catalog.Input[ChangeModelArgs]
	ChangeEffort      catalog.Input[ChangeReasoningEffortArgs]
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
	if inputs.SubmitInput, err = catalog.NewServiceInput[SubmitInputArgs](patternBudget, ActionSubmitInput,
		"Durably submit one message to a Session by ID. Supply a fresh caller-minted `command_id` and reuse it only to recover this same command; caller Identity authority requires control of the Session’s execution Identity. The typed Dispatch receipt means stored or queued, not consumed by the agent. If the reply is uncertain, recover the Dispatch by the same command ID with `sessions__get_dispatch`, then follow the turn with `history__wait_for_turn` or read the command's History entries with `history__read_session_events`; this Action never replays the submission.",
		"Submit session input", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	readOnly := &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}
	if inputs.DispatcherSession, err = catalog.NewServiceInput[DispatcherSessionArgs](patternBudget, ActionDispatcherSession,
		"Read the Session Dispatcher's status record by Session ID under the selected authority. For the retained History summary of the same Session, call `history__get_session_summary`. The result wraps the Dispatcher Session, including its placement and materialization status. Not found can mean absent or outside the selected Identity's scope.",
		"Get Dispatcher Session", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.GitHubWatch, err = catalog.NewServiceInput[GitHubWatchArgs](patternBudget, ActionGitHubWatch,
		"Read the last observed branch head or PR state, mergeability, checks and reviews from an active GitHub subscription owned by your Identity. Use the Session ID and subscription ID from notifications. Check each freshness timestamp; missing or stale data is advisory. Does not refresh GitHub.",
		"Read GitHub watch", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.GetDispatch, err = catalog.NewServiceInput[GetDispatchArgs](patternBudget, ActionGetDispatch,
		"Recover the Session Dispatcher's receipt for a command ID, including its current delivery state. Use the original command ID after an uncertain submission. Not found can mean absent or outside the selected Identity's scope.",
		"Get Session dispatch", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.ListSessions, err = catalog.NewServiceInput[ListSessionsArgs](patternBudget, ActionListSessions,
		"List one page of Session Dispatcher records visible to the selected authority. Records include waiting and failed Sessions. Continue with next_page_token as page_token under the same authority. History has a separate retained inventory.",
		"List Dispatcher Sessions", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.CancelInput, err = catalog.NewServiceInput[CancelInputArgs](patternBudget, ActionCancelInput,
		"Cancel an input only while its exact Dispatch is still queued and before delivery starts. Supply both the Session UUID and command UUID; the backend receipt must show that the command belongs to this Session and is a submitted input. The result is the typed Dispatcher receipt, and a stale or mismatched command is refused. If the reply is uncertain, recover the Dispatch by the same command ID with `sessions__get_dispatch`; this Action never retries cancellation.",
		"Cancel queued input", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(true), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.InterruptTurn, err = catalog.NewServiceInput[InterruptTurnArgs](patternBudget, ActionInterruptTurn,
		"Queue an interrupt for exactly the observed turn. Supply the Session UUID, opaque turn ID, and a caller-minted command UUID. The backend never redirects a stale turn ID to its successor. The Dispatch records queue and admission state, not task success. If the reply is uncertain, read the Dispatch by the same command ID with `sessions__get_dispatch`.",
		"Interrupt session turn", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(true), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ChangeModel, err = catalog.NewServiceInput[ChangeModelArgs](patternBudget, ActionChangeModel,
		"Queue a model change for the Session's next turns. Supply the Session UUID, a caller-minted command UUID, and model. The result is a Dispatcher receipt, not proof that the change was applied.",
		"Change session model", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ChangeEffort, err = catalog.NewServiceInput[ChangeReasoningEffortArgs](patternBudget, ActionChangeEffort,
		"Queue a reasoning-effort change for the Session's next turns. Supply the Session UUID, a caller-minted command UUID, and effort. The result is a Dispatcher receipt, not proof that the change was applied.",
		"Change session reasoning effort", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	return inputs, nil
}

func (inputs Inputs) SessionActions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.AttachSession.Name():     inputs.AttachSession.Definition(),
		inputs.CreateSession.Name():     inputs.CreateSession.Definition(),
		inputs.SubmitInput.Name():       inputs.SubmitInput.Definition(),
		inputs.DispatcherSession.Name(): inputs.DispatcherSession.Definition(),
		inputs.ListSessions.Name():      inputs.ListSessions.Definition(),
		inputs.GitHubWatch.Name():       inputs.GitHubWatch.Definition(),
		inputs.GetDispatch.Name():       inputs.GetDispatch.Definition(),
		inputs.CancelInput.Name():       inputs.CancelInput.Definition(),
		inputs.InterruptTurn.Name():     inputs.InterruptTurn.Definition(),
		inputs.ChangeModel.Name():       inputs.ChangeModel.Definition(),
		inputs.ChangeEffort.Name():      inputs.ChangeEffort.Definition(),
	}
}
