package storage

import (
	"context"
	"database/sql"
	"maps"
	"slices"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

// dependencies tracks the items and commands whose entries at or before one stream's start the stream has sent. An
// entry depends on the ItemStarted of each item it names and the reconciliations naming that item, and on the
// admission of each command it names and the entries settling that command. The stream sends those at or before its
// start ahead of the entries naming them; later ones come in the stream itself.
type dependencies struct {
	start    uint64
	items    map[string]bool
	commands map[string]bool
}

func newDependencies(start uint64) *dependencies {
	return &dependencies{start: start, items: map[string]bool{}, commands: map[string]bool{}}
}

// namedItems are the items an entry names.
func namedItems(entry *eventlogpb.EventEntry) []string {
	if reconciled := entry.GetEvent().GetConversationReconciled(); reconciled != nil {
		ids := make([]string, 0, len(reconciled.GetItems()))
		for _, recovery := range reconciled.GetItems() {
			ids = append(ids, recovery.GetItemId())
		}
		return ids
	}
	return nonEmpty(entryItemID(entry))
}

// namedCommands are the commands an entry names.
func namedCommands(entry *eventlogpb.EventEntry) []string {
	if admitted := entry.GetEvent().GetCommandAdmitted(); admitted != nil {
		return nonEmpty(admitted.GetCommand().GetCommandId())
	}
	return settledCommands(entry)
}

// unresolved returns the items and commands the entries name whose earlier entries the stream has not sent. An
// ItemStarted or admission after the start resolves its item or command: the stream sends what follows it.
func (d *dependencies) unresolved(entries []*eventlogpb.EventEntry) (items, commands map[string]bool) {
	items, commands = map[string]bool{}, map[string]bool{}
	for _, entry := range entries {
		if entry.GetCursor() > d.start {
			if started := entry.GetEvent().GetItemStarted(); started != nil {
				d.items[started.GetItemId()] = true
			}
			if admitted := entry.GetEvent().GetCommandAdmitted(); admitted != nil {
				d.commands[admitted.GetCommand().GetCommandId()] = true
			}
		}
		for _, id := range namedItems(entry) {
			if !d.items[id] {
				items[id] = true
			}
		}
		for _, id := range namedCommands(entry) {
			if !d.commands[id] {
				commands[id] = true
			}
		}
	}
	return items, commands
}

// lookup reads, in cursor order, the entries of the kinds at or before the start that the items and commands depend
// on, and what those depend on in turn, and marks them all sent. It reads items only when the kinds include
// ItemStarted and commands only when they include CommandAdmitted: a lookup ends at the item's start or the command's
// admission.
func (d *dependencies) lookup(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, kinds []historypb.EventKind, items, commands map[string]bool) ([]*eventlogpb.EventEntry, error) {
	request := pageRequest{kinds: kinds}
	found := map[uint64]*eventlogpb.EventEntry{}
	for len(items) > 0 || len(commands) > 0 {
		var read []*eventlogpb.EventEntry
		if len(items) > 0 && request.requestsKind(historypb.EventKind_EVENT_KIND_ITEM_STARTED) {
			entries, err := d.itemEntries(ctx, readLimits, tx, sessionID, request, items)
			if err != nil {
				return nil, err
			}
			read = append(read, entries...)
		}
		if len(commands) > 0 && request.requestsKind(historypb.EventKind_EVENT_KIND_COMMAND_ADMITTED) {
			entries, err := d.commandEntries(ctx, readLimits, tx, sessionID, request, commands)
			if err != nil {
				return nil, err
			}
			read = append(read, entries...)
		}
		maps.Copy(d.items, items)
		maps.Copy(d.commands, commands)
		items, commands = d.unresolved(read)
		for _, entry := range read {
			found[entry.GetCursor()] = entry
		}
	}
	return slices.SortedFunc(maps.Values(found), func(a, b *eventlogpb.EventEntry) int { return compareCursors(a.GetCursor(), b.GetCursor()) }), nil
}

// itemEntries reads each item's ItemStarted at or before the start and the reconciliations naming the items there.
func (d *dependencies) itemEntries(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, request pageRequest, items map[string]bool) ([]*eventlogpb.EventEntry, error) {
	missing := maps.Clone(items)
	var entries []*eventlogpb.EventEntry
	first := uint64(0)
	err := scan(ctx, readLimits, tx, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_ITEM_STARTED}, 0, d.start, true, func(entry *eventlogpb.EventEntry) bool {
		if id := entry.GetEvent().GetItemStarted().GetItemId(); missing[id] {
			delete(missing, id)
			entries = append(entries, entry)
			first = entry.GetCursor()
		}
		return len(missing) > 0
	})
	if err != nil || !request.requestsKind(historypb.EventKind_EVENT_KIND_CONVERSATION_RECONCILED) {
		return entries, err
	}
	if len(missing) > 0 {
		first = 0
	}
	err = scan(ctx, readLimits, tx, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_CONVERSATION_RECONCILED}, first, d.start, false, func(entry *eventlogpb.EventEntry) bool {
		if slices.ContainsFunc(namedItems(entry), func(id string) bool { return items[id] }) {
			entries = append(entries, entry)
		}
		return true
	})
	return entries, err
}

// commandEntries reads each command's admission at or before the start and the requested entries settling it there.
func (d *dependencies) commandEntries(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, request pageRequest, commands map[string]bool) ([]*eventlogpb.EventEntry, error) {
	kinds := []historypb.EventKind{historypb.EventKind_EVENT_KIND_COMMAND_ADMITTED}
	for _, kind := range settlingKinds {
		if request.requestsKind(kind) {
			kinds = append(kinds, kind)
		}
	}
	missing := maps.Clone(commands)
	var entries []*eventlogpb.EventEntry
	err := scan(ctx, readLimits, tx, sessionID, kinds, 0, d.start, true, func(entry *eventlogpb.EventEntry) bool {
		if admitted := entry.GetEvent().GetCommandAdmitted(); admitted != nil {
			if id := admitted.GetCommand().GetCommandId(); missing[id] {
				delete(missing, id)
				entries = append(entries, entry)
			}
			return len(missing) > 0
		}
		if slices.ContainsFunc(settledCommands(entry), func(id string) bool { return missing[id] }) {
			entries = append(entries, entry)
		}
		return true
	})
	return entries, err
}

// contextDependencies adds to a window context, under the request's kinds, the reconciliations through through naming
// the items the view reads, then the entries through through that the context and held entries depend on and neither
// holds. The read items need nothing earlier: the reader holds a followed item's start, and a read item's span begins
// there. It returns the context in cursor order and what it resolved.
func contextDependencies(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, request pageRequest, items itemSelection, contextEntries, held []*eventlogpb.EventEntry, through uint64) ([]*eventlogpb.EventEntry, *dependencies, error) {
	contextEntries = slices.DeleteFunc(contextEntries, func(entry *eventlogpb.EventEntry) bool { return !request.requests(entry) })
	if len(items) > 0 && request.requestsKind(historypb.EventKind_EVENT_KIND_CONVERSATION_RECONCILED) {
		first := through
		for _, span := range items {
			first = min(first, span.first)
		}
		err := scan(ctx, readLimits, tx, sessionID, []historypb.EventKind{historypb.EventKind_EVENT_KIND_CONVERSATION_RECONCILED}, first-1, through, false, func(entry *eventlogpb.EventEntry) bool {
			if slices.ContainsFunc(namedItems(entry), func(id string) bool { span, read := items[id]; return read && entry.GetCursor() >= span.first }) {
				contextEntries = append(contextEntries, entry)
			}
			return true
		})
		if err != nil {
			return nil, nil, err
		}
	}
	deps := newDependencies(through)
	for id := range items {
		deps.items[id] = true
	}
	holds := map[uint64]bool{}
	for _, entry := range slices.Concat(contextEntries, held) {
		holds[entry.GetCursor()] = true
	}
	pendingItems, pendingCommands := deps.unresolved(slices.Concat(contextEntries, held))
	needed, err := deps.lookup(ctx, readLimits, tx, sessionID, request.kinds, pendingItems, pendingCommands)
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range needed {
		if !holds[entry.GetCursor()] {
			contextEntries = append(contextEntries, entry)
		}
	}
	slices.SortFunc(contextEntries, func(a, b *eventlogpb.EventEntry) int { return compareCursors(a.GetCursor(), b.GetCursor()) })
	return contextEntries, deps, nil
}
