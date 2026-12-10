// Package contract defines the reviewed Actions on existing Environments and Sessions.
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
	GroupEnvironments = "environments"
	GroupSessions     = "sessions"
	GroupHistory      = "history"

	ActionListEnvironments  = "list"
	ActionGetEnvironment    = "get"
	ActionResumeEnvironment = "resume"

	ActionCreateSession     = "create"
	ActionSubmitInput       = "submit_input"
	ActionObserveInput      = "observe_input"
	ActionGetSession        = "get"
	ActionDispatcherSession = "get_session"
	ActionListSessions      = "list_sessions"
	ActionGetDispatch       = "get_dispatch"
	ActionReadTurns         = "read_turns"
	ActionCancelInput       = "cancel_input"
	ActionInterruptTurn     = "interrupt_turn"
	ActionChangeModel       = "change_model"
	ActionChangeEffort      = "change_reasoning_effort"

	ActionGetSessionSummary = "get_session_summary"
	ActionReadSessionEvents = "read_session_events"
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

type TargetRef struct {
	Namespace string `json:"namespace" jsonschema:"minLength=1,maxLength=63,pattern=^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"`
	Name      string `json:"name" jsonschema:"minLength=1,maxLength=253"`
	UID       string `json:"uid" jsonschema_description:"The exact Kubernetes Sandbox UID returned by environments__list or environments__get." jsonschema:"minLength=1"`
}

type ListEnvironmentsArgs struct {
	Limit     int     `json:"limit" jsonschema:"minimum=1,maximum=100"`
	PageToken *string `json:"page_token,omitempty" jsonschema_description:"Opaque continuation from the previous environments__list page. Pass next_page_token here to continue under the same authority."`
}

type GetEnvironmentArgs struct {
	Target TargetRef `json:"target"`
}

type ResumeEnvironmentArgs struct {
	Target      TargetRef `json:"target"`
	ResumeToken string    `json:"resume_token" jsonschema_description:"Opaque precondition returned by a fresh environments__get for this exact Sandbox UID and wake generation. Copy it without modification." jsonschema:"minLength=1,maxLength=2048"`
}

type SessionSpec struct {
	Harness         Harness `json:"harness"`
	Model           string  `json:"model" jsonschema:"minLength=1"`
	Cwd             string  `json:"cwd" jsonschema_description:"Absolute working directory for the Session." jsonschema:"minLength=1"`
	ReasoningEffort string  `json:"reasoning_effort,omitempty" jsonschema:"minLength=1"`
}

type CreateSessionArgs struct {
	Target                 TargetRef   `json:"target"`
	SessionID              uuid.UUID   `json:"session_id" jsonschema_description:"Caller-minted UUID. Repeating this exact request recovers the original Session; conflicting reuse fails."`
	Spec                   SessionSpec `json:"spec"`
	AdditionalInstructions string      `json:"additional_instructions,omitempty" jsonschema_description:"Standing instructions added to the Session. This field does not submit input or start a model turn. After creation, call sessions__submit_input with the task to start work."`
	SetupScript            *string     `json:"setup_script,omitempty" jsonschema:"maxLength=65536"`
}

type SessionCommand struct {
	Target    TargetRef `json:"target"`
	SessionID uuid.UUID `json:"session_id"`
	CommandID uuid.UUID `json:"command_id" jsonschema_description:"Caller-minted UUID. Reuse it only to recover this exact command."`
}

type SubmitInputArgs struct {
	SessionCommand
	Text string `json:"text" jsonschema:"minLength=1"`
}

type ObserveInputArgs struct {
	SessionID   uuid.UUID `json:"session_id"`
	CommandID   uuid.UUID `json:"command_id"`
	WaitSeconds int       `json:"wait_seconds" jsonschema:"minimum=0,maximum=30"`
	ResumeToken string    `json:"resume_token,omitempty" jsonschema:"minLength=1,maxLength=2048"`
}

type GetSessionArgs struct {
	SessionID uuid.UUID `json:"session_id"`
}

type DispatcherSessionArgs struct {
	SessionID string `json:"session_id" jsonschema:"minLength=1"`
}

type GetDispatchArgs struct {
	CommandID string `json:"command_id" jsonschema:"minLength=1"`
}

type ListSessionsArgs struct {
	Limit     uint32 `json:"limit,omitempty" jsonschema:"maximum=100" jsonschema_description:"Page size; zero or omission selects the Dispatcher default of 50."`
	PageToken string `json:"page_token,omitempty" jsonschema_description:"Opaque next_page_token from the previous Dispatcher page."`
}

type ReadTurnsArgs struct {
	SessionID  uuid.UUID `json:"session_id"`
	Count      int       `json:"count" jsonschema:"minimum=1,maximum=100"`
	PageCursor *string   `json:"page_cursor,omitempty" jsonschema_description:"Opaque page cursor returned by the prior sessions__read_turns call." jsonschema:"minLength=1"`
}

type CancelInputArgs struct {
	SessionID uuid.UUID `json:"session_id"`
	CommandID uuid.UUID `json:"command_id"`
}

type InterruptTurnArgs struct {
	Target    TargetRef `json:"target"`
	SessionID uuid.UUID `json:"session_id"`
	CommandID uuid.UUID `json:"command_id" jsonschema_description:"Caller-minted idempotency UUID for this interrupt command."`
	TurnID    string    `json:"turn_id" jsonschema_description:"The exact active turn returned by a Session observation." jsonschema:"minLength=1"`
}

type ChangeModelArgs struct {
	SessionCommand
	Model string `json:"model" jsonschema:"minLength=1"`
}

type ChangeReasoningEffortArgs struct {
	SessionCommand
	Effort string `json:"effort" jsonschema:"minLength=1"`
}

type GetSessionSummaryArgs struct {
	SessionID uuid.UUID `json:"session_id"`
}

type ReadSessionEventsArgs struct {
	SessionID   uuid.UUID `json:"session_id"`
	AfterCursor *string   `json:"after_cursor,omitempty" jsonschema_description:"Optional exclusive History cursor as a decimal string; omitted means zero. Keep it as a string so cursors above JavaScript's exact integer range remain lossless." jsonschema:"pattern=^(0|[1-9][0-9]*)$,minLength=1,maxLength=20"`
	Limit       int       `json:"limit" jsonschema:"minimum=1,maximum=1000"`
}

type Inputs struct {
	ListEnvironments  catalog.Input[ListEnvironmentsArgs]
	GetEnvironment    catalog.Input[GetEnvironmentArgs]
	ResumeEnvironment catalog.Input[ResumeEnvironmentArgs]
	CreateSession     catalog.Input[CreateSessionArgs]
	SubmitInput       catalog.Input[SubmitInputArgs]
	ObserveInput      catalog.Input[ObserveInputArgs]
	GetSession        catalog.Input[GetSessionArgs]
	DispatcherSession catalog.Input[DispatcherSessionArgs]
	ListSessions      catalog.Input[ListSessionsArgs]
	GetDispatch       catalog.Input[GetDispatchArgs]
	ReadTurns         catalog.Input[ReadTurnsArgs]
	CancelInput       catalog.Input[CancelInputArgs]
	InterruptTurn     catalog.Input[InterruptTurnArgs]
	ChangeModel       catalog.Input[ChangeModelArgs]
	ChangeEffort      catalog.Input[ChangeReasoningEffortArgs]
	GetSessionSummary catalog.Input[GetSessionSummaryArgs]
	ReadSessionEvents catalog.Input[ReadSessionEventsArgs]
}

// patternBudget bounds each input schema's regex matches, as catalog.CompileSchema takes it.
func NewInputs(patternBudget time.Duration) (Inputs, error) {
	var inputs Inputs
	var err error
	if inputs.ListEnvironments, err = newInput[ListEnvironmentsArgs](patternBudget, ActionListEnvironments,
		"List one page of existing Environments to choose a Session target. Caller Identity sees only Environments currently bound to it. The Action Service profile can see the deployment inventory when Environment Service grants inventory access. Supply a page limit and pass the prior page’s opaque `next_page_token` as `page_token` to continue under the same authority. At cutover from the previous input schema, resubmit in-flight reads with the same cursor value under `page_token`. Empty pages are valid. The result is the EnvironmentService.ListEnvironments response, including its caller-filtered `items` and `next_page_token`.",
		"List environments", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.GetEnvironment, err = newInput[GetEnvironmentArgs](patternBudget, ActionGetEnvironment,
		"Refresh one exact Environment and its current Session configuration. Use the namespace, name and UID from `environments__list`; a same-name replacement is a different target. Environment Service checks access for the selected authority. A not-found reply can mean the target is absent, replaced, or outside that authority’s visibility.",
		"Get environment", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ResumeEnvironment, err = newInput[ResumeEnvironmentArgs](patternBudget, ActionResumeEnvironment,
		"Request resume of one exact Environment. Environment Service checks current lifecycle authority for the selected profile. Copy the complete target, including its immutable UID, and opaque `resume_token` from a fresh `environments__get`; the token binds this request to the observed Sandbox UID and wake generation. The backend rechecks current policy and state. `RESUME_OUTCOME_REQUESTED` means desired running state was accepted, not that the environment is ready or that prior commands ran. Read the target again with `environments__get` before issuing new work. If the reply is uncertain, refresh the same target and use only a fresh descriptor's token for another explicit request; never replay earlier task input or invent a generation.",
		"Resume environment", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.CreateSession, err = newInput[CreateSessionArgs](patternBudget, ActionCreateSession,
		"Request a Session in one exact Environment. Caller Identity requires an Environment bound to that caller and permission to bind a Session. Action Service requires its own Dispatcher authority and creates the Session as the target Environment’s live Identity. Supply the complete target, runtime settings, and a caller-minted `session_id`. For a central sampler Session, use `HARNESS_CENTRAL_SAMPLER` and a central model name supplied by the operator; environment discovery lists native configurations. `additional_instructions` only adds standing guidance and never starts a turn. Creation does not submit task input, so call `sessions__submit_input` separately to start work. The result is the typed Dispatcher Session resource; after an uncertain reply, look it up by the same Session ID rather than minting another ID.",
		"Create session", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.SubmitInput, err = newInput[SubmitInputArgs](patternBudget, ActionSubmitInput,
		"Durably submit one message to a Session in the exact target incarnation. Supply a fresh caller-minted `command_id` and reuse it only to recover this same command; caller Identity authority requires the Session and target to match your exact Identity incarnation. The Action Service profile requires its own Dispatcher grant on the exact target. The typed Dispatch receipt means stored or queued, not consumed by the agent. If the reply is uncertain, call `sessions__observe_input` with the same Session and command IDs; this Action never replays the submission.",
		"Submit session input", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ObserveInput, err = newInput[ObserveInputArgs](patternBudget, ActionObserveInput,
		"Reconcile one authorized input command by its exact Session and command IDs. Choose a wait from 0 to 30 seconds and pass the returned opaque resume token to continue observing; a timeout only returns facts so far. The structured result keeps Dispatcher and History evidence separate, including gaps and source errors. This read neither cancels nor replays the command, and it does not require the environment to remain live.",
		"Observe session input", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.GetSession, err = newInput[GetSessionArgs](patternBudget, ActionGetSession,
		"Read the retained Session and History snapshot for a Session you are authorized to inspect. Supply its Session UUID. Dispatcher and History independently enforce the selected authority, and each reports its own observed, not-observed, unavailable or partial result. A not-found source may indicate that the Session is absent or outside its visibility. Use `sessions__read_turns` for paginated compact turns.",
		"Get session", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	readOnly := &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}
	if inputs.DispatcherSession, err = newInput[DispatcherSessionArgs](patternBudget, ActionDispatcherSession,
		"Read the Session Dispatcher's status record by Session ID under the selected authority. The result wraps the Dispatcher Session, including its placement and materialization status. Not found can mean absent or outside the selected Identity's scope.",
		"Get Dispatcher Session", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.GetDispatch, err = newInput[GetDispatchArgs](patternBudget, ActionGetDispatch,
		"Recover the Session Dispatcher's receipt for a command ID, including its current delivery state. Use the original command ID after an uncertain submission. Not found can mean absent or outside the selected Identity's scope.",
		"Get Session dispatch", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.ListSessions, err = newInput[ListSessionsArgs](patternBudget, ActionListSessions,
		"List one page of Session Dispatcher records visible to the selected authority. Records include waiting and failed Sessions. Continue with next_page_token as page_token under the same authority. History has a separate retained inventory.",
		"List Dispatcher Sessions", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.ReadTurns, err = newInput[ReadTurnsArgs](patternBudget, ActionReadTurns,
		"Read retained compact turns in cursor order for one exact Session. History checks the selected authority for that Session. Choose a page count from 1 to 100 and pass the opaque page cursor from the prior page to continue. The cursor is Session-scoped and pins the read to the history tail first observed, so later events do not shift pages. Source gaps or read errors remain explicit in the typed page result.",
		"Read session turns", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.CancelInput, err = newInput[CancelInputArgs](patternBudget, ActionCancelInput,
		"Cancel an input only while its exact Dispatch is still queued and before delivery starts. Supply both the Session UUID and command UUID; the backend receipt must show that the command belongs to this Session and is a submitted input. The result is the typed Dispatcher receipt, and a stale or mismatched command is refused. If the reply is uncertain, call `sessions__observe_input`; this Action never retries cancellation.",
		"Cancel queued input", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(true), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.InterruptTurn, err = newInput[InterruptTurnArgs](patternBudget, ActionInterruptTurn,
		"Queue an interrupt for exactly the observed turn. Supply the full target UID, Session UUID, opaque turn ID, and a caller-minted command UUID. The backend never redirects a stale turn ID to its successor. The Dispatch records queue and admission state, not task success. If the reply is uncertain, read the Dispatch by the same command ID.",
		"Interrupt session turn", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(true), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ChangeModel, err = newInput[ChangeModelArgs](patternBudget, ActionChangeModel,
		"Queue a model change for the Session's next turns. Supply the exact target environment, Session UUID, a caller-minted command UUID, and model. The result is a Dispatcher receipt, not proof that the change was applied.",
		"Change session model", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ChangeEffort, err = newInput[ChangeReasoningEffortArgs](patternBudget, ActionChangeEffort,
		"Queue a reasoning-effort change for the Session's next turns. Supply the exact target environment, Session UUID, a caller-minted command UUID, and effort. The result is a Dispatcher receipt, not proof that the change was applied.",
		"Change session reasoning effort", &catalog.ToolAnnotations{ReadOnlyHint: new(false), DestructiveHint: new(false), IdempotentHint: new(true)}); err != nil {
		return Inputs{}, err
	}
	if inputs.GetSessionSummary, err = newInput[GetSessionSummaryArgs](patternBudget, ActionGetSessionSummary,
		"Read the exact History Service summary for one Session. Supply its Session UUID. The selected caller or Action Service profile is authorized by History independently; a not-found reply may mean the Session is absent or outside that authority's visibility. The result is the History Service's summary with its original fields.",
		"Get session summary", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ReadSessionEvents, err = newInput[ReadSessionEventsArgs](patternBudget, ActionReadSessionEvents,
		"Read one page of the exact retained History Service events for a Session. Supply its UUID, an optional exclusive `after_cursor` as a decimal string (omitted means zero), and a limit from 1 to 1000. Keep all cursors as decimal strings to preserve the full uint64 range. On a full page, continue after the last returned entry's cursor; a short page is complete through `last_cursor`. The result is the History Service response, including its original entries, settlements, removals, feed state, and last cursor. History independently authorizes the selected caller or Action Service profile.",
		"Read session events", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	return inputs, nil
}

func newInput[T any](patternBudget time.Duration, name, description, title string, annotations *catalog.ToolAnnotations) (catalog.Input[T], error) {
	input, err := catalog.NewInput[T](catalog.InputOptions{
		PatternBudget: patternBudget,
		Name:          name, Description: description, Title: new(title), Annotations: annotations,
	})
	if err != nil {
		return input, fmt.Errorf("%s input: %w", name, err)
	}
	return input, nil
}

func (inputs Inputs) EnvironmentActions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.ListEnvironments.Name():  inputs.ListEnvironments.Definition(),
		inputs.GetEnvironment.Name():    inputs.GetEnvironment.Definition(),
		inputs.ResumeEnvironment.Name(): inputs.ResumeEnvironment.Definition(),
	}
}

func (inputs Inputs) SessionActions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.CreateSession.Name():     inputs.CreateSession.Definition(),
		inputs.SubmitInput.Name():       inputs.SubmitInput.Definition(),
		inputs.ObserveInput.Name():      inputs.ObserveInput.Definition(),
		inputs.GetSession.Name():        inputs.GetSession.Definition(),
		inputs.DispatcherSession.Name(): inputs.DispatcherSession.Definition(),
		inputs.ListSessions.Name():      inputs.ListSessions.Definition(),
		inputs.GetDispatch.Name():       inputs.GetDispatch.Definition(),
		inputs.ReadTurns.Name():         inputs.ReadTurns.Definition(),
		inputs.CancelInput.Name():       inputs.CancelInput.Definition(),
		inputs.InterruptTurn.Name():     inputs.InterruptTurn.Definition(),
		inputs.ChangeModel.Name():       inputs.ChangeModel.Definition(),
		inputs.ChangeEffort.Name():      inputs.ChangeEffort.Definition(),
	}
}

func (inputs Inputs) HistoryActions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.GetSessionSummary.Name(): inputs.GetSessionSummary.Definition(),
		inputs.ReadSessionEvents.Name(): inputs.ReadSessionEvents.Definition(),
	}
}
