package storage

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

// SelectedItemsLimit bounds the items one ReadSessionEvents page selects.
const SelectedItemsLimit = 32

// itemKinds are the kinds whose entries carry an item ID.
var itemKinds = []historypb.EventKind{
	historypb.EventKind_EVENT_KIND_ITEM_STARTED,
	historypb.EventKind_EVENT_KIND_TEXT_DELTA,
	historypb.EventKind_EVENT_KIND_TOOL_ARGUMENTS_DELTA,
	historypb.EventKind_EVENT_KIND_TOOL_ARGUMENTS,
	historypb.EventKind_EVENT_KIND_TOOL_OUTPUT_DELTA,
	historypb.EventKind_EVENT_KIND_ITEM_COMPLETED,
}

// itemSpan is an item's inclusive cursor range: its ItemStarted through its first ItemCompleted, or the tail.
type itemSpan struct{ first, last uint64 }

// itemSelection holds the selected items' spans by ID.
type itemSelection map[string]itemSpan

// keeps reports whether an entry belongs to a selected item: inside its span, or a later reconciliation naming it.
func (items itemSelection) keeps(entry *eventlogpb.EventEntry) bool {
	if reconciled := entry.GetEvent().GetConversationReconciled(); reconciled != nil {
		return slices.ContainsFunc(reconciled.GetItems(), func(recovery *eventpb.ItemRecovery) bool {
			span, selected := items[recovery.GetItemId()]
			return selected && entry.GetCursor() > span.first
		})
	}
	span, selected := items[entryItemID(entry)]
	return selected && span.first <= entry.GetCursor() && entry.GetCursor() <= span.last
}

// entryItemID is the item an entry of an item kind belongs to; empty for other kinds.
func entryItemID(entry *eventlogpb.EventEntry) string {
	switch observation := entry.GetEvent().GetObservation().(type) {
	case *eventpb.Event_ItemStarted:
		return observation.ItemStarted.GetItemId()
	case *eventpb.Event_TextDelta:
		return observation.TextDelta.GetItemId()
	case *eventpb.Event_ToolArgumentsDelta:
		return observation.ToolArgumentsDelta.GetItemId()
	case *eventpb.Event_ToolArguments:
		return observation.ToolArguments.GetItemId()
	case *eventpb.Event_ToolOutputDelta:
		return observation.ToolOutputDelta.GetItemId()
	case *eventpb.Event_ItemCompleted:
		return observation.ItemCompleted.GetItemId()
	}
	return ""
}

// itemWindows resolves item IDs into at most two windows: the selected items' spans, read for item kinds and
// reconciliations, then the rest of the journal, read for reconciliations only. kinds narrows both.
func itemWindows(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, last uint64, selection *historypb.ItemIds, kinds []historypb.EventKind) ([]cursorWindow, error) {
	ids := selection.GetItemIds()
	if len(ids) == 0 || len(ids) > SelectedItemsLimit || slices.Contains(ids, "") {
		return nil, invalid("item selection")
	}
	if selection.GetAfterCursor() > last {
		return nil, invalid("cursor beyond stored prefix")
	}
	items := make(itemSelection, len(ids))
	missing := map[string]bool{}
	for _, id := range ids {
		missing[id] = true
	}
	err := scanBack(ctx, readLimits, tx, sessionID, historypb.EventKind_EVENT_KIND_ITEM_STARTED, last, func(entry *eventlogpb.EventEntry) bool {
		if id := entry.GetEvent().GetItemStarted().GetItemId(); missing[id] {
			delete(missing, id)
			items[id] = itemSpan{first: entry.GetCursor(), last: last}
		}
		return len(missing) > 0
	})
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: item", ErrNotFound)
	}
	first := last
	for _, span := range items {
		first = min(first, span.first)
	}
	if err := endItems(ctx, readLimits, tx, sessionID, items, first, last); err != nil {
		return nil, err
	}
	spanKinds, reconciledKinds := itemKinds, []historypb.EventKind{historypb.EventKind_EVENT_KIND_CONVERSATION_RECONCILED}
	if len(kinds) > 0 {
		unrequested := func(kind historypb.EventKind) bool { return !slices.Contains(kinds, kind) }
		spanKinds = slices.DeleteFunc(slices.Clone(spanKinds), unrequested)
		reconciledKinds = slices.DeleteFunc(reconciledKinds, unrequested)
	}
	end := uint64(0)
	for _, span := range items {
		end = max(end, span.last)
	}
	after := selection.GetAfterCursor()
	var windows []cursorWindow
	if spanWindowKinds := append(slices.Clone(spanKinds), reconciledKinds...); len(spanWindowKinds) > 0 {
		windows = append(windows, cursorWindow{first: max(first, after+1), last: end, kinds: spanWindowKinds, keeps: items.keeps})
	}
	if len(reconciledKinds) > 0 && end < last {
		windows = append(windows, cursorWindow{first: max(end+1, after+1), last: last, kinds: reconciledKinds, keeps: items.keeps})
	}
	return windows, nil
}

// endItems ends each item's span at its first ItemCompleted.
func endItems(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, items itemSelection, after, last uint64) error {
	ended := map[string]bool{}
	for len(ended) < len(items) && after < last {
		completions, err := kindEntries(ctx, readLimits, tx, sessionID, after, last, historypb.EventKind_EVENT_KIND_ITEM_COMPLETED, turnScanPage, false)
		if err != nil {
			return err
		}
		for _, entry := range completions {
			id := entry.GetEvent().GetItemCompleted().GetItemId()
			if span, selected := items[id]; selected && !ended[id] && span.first < entry.GetCursor() {
				items[id] = itemSpan{first: span.first, last: entry.GetCursor()}
				ended[id] = true
			}
		}
		if len(completions) < turnScanPage {
			return nil
		}
		after = completions[len(completions)-1].GetCursor()
	}
	return nil
}
