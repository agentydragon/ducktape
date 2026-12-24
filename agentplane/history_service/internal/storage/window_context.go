package storage

import (
	"context"
	"database/sql"
	"slices"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

// openCommandScan bounds the admissions a window context looks back over for commands still open at its start.
const openCommandScan = 256

// scan visits the entries of the kinds after after and through through, ascending or descending, until visit returns
// false.
func scan(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, kinds []historypb.EventKind, after, through uint64, reverse bool, visit func(*eventlogpb.EventEntry) bool) error {
	for after < through {
		references, err := eventReferences(ctx, tx, sessionID, after, through, kinds, turnScanPage, reverse)
		if err != nil {
			return err
		}
		entries, err := loadEntries(ctx, tx, sessionID, references)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !visit(entry) {
				return nil
			}
		}
		if len(references) < turnScanPage {
			return nil
		}
		if reverse {
			through = references[len(references)-1].cursor - 1
		} else {
			after = references[len(references)-1].cursor
		}
	}
	return nil
}

// settledCommands are the commands an entry settles.
func settledCommands(entry *eventlogpb.EventEntry) []string {
	switch observation := entry.GetEvent().GetObservation().(type) {
	case *eventpb.Event_HarnessUserMessageConfirmed:
		return observation.HarnessUserMessageConfirmed.GetOriginCommandIds()
	case *eventpb.Event_CommandFailed:
		return []string{observation.CommandFailed.GetCommandId()}
	case *eventpb.Event_CommandNoop:
		return []string{observation.CommandNoop.GetCommandId()}
	case *eventpb.Event_ModelChanged:
		return nonEmpty(observation.ModelChanged.GetCommandId())
	case *eventpb.Event_ReasoningEffortChanged:
		return nonEmpty(observation.ReasoningEffortChanged.GetCommandId())
	case *eventpb.Event_TurnCompleted:
		return nonEmpty(observation.TurnCompleted.GetInterruptedByCommandId())
	}
	return nil
}

func nonEmpty(commandID string) []string {
	if commandID == "" {
		return nil
	}
	return []string{commandID}
}

// settlingKinds are the kinds of entries that settle commands.
var settlingKinds = []historypb.EventKind{
	historypb.EventKind_EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED,
	historypb.EventKind_EVENT_KIND_COMMAND_FAILED,
	historypb.EventKind_EVENT_KIND_COMMAND_NOOP,
	historypb.EventKind_EVENT_KIND_MODEL_CHANGED,
	historypb.EventKind_EVENT_KIND_REASONING_EFFORT_CHANGED,
	historypb.EventKind_EVENT_KIND_TURN_COMPLETED,
}

// turnEnds are the kinds whose entries can end a turn: its TurnCompleted, or the harness exiting or being lost.
var turnEnds = []historypb.EventKind{
	historypb.EventKind_EVENT_KIND_TURN_COMPLETED,
	historypb.EventKind_EVENT_KIND_HARNESS_EXITED,
	historypb.EventKind_EVENT_KIND_HARNESS_LOST,
}

// windowState is what a view needs from at or before start beyond the items it continues: the latest model, reasoning
// effort and harness lifecycle entries; the latest TurnStarted and the latest one naming a model, each with what ended
// it by start; the confirmed inputs of a turn open at start; the admissions of commands still open at start, looked
// for among the last openCommandScan; and the admissions of commands these entries settle. continued maps each item
// started since the latest TurnStarted and not completed by start to its ItemStarted cursor.
func windowState(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, start uint64) (entries []*eventlogpb.EventEntry, continued map[string]uint64, err error) {
	held := map[uint64]*eventlogpb.EventEntry{}
	add := func(entry *eventlogpb.EventEntry) {
		if entry != nil {
			held[entry.GetCursor()] = entry
		}
	}
	for _, kinds := range [][]historypb.EventKind{
		{historypb.EventKind_EVENT_KIND_MODEL_CHANGED},
		{historypb.EventKind_EVENT_KIND_REASONING_EFFORT_CHANGED},
		{historypb.EventKind_EVENT_KIND_HARNESS_STARTED, historypb.EventKind_EVENT_KIND_HARNESS_EXITED, historypb.EventKind_EVENT_KIND_HARNESS_LOST},
	} {
		if err := scan(ctx, tx, sessionID, kinds, 0, start, true, func(entry *eventlogpb.EventEntry) bool { add(entry); return false }); err != nil {
			return nil, nil, err
		}
	}
	var turn, previous, modelTurn *eventlogpb.EventEntry
	err = scan(ctx, tx, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_TURN_STARTED}, 0, start, true, func(entry *eventlogpb.EventEntry) bool {
		switch {
		case turn == nil:
			turn = entry
		case previous == nil:
			previous = entry
		}
		if modelTurn == nil && entry.GetEvent().GetTurnStarted().GetModel() != "" {
			modelTurn = entry
		}
		return modelTurn == nil || previous == nil
	})
	if err != nil {
		return nil, nil, err
	}
	turnOpen := false
	starts := []*eventlogpb.EventEntry{turn}
	if modelTurn != turn {
		starts = append(starts, modelTurn)
	}
	for _, started := range starts {
		if started == nil {
			continue
		}
		add(started)
		var end *eventlogpb.EventEntry
		err := scan(ctx, tx, sessionID, turnEnds, started.GetCursor(), start, false, func(entry *eventlogpb.EventEntry) bool {
			if completed := entry.GetEvent().GetTurnCompleted(); completed == nil || completed.GetTurnId() == started.GetEvent().GetTurnStarted().GetTurnId() {
				end = entry
			}
			return end == nil
		})
		if err != nil {
			return nil, nil, err
		}
		add(end)
		if started == turn {
			turnOpen = end == nil
		}
	}
	continued = map[string]uint64{}
	if turn != nil {
		after := uint64(0)
		if previous != nil {
			after = previous.GetCursor()
		}
		if turnOpen {
			err := scan(ctx, tx, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_HARNESS_USER_MESSAGE_CONFIRMED}, after, start, false, func(entry *eventlogpb.EventEntry) bool {
				if entry.GetEvent().GetHarnessUserMessageConfirmed().GetTurnId() == turn.GetEvent().GetTurnStarted().GetTurnId() {
					add(entry)
				}
				return true
			})
			if err != nil {
				return nil, nil, err
			}
		}
		if continued, err = continuedItems(ctx, tx, sessionID, turn.GetCursor(), start); err != nil {
			return nil, nil, err
		}
	}
	// Commands still open at start, then the admissions of those the held entries settle.
	wanted := map[string]bool{}
	for _, entry := range held {
		for _, commandID := range settledCommands(entry) {
			wanted[commandID] = true
		}
	}
	settled := map[string]bool{}
	admissions := 0
	err = scan(ctx, tx, sessionID, append([]historypb.EventKind{historypb.EventKind_EVENT_KIND_COMMAND_ADMITTED}, settlingKinds...), 0, start, true, func(entry *eventlogpb.EventEntry) bool {
		admitted := entry.GetEvent().GetCommandAdmitted()
		if admitted == nil {
			for _, commandID := range settledCommands(entry) {
				settled[commandID] = true
			}
			return true
		}
		admissions++
		if commandID := admitted.GetCommand().GetCommandId(); !settled[commandID] || wanted[commandID] {
			add(entry)
			delete(wanted, commandID)
		}
		return admissions < openCommandScan || len(wanted) > 0
	})
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range held {
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(a, b *eventlogpb.EventEntry) int { return compareCursors(a.GetCursor(), b.GetCursor()) })
	return entries, continued, nil
}

func compareCursors(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// continuedItems maps the items started after after and not completed by through to their ItemStarted cursors.
func continuedItems(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, after, through uint64) (map[string]uint64, error) {
	started := map[string]uint64{}
	err := scan(ctx, tx, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_ITEM_STARTED}, after, through, false, func(entry *eventlogpb.EventEntry) bool {
		started[entry.GetEvent().GetItemStarted().GetItemId()] = entry.GetCursor()
		return true
	})
	if err != nil || len(started) == 0 {
		return started, err
	}
	first := through
	for _, cursor := range started {
		first = min(first, cursor)
	}
	err = scan(ctx, tx, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_ITEM_COMPLETED}, first, through, false, func(entry *eventlogpb.EventEntry) bool {
		delete(started, entry.GetEvent().GetItemCompleted().GetItemId())
		return len(started) > 0
	})
	return started, err
}
