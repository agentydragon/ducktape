package storage

import (
	"context"
	"database/sql"
	"slices"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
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
	// FollowedItemsLimit bounds the items one view filter follows.
	FollowedItemsLimit = 32
)

// validView rejects a view filter whose budgets or followed items are malformed.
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
	if len(view.GetFollowItems()) > FollowedItemsLimit {
		return invalid("followed items")
	}
	followed := map[string]bool{}
	for _, item := range view.GetFollowItems() {
		if item.GetItemId() == "" || followed[item.GetItemId()] {
			return invalid("followed item")
		}
		followed[item.GetItemId()] = true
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

// deltaBody is the streamed text a delta entry adds to its item field, or false.
func deltaBody(entry *eventlogpb.EventEntry) (body, bool) {
	switch observation := entry.GetEvent().GetObservation().(type) {
	case *eventpb.Event_TextDelta:
		if observation.TextDelta != nil {
			return body{historypb.BodyField_BODY_FIELD_TEXT, observation.TextDelta.GetItemId(), &observation.TextDelta.Text}, true
		}
	case *eventpb.Event_ToolArgumentsDelta:
		if observation.ToolArgumentsDelta != nil {
			return body{historypb.BodyField_BODY_FIELD_TOOL_ARGUMENTS, observation.ToolArgumentsDelta.GetItemId(), &observation.ToolArgumentsDelta.PartialJson}, true
		}
	case *eventpb.Event_ToolOutputDelta:
		if observation.ToolOutputDelta != nil {
			return body{historypb.BodyField_BODY_FIELD_TOOL_OUTPUT, observation.ToolOutputDelta.GetItemId(), &observation.ToolOutputDelta.Text}, true
		}
	}
	return body{}, false
}

// itemField is one item's streamed field.
type itemField struct {
	itemID string
	field  historypb.BodyField
}

// itemStart is an item's ItemStarted: its kind and cursor. found is false for an item with none.
type itemStart struct {
	kind   eventpb.ItemKind
	cursor uint64
	found  bool
}

// streamed counts an item field's delta bytes from the item's start through a cursor.
type streamed struct {
	bytes   int
	through uint64
}

// viewBudget cuts a reader's entries to a view's budgets as it reads them in ascending runs of consecutive cursors,
// counting each item field's streamed bytes across them. Its methods do nothing on a nil budget.
type viewBudget struct {
	budgets  []*historypb.BodyBudget
	followed map[string]bool
	starts   map[string]itemStart
	counts   map[itemField]*streamed
	// runStart is the first cursor of the run being read: the reader has seen every entry from there on.
	runStart uint64
	cuts     []*historypb.BodyCut
}

// newBudget is the budget for a view, or nil when it has no budgets.
func newBudget(view *historypb.ViewFilter) *viewBudget {
	if len(view.GetBodies()) == 0 {
		return nil
	}
	followed := map[string]bool{}
	for _, item := range view.GetFollowItems() {
		followed[item.GetItemId()] = true
	}
	return &viewBudget{budgets: view.GetBodies(), followed: followed, starts: map[string]itemStart{}, counts: map[itemField]*streamed{}}
}

// startRun notes that the next entries begin a run at first, after cursors the reader has not seen.
func (b *viewBudget) startRun(first uint64) {
	if b != nil {
		b.runStart = first
	}
}

// takeCuts returns the cuts made since the last call.
func (b *viewBudget) takeCuts() []*historypb.BodyCut {
	if b == nil {
		return nil
	}
	cuts := b.cuts
	b.cuts = nil
	return cuts
}

// cutsDeltas reports whether a budget can leave deltas out, so a reader must read on past the ones it drops.
func (b *viewBudget) cutsDeltas() bool {
	return b != nil && slices.ContainsFunc(b.budgets, func(budget *historypb.BodyBudget) bool {
		_, streamedField := streamedKinds[budget.GetField()]
		return streamedField
	})
}

// budgetsField reports whether some budget names the field.
func (b *viewBudget) budgetsField(field historypb.BodyField) bool {
	return slices.ContainsFunc(b.budgets, func(budget *historypb.BodyBudget) bool { return budget.GetField() == field })
}

// match is the first budget for a body of the field whose item has the given start, or nil.
func (b *viewBudget) match(field historypb.BodyField, start itemStart) *historypb.BodyBudget {
	index := slices.IndexFunc(b.budgets, func(budget *historypb.BodyBudget) bool {
		return budget.GetField() == field && (len(budget.GetItemKinds()) == 0 || (start.found && slices.Contains(budget.GetItemKinds(), start.kind)))
	})
	if index < 0 {
		return nil
	}
	return b.budgets[index]
}

// apply cuts the next ascending entries of the current run in place and keeps up to limit of them, leaving out
// deltas past their budget. It reports whether entries it did not look at remain.
func (b *viewBudget) apply(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, entries []*eventlogpb.EventEntry, limit int) ([]*eventlogpb.EventEntry, bool, error) {
	if b == nil {
		if len(entries) > limit {
			return entries[:limit], true, nil
		}
		return entries, false, nil
	}
	if err := b.prepare(ctx, readLimits, tx, sessionID, entries); err != nil {
		return nil, false, err
	}
	var kept []*eventlogpb.EventEntry
	for _, entry := range entries {
		if len(kept) == limit {
			return kept, true, nil
		}
		if b.keep(entry) {
			kept = append(kept, entry)
		}
	}
	return kept, false, nil
}

// prepare finds the starts of the entries' items it has not met and counts the earlier streamed bytes of the item
// fields whose deltas the entries continue.
func (b *viewBudget) prepare(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, entries []*eventlogpb.EventEntry) error {
	for _, entry := range entries {
		if started := entry.GetEvent().GetItemStarted(); started != nil {
			b.starts[started.GetItemId()] = itemStart{kind: started.GetKind(), cursor: entry.GetCursor(), found: true}
		}
	}
	// A completed body needs its item's kind only for a budget naming kinds; a delta needs its item's start to count
	// the bytes streamed before it.
	kinds := slices.ContainsFunc(b.budgets, func(budget *historypb.BodyBudget) bool { return len(budget.GetItemKinds()) > 0 })
	unknown := map[string]bool{}
	upper := uint64(0)
	for _, entry := range entries {
		var itemID string
		if completed, isCompleted := entryBody(entry); isCompleted && kinds {
			itemID = completed.itemID
		} else if delta, isDelta := deltaBody(entry); isDelta && b.counts[itemField{delta.itemID, delta.field}] == nil && b.budgetsField(delta.field) {
			itemID = delta.itemID
		}
		if _, met := b.starts[itemID]; itemID != "" && !met && !b.followed[itemID] && !unknown[itemID] {
			unknown[itemID] = true
			upper = max(upper, entry.GetCursor())
		}
	}
	if len(unknown) > 0 {
		err := scanBack(ctx, readLimits, tx, sessionID, historypb.EventKind_EVENT_KIND_ITEM_STARTED, upper, func(entry *eventlogpb.EventEntry) bool {
			started := entry.GetEvent().GetItemStarted()
			if unknown[started.GetItemId()] {
				delete(unknown, started.GetItemId())
				b.starts[started.GetItemId()] = itemStart{kind: started.GetKind(), cursor: entry.GetCursor(), found: true}
			}
			return len(unknown) > 0
		})
		if err != nil {
			return err
		}
		for itemID := range unknown {
			b.starts[itemID] = itemStart{}
		}
	}
	for _, entry := range entries {
		delta, isDelta := deltaBody(entry)
		if !isDelta || b.followed[delta.itemID] {
			continue
		}
		key := itemField{delta.itemID, delta.field}
		budget := b.match(delta.field, b.starts[delta.itemID])
		count := b.counts[key]
		if budget == nil || (count != nil && count.through+1 >= b.runStart) {
			continue
		}
		if count == nil {
			count = &streamed{through: b.starts[delta.itemID].cursor}
			b.counts[key] = count
		}
		// The run starts after the deltas last counted: count the ones between.
		if err := countStreamed(ctx, readLimits, tx, sessionID, key, count, b.runStart-1, int(budget.GetPrefixBytes())); err != nil {
			return err
		}
	}
	return nil
}

// streamedKinds is the delta kind of each streamed field.
var streamedKinds = map[historypb.BodyField]historypb.EventKind{
	historypb.BodyField_BODY_FIELD_TEXT:           historypb.EventKind_EVENT_KIND_TEXT_DELTA,
	historypb.BodyField_BODY_FIELD_TOOL_ARGUMENTS: historypb.EventKind_EVENT_KIND_TOOL_ARGUMENTS_DELTA,
	historypb.BodyField_BODY_FIELD_TOOL_OUTPUT:    historypb.EventKind_EVENT_KIND_TOOL_OUTPUT_DELTA,
}

// countStreamed adds the item field's delta bytes after count.through and through through, stopping once they
// pass limit, past which every later delta is left out whatever its size.
func countStreamed(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, key itemField, count *streamed, through uint64, limit int) error {
	for after := count.through; after < through && count.bytes <= limit; {
		references, err := eventReferences(ctx, tx, sessionID, after, through, []historypb.EventKind{streamedKinds[key.field]}, windowScanPage, false)
		if err != nil {
			return err
		}
		deltas, err := loadEntries(ctx, readLimits, tx, sessionID, references)
		if err != nil {
			return err
		}
		for _, entry := range deltas {
			if delta, isDelta := deltaBody(entry); isDelta && delta.itemID == key.itemID {
				count.bytes += len(*delta.text)
			}
		}
		if len(references) < windowScanPage {
			break
		}
		after = references[len(references)-1].cursor
	}
	count.through = max(count.through, through)
	return nil
}

// keep cuts the entry's body to its budget, reporting false for a delta past its budget.
func (b *viewBudget) keep(entry *eventlogpb.EventEntry) bool {
	if completed, isCompleted := entryBody(entry); isCompleted {
		budget := b.match(completed.field, b.starts[completed.itemID])
		if budget == nil || b.followed[completed.itemID] || len(*completed.text) <= int(budget.GetMaxBytes()) {
			return true
		}
		b.cut(entry, completed, int(budget.GetPrefixBytes()))
		return true
	}
	delta, isDelta := deltaBody(entry)
	if !isDelta || b.followed[delta.itemID] {
		return true
	}
	budget := b.match(delta.field, b.starts[delta.itemID])
	if budget == nil {
		return true
	}
	count := b.counts[itemField{delta.itemID, delta.field}]
	before, size, prefix := count.bytes, len(*delta.text), int(budget.GetPrefixBytes())
	count.bytes, count.through = before+size, entry.GetCursor()
	switch {
	case before > prefix:
		return false
	case before+size > prefix:
		b.cut(entry, delta, prefix-before)
	}
	return true
}

// cut keeps the first kept bytes of the entry's body, backed off to a character boundary, and records the cut.
func (b *viewBudget) cut(entry *eventlogpb.EventEntry, cut body, kept int) {
	full := len(*cut.text)
	*cut.text = (*cut.text)[:prefixLength(*cut.text, kept)]
	b.cuts = append(b.cuts, &historypb.BodyCut{Cursor: entry.GetCursor(), Field: cut.field, FullBytes: uint64(full), KeptBytes: uint64(len(*cut.text))})
}
