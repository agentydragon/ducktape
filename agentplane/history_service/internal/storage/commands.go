package storage

import (
	"context"
	"database/sql"
	"slices"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

// SelectedCommandsLimit bounds the commands one ReadSessionEvents page selects.
const SelectedCommandsLimit = 32

// commandSelection holds the selected commands' admission cursors by ID.
type commandSelection map[string]uint64

// keeps reports whether an entry admits or settles a selected command at or after its admission.
func (commands commandSelection) keeps(entry *eventlogpb.EventEntry) bool {
	return slices.ContainsFunc(namedCommands(entry), func(id string) bool {
		admitted, selected := commands[id]
		return selected && entry.GetCursor() >= admitted
	})
}

// commandWindows resolves command IDs into one window from the earliest selected admission through the tail, read for
// admissions and settling entries. kinds narrows it. A command the Session has not admitted, such as one still queued,
// has no entries: its reader learned its ID by sending it, not from History.
func commandWindows(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, last uint64, selection *historypb.CommandIds, kinds []historypb.EventKind) ([]cursorWindow, error) {
	ids := selection.GetCommandIds()
	if len(ids) == 0 || len(ids) > SelectedCommandsLimit || slices.Contains(ids, "") {
		return nil, invalid("command selection")
	}
	if selection.GetAfterCursor() > last {
		return nil, invalid("cursor beyond stored prefix")
	}
	missing := map[string]bool{}
	for _, id := range ids {
		missing[id] = true
	}
	commands := commandSelection{}
	err := scanBack(ctx, readLimits, tx, sessionID, historypb.EventKind_EVENT_KIND_COMMAND_ADMITTED, last, func(entry *eventlogpb.EventEntry) bool {
		if id := entry.GetEvent().GetCommandAdmitted().GetCommand().GetCommandId(); missing[id] {
			delete(missing, id)
			commands[id] = entry.GetCursor()
		}
		return len(missing) > 0
	})
	if err != nil || len(commands) == 0 {
		return nil, err
	}
	windowKinds := append([]historypb.EventKind{historypb.EventKind_EVENT_KIND_COMMAND_ADMITTED}, settlingKinds...)
	if len(kinds) > 0 {
		windowKinds = slices.DeleteFunc(windowKinds, func(kind historypb.EventKind) bool { return !slices.Contains(kinds, kind) })
	}
	if len(windowKinds) == 0 {
		return nil, nil
	}
	first := last
	for _, admitted := range commands {
		first = min(first, admitted)
	}
	return []cursorWindow{{first: max(first, selection.GetAfterCursor()+1), last: last, kinds: windowKinds, keeps: commands.keeps}}, nil
}
