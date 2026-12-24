// Package contract defines the reviewed Actions on retained Session History.
package contract

import (
	"maps"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/google/uuid"
	"github.com/invopop/jsonschema"
)

const (
	GroupHistory = "history"

	ActionReadTurns         = "read_turns"
	ActionWaitForTurn       = "wait_for_turn"
	ActionGetSessionSummary = "get_session_summary"
	ActionReadSessionEvents = "read_session_events"
	ActionListSessionTurns  = "list_session_turns"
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

// ReadSessionEventsArgs is the reviewed schema of History's ReadSessionEventsRequest in its proto JSON form: the
// executor parses the arguments as that request, so field names and enum values are History's own.
type ReadSessionEventsArgs struct {
	SessionID    uuid.UUID   `json:"session_id"`
	AfterCursor  *string     `json:"after_cursor,omitempty" jsonschema_description:"Exclusive History cursor as a decimal string. With no selection the page reads from the beginning. Keep cursors as strings so values above JavaScript's exact integer range stay lossless." jsonschema:"pattern=^(0|[1-9][0-9]*)$,minLength=1,maxLength=20"`
	BeforeCursor *string     `json:"before_cursor,omitempty" jsonschema_description:"The newest limit matching entries below this cursor, in ascending order, as a decimal string." jsonschema:"pattern=^[1-9][0-9]*$,minLength=1,maxLength=20"`
	Turns        *TurnIDs    `json:"turns,omitempty" jsonschema_description:"These turns' entries, by the IDs history__list_session_turns returns."`
	Items        *ItemIDs    `json:"items,omitempty" jsonschema_description:"These items' entries wherever they are, with the ConversationReconciled entries that name them."`
	Commands     *CommandIDs `json:"commands,omitempty" jsonschema_description:"These commands' admissions and the entries settling them. A command not yet admitted has none."`
	Limit        int         `json:"limit" jsonschema:"minimum=1,maximum=1000"`
	Kinds        []EventKind `json:"kinds,omitempty" jsonschema_description:"Only these kinds; empty reads every kind. Filtered pages omit settlements."`
	View         *ViewFilter `json:"view,omitempty"`
}

type TurnIDs struct {
	TurnIDs []string `json:"turn_ids" jsonschema:"minItems=1,maxItems=20"`
}

type ItemIDs struct {
	ItemIDs     []string `json:"item_ids" jsonschema:"minItems=1,maxItems=32"`
	AfterCursor *string  `json:"after_cursor,omitempty" jsonschema_description:"Continues a page cut at its limit after its last entry's cursor, as a decimal string." jsonschema:"pattern=^(0|[1-9][0-9]*)$,minLength=1,maxLength=20"`
}

type CommandIDs struct {
	CommandIDs  []string `json:"command_ids" jsonschema:"minItems=1,maxItems=32"`
	AfterCursor *string  `json:"after_cursor,omitempty" jsonschema_description:"Continues a page cut at its limit after its last entry's cursor, as a decimal string." jsonschema:"pattern=^(0|[1-9][0-9]*)$,minLength=1,maxLength=20"`
}

// ViewFilter is History's view filter for a page read.
type ViewFilter struct {
	SkipSupersededDeltas bool           `json:"skip_superseded_deltas,omitempty" jsonschema_description:"Drop streamed deltas whose item completion the read covers."`
	Bodies               []BodyBudget   `json:"bodies,omitempty" jsonschema_description:"The first budget matching a body's field and item kind applies; a body none matches comes whole. Cut bodies are listed in the response's cuts." jsonschema:"maxItems=16"`
	FollowItems          []FollowedItem `json:"follow_items,omitempty" jsonschema_description:"Items whose bodies come whole whatever their budget." jsonschema:"maxItems=32"`
	WindowContext        bool           `json:"window_context,omitempty" jsonschema_description:"Also return, as context, the state and earlier entries the page's entries need: model and effort, the open turn, started items and admitted commands they name."`
}

type BodyBudget struct {
	Field       BodyField  `json:"field"`
	ItemKinds   []ItemKind `json:"item_kinds,omitempty" jsonschema_description:"Empty matches every body of the field, including inputs."`
	MaxBytes    int        `json:"max_bytes" jsonschema_description:"Bodies up to this size come whole." jsonschema:"minimum=0,maximum=262144"`
	PrefixBytes int        `json:"prefix_bytes" jsonschema_description:"A longer body comes as this many leading bytes; zero sends no text. At most max_bytes." jsonschema:"minimum=0,maximum=262144"`
}

type FollowedItem struct {
	ItemID string `json:"item_id" jsonschema:"minLength=1"`
}

// EventKind, BodyField and ItemKind take History's enum value names.
type (
	EventKind string
	BodyField string
	ItemKind  string
)

func (EventKind) JSONSchema() *jsonschema.Schema { return enumSchema(historypb.EventKind_value) }
func (BodyField) JSONSchema() *jsonschema.Schema { return enumSchema(historypb.BodyField_value) }
func (ItemKind) JSONSchema() *jsonschema.Schema  { return enumSchema(eventpb.ItemKind_value) }

// enumSchema lists a proto enum's names except its zero value, which no request means.
func enumSchema(values map[string]int32) *jsonschema.Schema {
	var names []any
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if values[name] != 0 {
			names = append(names, name)
		}
	}
	return &jsonschema.Schema{Type: "string", Enum: names}
}

// ListSessionTurnsArgs is the reviewed schema of History's ListSessionTurnsRequest in its proto JSON form.
type ListSessionTurnsArgs struct {
	SessionID    uuid.UUID `json:"session_id"`
	Limit        int       `json:"limit" jsonschema:"minimum=1,maximum=100"`
	BeforeTurnID *string   `json:"before_turn_id,omitempty" jsonschema_description:"Lists the turns that started before this one; omitted lists from the newest turn." jsonschema:"minLength=1"`
}

type Inputs struct {
	ReadTurns         catalog.Input[ReadTurnsArgs]
	WaitForTurn       catalog.Input[WaitForTurnArgs]
	GetSessionSummary catalog.Input[GetSessionSummaryArgs]
	ReadSessionEvents catalog.Input[ReadSessionEventsArgs]
	ListSessionTurns  catalog.Input[ListSessionTurnsArgs]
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
		"Read one page of the exact retained History Service events for a Session: History's ReadSessionEvents, passed through as is. Supply its UUID, a limit from 1 to 1000, and at most one selection: `after_cursor` (none reads from the beginning), `before_cursor` for the newest entries below a cursor, `turns` by the IDs `history__list_session_turns` returns, `items` by item ID, or `commands` by command ID. `kinds` keeps only some event kinds, and `view` can drop superseded streamed deltas, cut long bodies to a budget, and add the context the page's entries need. Keep all cursors as decimal strings to preserve the full uint64 range. On a full page, continue after the last returned entry's cursor; a short page is complete through `last_cursor`. The result is the History Service response, including its entries, settlements, removals, body cuts, context, feed state, and last cursor. History independently authorizes the selected caller or Action Service profile.",
		"Read session events", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
		return Inputs{}, err
	}
	if inputs.ListSessionTurns, err = catalog.NewServiceInput[ListSessionTurnsArgs](patternBudget, ActionListSessionTurns,
		"List one Session's turns, newest first: History's ListSessionTurns, passed through as is. Supply its UUID and a limit from 1 to 100; pass the oldest listed turn's ID as `before_turn_id` to list further back. Each turn has its ID, first and completion cursors, status, and entry counts by kind, so a reader can pick turns to read with `history__read_session_events`. History independently authorizes the selected caller or Action Service profile.",
		"List session turns", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)}); err != nil {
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
		inputs.ListSessionTurns.Name():  inputs.ListSessionTurns.Definition(),
	}
}
