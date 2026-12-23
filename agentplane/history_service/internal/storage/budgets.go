package storage

import (
	"context"
	"database/sql"
	"slices"
	"unicode/utf8"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

const (
	// BodyBudgetsLimit bounds the budgets in one view filter.
	BodyBudgetsLimit = 16
	// BodyBudgetMaxBytes bounds a budget's max_bytes.
	BodyBudgetMaxBytes = 256 << 10
)

// validView rejects a view filter whose budgets are malformed.
func validView(view *historypb.ViewFilter) error {
	if len(view.GetBodies()) > BodyBudgetsLimit {
		return invalid("body budgets")
	}
	for _, budget := range view.GetBodies() {
		if _, known := historypb.BodyField_name[int32(budget.GetField())]; !known || budget.GetField() == historypb.BodyField_BODY_FIELD_UNSPECIFIED ||
			budget.GetMaxBytes() > BodyBudgetMaxBytes || budget.GetPrefixBytes() > budget.GetMaxBytes() {
			return invalid("body budget")
		}
	}
	return nil
}

// body is an entry's budgeted text: its field, its item (empty for inputs), and the text to cut in place.
type body struct {
	field  historypb.BodyField
	itemID string
	text   *string
}

// entryBody is the completed body an entry carries, or false.
func entryBody(entry *eventlogpb.EventEntry) (body, bool) {
	switch observation := entry.GetEvent().GetObservation().(type) {
	case *eventpb.Event_ItemCompleted:
		switch outcome := observation.ItemCompleted.GetOutcome().(type) {
		case *eventpb.ItemCompleted_Text:
			return body{historypb.BodyField_BODY_FIELD_TEXT, observation.ItemCompleted.GetItemId(), &outcome.Text}, true
		case *eventpb.ItemCompleted_Tool:
			if outcome.Tool != nil {
				return body{historypb.BodyField_BODY_FIELD_TOOL_OUTPUT, observation.ItemCompleted.GetItemId(), &outcome.Tool.Output}, true
			}
		}
	case *eventpb.Event_ToolArguments:
		if observation.ToolArguments != nil {
			return body{historypb.BodyField_BODY_FIELD_TOOL_ARGUMENTS, observation.ToolArguments.GetItemId(), &observation.ToolArguments.ArgumentsJson}, true
		}
	case *eventpb.Event_CommandAdmitted:
		if input, submitted := observation.CommandAdmitted.GetCommand().GetOperation().(*commandpb.Command_SubmitInput); submitted && input.SubmitInput != nil {
			return body{historypb.BodyField_BODY_FIELD_INPUT, "", &input.SubmitInput.Text}, true
		}
	case *eventpb.Event_HarnessUserMessageConfirmed:
		if observation.HarnessUserMessageConfirmed != nil {
			return body{historypb.BodyField_BODY_FIELD_INPUT, "", &observation.HarnessUserMessageConfirmed.Text}, true
		}
	}
	return body{}, false
}

// cutBodies cuts the ascending entries' bodies to the view's budgets in place and returns the cuts. An item's kind
// comes from its ItemStarted: in entries, or found by reading ItemStarted entries back from the first body.
func cutBodies(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, view *historypb.ViewFilter, entries []*eventlogpb.EventEntry) ([]*historypb.BodyCut, error) {
	budgets := view.GetBodies()
	if len(budgets) == 0 {
		return nil, nil
	}
	kinds := map[string]eventpb.ItemKind{}
	for _, entry := range entries {
		if started := entry.GetEvent().GetItemStarted(); started != nil {
			kinds[started.GetItemId()] = started.GetKind()
		}
	}
	unknown := map[string]bool{}
	upper := uint64(0)
	for _, entry := range entries {
		if body, budgeted := entryBody(entry); budgeted && body.itemID != "" {
			if _, known := kinds[body.itemID]; !known && !unknown[body.itemID] {
				unknown[body.itemID] = true
				upper = max(upper, entry.GetCursor())
			}
		}
	}
	if len(unknown) > 0 && slices.ContainsFunc(budgets, func(budget *historypb.BodyBudget) bool { return len(budget.GetItemKinds()) > 0 }) {
		err := scanBack(ctx, tx, sessionID, historypb.EventKind_EVENT_KIND_ITEM_STARTED, upper, func(entry *eventlogpb.EventEntry) bool {
			started := entry.GetEvent().GetItemStarted()
			if unknown[started.GetItemId()] {
				delete(unknown, started.GetItemId())
				kinds[started.GetItemId()] = started.GetKind()
			}
			return len(unknown) > 0
		})
		if err != nil {
			return nil, err
		}
	}
	var cuts []*historypb.BodyCut
	for _, entry := range entries {
		body, budgeted := entryBody(entry)
		if !budgeted {
			continue
		}
		index := slices.IndexFunc(budgets, func(budget *historypb.BodyBudget) bool {
			if budget.GetField() != body.field {
				return false
			}
			kind, known := kinds[body.itemID]
			return len(budget.GetItemKinds()) == 0 || (known && slices.Contains(budget.GetItemKinds(), kind))
		})
		if index < 0 || len(*body.text) <= int(budgets[index].GetMaxBytes()) {
			continue
		}
		full := len(*body.text)
		kept := int(budgets[index].GetPrefixBytes())
		for kept > 0 && !utf8.RuneStart((*body.text)[kept]) {
			kept--
		}
		*body.text = (*body.text)[:kept]
		cuts = append(cuts, &historypb.BodyCut{Cursor: entry.GetCursor(), Field: body.field, FullBytes: uint64(full), KeptBytes: uint64(kept)})
	}
	return cuts, nil
}
