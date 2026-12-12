// Package contract defines the reviewed Actions on retained Session History.
package contract

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/google/uuid"
)

const (
	GroupHistory = "history"

	ActionReadTurns         = "read_turns"
	ActionWaitForTurn       = "wait_for_turn"
	ActionGetSessionSummary = "get_session_summary"
	ActionReadSessionEvents = "read_session_events"
)

type ReadTurnsArgs struct {
	SessionID  uuid.UUID `json:"session_id"`
	Count      int       `json:"count" jsonschema:"minimum=1,maximum=100"`
	PageCursor *string   `json:"page_cursor,omitempty" jsonschema_description:"Opaque page cursor returned by the prior history__read_turns call." jsonschema:"minLength=1"`
}

// WaitForTurnArgs follows the retained History events of one Session until the next turn
// completion. AfterCursor is an ordinary History cursor, so any prior History read can start
// a wait.
type WaitForTurnArgs struct {
	SessionID   uuid.UUID `json:"session_id"`
	AfterCursor *string   `json:"after_cursor,omitempty" jsonschema_description:"Exclusive History cursor as a decimal string, usually the through_cursor of a prior history__read_turns or history__read_session_events reply. Omitted means from the start of retained History, where an earlier turn can already satisfy the wait." jsonschema:"pattern=^(0|[1-9][0-9]*)$,minLength=1,maxLength=20"`
	WaitSeconds float64   `json:"wait_seconds" jsonschema_description:"Maximum wait. The Action also stops within the execution budget this deployment grants the Action." jsonschema:"exclusiveMinimum=0,maximum=30"`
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
	ReadTurns         catalog.Input[ReadTurnsArgs]
	WaitForTurn       catalog.Input[WaitForTurnArgs]
	GetSessionSummary catalog.Input[GetSessionSummaryArgs]
	ReadSessionEvents catalog.Input[ReadSessionEventsArgs]
}

// patternBudget bounds each input schema's regex matches, as catalog.CompileSchema takes it.
func NewInputs(patternBudget time.Duration) (Inputs, error) {
	var inputs Inputs
	var err error
	if inputs.GetSessionSummary, err = catalog.NewServiceInput[GetSessionSummaryArgs](patternBudget, ActionGetSessionSummary,
		"Read the exact History Service summary for one Session. Supply its Session UUID. The selected caller or Action Service profile is authorized by History independently; a not-found reply may mean the Session is absent or outside that authority's visibility. The result is the History Service's summary with its original fields.",
		"Get session summary", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ReadSessionEvents, err = catalog.NewServiceInput[ReadSessionEventsArgs](patternBudget, ActionReadSessionEvents,
		"Read one page of the exact retained History Service events for a Session. Supply its UUID, an optional exclusive `after_cursor` as a decimal string (omitted means zero), and a limit from 1 to 1000. Keep all cursors as decimal strings to preserve the full uint64 range. On a full page, continue after the last returned entry's cursor; a short page is complete through `last_cursor`. The result is the History Service response, including its original entries, settlements, removals, feed state, and last cursor. History independently authorizes the selected caller or Action Service profile.",
		"Read session events", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	readOnly := &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}
	if inputs.ReadTurns, err = catalog.NewServiceInput[ReadTurnsArgs](patternBudget, ActionReadTurns,
		"Read retained compact turns in cursor order for one exact Session. History Service checks the selected authority for that Session. Choose a page count from 1 to 100 and pass the opaque page cursor from the prior page to continue. The cursor is Session-scoped and pins the read to the history tail first observed, so later events do not shift pages. Source gaps and read errors remain explicit in the typed page result, whose `through_cursor` starts a bounded wait with `history__wait_for_turn`.",
		"Read session turns", readOnly); err != nil {
		return Inputs{}, err
	}
	if inputs.WaitForTurn, err = catalog.NewServiceInput[WaitForTurnArgs](patternBudget, ActionWaitForTurn,
		"Wait for the first completed turn after `after_cursor` in one exact Session retained History, for at most `wait_seconds`. History Service authorizes that Session for the selected authority. A reply with `completed` false reports `resume_after_cursor`; repeat with that cursor. A completed turn is a model-turn fact, not proof that the requested task was correct. This wait neither cancels nor replays work.",
		"Wait for session turn", readOnly); err != nil {
		return Inputs{}, err
	}
	return inputs, nil
}

func (inputs Inputs) HistoryActions() map[string]catalog.ActionDefinition {
	return map[string]catalog.ActionDefinition{
		inputs.GetSessionSummary.Name(): inputs.GetSessionSummary.Definition(),
		inputs.ReadTurns.Name():         inputs.ReadTurns.Definition(),
		inputs.WaitForTurn.Name():       inputs.WaitForTurn.Definition(),
		inputs.ReadSessionEvents.Name(): inputs.ReadSessionEvents.Definition(),
	}
}
