package storage

import (
	"context"
	"database/sql"
	"slices"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

// completionKinds are the kinds whose entries complete an item field's streamed deltas.
var completionKinds = []historypb.EventKind{
	historypb.EventKind_EVENT_KIND_TOOL_ARGUMENTS,
	historypb.EventKind_EVENT_KIND_ITEM_COMPLETED,
}

// deltaTarget is the item field a streamed delta entry adds to, or nil.
func deltaTarget(entry *eventlogpb.EventEntry) *target {
	switch observation := entry.GetEvent().GetObservation().(type) {
	case *eventpb.Event_TextDelta:
		return &target{observation.TextDelta.GetItemId(), fieldText}
	case *eventpb.Event_ToolArgumentsDelta:
		return &target{observation.ToolArgumentsDelta.GetItemId(), fieldArguments}
	case *eventpb.Event_ToolOutputDelta:
		return &target{observation.ToolOutputDelta.GetItemId(), fieldOutput}
	}
	return nil
}

// supersession finds the completions that supersede streamed deltas at or before through. A forward reader
// asks about consecutive batches; each completion cursor is scanned at most once.
type supersession struct {
	tx        *sql.Tx
	sessionID uuid.UUID
	through   uint64
	// Completion cursors by item field, ascending, for every completion at or below scanned.
	completions map[target][]uint64
	scanned     uint64
	started     bool
}

func newSupersession(tx *sql.Tx, sessionID uuid.UUID, through uint64) *supersession {
	return &supersession{tx: tx, sessionID: sessionID, through: through, completions: map[target][]uint64{}}
}

// record notes a completion entry the reader saw itself.
func (s *supersession) record(entry *eventlogpb.EventEntry) {
	if completed := completionTarget(entry); completed != nil && !slices.Contains(s.completions[*completed], entry.GetCursor()) {
		s.completions[*completed] = append(s.completions[*completed], entry.GetCursor())
		slices.Sort(s.completions[*completed])
	}
}

// superseded reports whether a completion of the delta's field follows it among those known.
func (s *supersession) superseded(entry *eventlogpb.EventEntry) bool {
	delta := deltaTarget(entry)
	return delta != nil && slices.ContainsFunc(s.completions[*delta], func(cursor uint64) bool { return cursor > entry.GetCursor() })
}

// drop removes superseded deltas from ascending entries, first scanning completions forward from the earliest
// delta until every delta's field has a later completion or the scan reaches through.
func (s *supersession) drop(ctx context.Context, readLimits blockReadLimits, entries []*eventlogpb.EventEntry) ([]*eventlogpb.EventEntry, error) {
	unresolved := func() bool {
		return slices.ContainsFunc(entries, func(entry *eventlogpb.EventEntry) bool {
			return deltaTarget(entry) != nil && !s.superseded(entry)
		})
	}
	for unresolved() && (!s.started || s.scanned < s.through) {
		if !s.started {
			first := slices.IndexFunc(entries, func(entry *eventlogpb.EventEntry) bool { return deltaTarget(entry) != nil })
			s.scanned, s.started = entries[first].GetCursor(), true
		}
		page, err := eventReferences(ctx, s.tx, s.sessionID, s.scanned, s.through, completionKinds, turnScanPage, false)
		if err != nil {
			return nil, err
		}
		completions, err := loadEntries(ctx, readLimits, s.tx, s.sessionID, page)
		if err != nil {
			return nil, err
		}
		for _, completion := range completions {
			s.record(completion)
		}
		s.scanned = s.through
		if len(page) == turnScanPage {
			s.scanned = page[len(page)-1].cursor
		}
	}
	return slices.DeleteFunc(entries, s.superseded), nil
}
