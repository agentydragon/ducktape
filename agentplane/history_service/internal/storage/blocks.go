package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

type eventReference struct {
	cursor uint64
	kind   historypb.EventKind
	size   int
	block  *uint64
}

func decodeBlock(payload []byte) ([]*eventlogpb.EventEntry, [][]byte, error) {
	frames, err := eventblock.Decode(payload)
	if err != nil {
		return nil, nil, err
	}
	entries := make([]*eventlogpb.EventEntry, len(frames))
	var previous uint64
	for i, wire := range frames {
		entry, err := unmarshalRawEntry(wire)
		if err != nil {
			return nil, nil, fmt.Errorf("event block entry: %w", err)
		}
		if entry.Cursor <= previous {
			return nil, nil, errors.New("event block cursors are out of order")
		}
		entries[i] = entry
		previous = entry.Cursor
	}
	return entries, frames, nil
}

// All concrete enum values are readable when every writer uses APB blocks.
var readableKinds = func() []int64 {
	var result []int64
	for n := range historypb.EventKind_name {
		if n != 0 {
			result = append(result, int64(n))
		}
	}
	slices.Sort(result)
	return result
}()

// eventReferences merges the singleton index and the packed-kind indexes. Each seek is bounded
// by the requested event count, independent of the length of an excluded or already-read prefix.
func eventReferences(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, after, through uint64, kinds []historypb.EventKind, limit int, reverse bool) ([]eventReference, error) {
	kinds = slices.Clone(kinds)
	slices.Sort(kinds)
	kinds = slices.Compact(kinds)
	var references []eventReference
	readRaw := func(kind *historypb.EventKind) error {
		q := sqlcdb.New(tx)
		p := sqlcdb.EventsForwardParams{SessionID: sessionID, AfterCursor: int64(after), ThroughCursor: int64(through), AllKinds: kind == nil, PageSize: int32(limit)}
		if kind != nil {
			p.Kind = int32(*kind)
		}
		if reverse {
			rows, err := q.EventsReverse(ctx, sqlcdb.EventsReverseParams(p))
			if err != nil {
				return err
			}
			for _, r := range rows {
				references = append(references, eventReference{cursor: uint64(r.Cursor), kind: historypb.EventKind(r.Kind), size: int(r.Bytes)})
			}
		} else {
			rows, err := q.EventsForward(ctx, p)
			if err != nil {
				return err
			}
			for _, r := range rows {
				references = append(references, eventReference{cursor: uint64(r.Cursor), kind: historypb.EventKind(r.Kind), size: int(r.Bytes)})
			}
		}
		return nil
	}
	if len(kinds) == 0 {
		if err := readRaw(nil); err != nil {
			return nil, err
		}
	} else {
		for _, kind := range kinds {
			if err := readRaw(&kind); err != nil {
				return nil, err
			}
		}
	}
	// Seek one straddling block and a bounded range per kind in one round trip.
	selected := readableKinds
	if len(kinds) > 0 {
		selected = make([]int64, len(kinds))
		for i, k := range kinds {
			selected[i] = int64(k)
		}
	}
	q := sqlcdb.New(tx)
	p := sqlcdb.BlocksForwardParams{SessionID: sessionID, Column2: storedSizes(selected), AfterCursor: int64(after), ThroughCursor: int64(through), PageSize: int32(limit)}
	var rows []sqlcdb.BlocksForwardRow
	if reverse {
		result, err := q.BlocksReverse(ctx, sqlcdb.BlocksReverseParams{SessionID: p.SessionID, Column2: p.Column2, AfterCursor: p.AfterCursor, ThroughCursor: p.ThroughCursor, PageSize: p.PageSize})
		if err != nil {
			return nil, err
		}
		for _, r := range result {
			rows = append(rows, sqlcdb.BlocksForwardRow(r))
		}
	} else {
		var err error
		rows, err = q.BlocksForward(ctx, p)
		if err != nil {
			return nil, err
		}
	}
	var prev historypb.EventKind
	count := 0
	for _, r := range rows {
		first, kind, cursors, sizes := uint64(r.FirstCursor), historypb.EventKind(r.Kind), r.Cursors, blockSizes(r.Sizes)
		if len(cursors) != len(sizes) {
			return nil, fmt.Errorf("event block index lengths disagree")
		}
		if kind != prev {
			prev = kind
			count = 0
		}
		if reverse {
			slices.Reverse(cursors)
			slices.Reverse(sizes)
		}
		for i, c := range cursors {
			if count == limit {
				break
			}
			if uint64(c) > after && uint64(c) <= through {
				references = append(references, eventReference{uint64(c), kind, int(sizes[i]), &first})
				count++
			}
		}
	}

	slices.SortFunc(references, func(a, b eventReference) int {
		if a.cursor == b.cursor {
			return 0
		}
		if (a.cursor < b.cursor) != reverse {
			return -1
		}
		return 1
	})
	return references[:min(limit, len(references))], nil
}

func loadEntries(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, references []eventReference) ([]*eventlogpb.EventEntry, error) {
	if len(references) == 0 {
		return nil, nil
	}
	var cursors []int64
	blocks := map[uint64]bool{}
	for _, reference := range references {
		if reference.block == nil {
			cursors = append(cursors, int64(reference.cursor))
		} else {
			blocks[*reference.block] = true
		}
	}
	// Ordinary rows are indexed by their original wire length. Block indexes
	// store the protobuf size of the decoded entry, which may be smaller.
	type loadedEntry struct {
		entry       *eventlogpb.EventEntry
		indexedSize int
	}
	// Keep only requested entries across blocks. A block may straddle the
	// page, with most of its decoded entries outside the requested slices.
	byCursor := make(map[uint64]loadedEntry, len(references))
	for _, reference := range references {
		byCursor[reference.cursor] = loadedEntry{}
	}
	if len(cursors) > 0 {
		rows, err := sqlcdb.New(tx).EventPayloads(ctx, sqlcdb.EventPayloadsParams{
			SessionID: sessionID,
			Column2:   cursors,
		})
		if err != nil {
			return nil, err
		}
		for _, eventPayloadsRow := range rows {
			var cursor uint64
			var payload []byte
			cursor = uint64(eventPayloadsRow.Cursor)
			payload = eventPayloadsRow.Payload
			entry := &eventlogpb.EventEntry{}
			if err := proto.Unmarshal(payload, entry); err != nil {
				return nil, err
			}
			if entry.GetCursor() != cursor {
				return nil, fmt.Errorf("event %d disagrees with its row cursor", entry.GetCursor())
			}
			byCursor[cursor] = loadedEntry{entry, len(payload)}
		}

	}
	if len(blocks) > 0 {
		firsts := make([]int64, 0, len(blocks))
		for first := range blocks {
			firsts = append(firsts, int64(first))
		}
		rows, err := sqlcdb.New(tx).EventBlocks(ctx, sqlcdb.EventBlocksParams{
			SessionID: sessionID,
			Column2:   firsts,
		})
		if err != nil {
			return nil, err
		}
		for _, eventBlocksRow := range rows {
			var first, last uint64
			var kind int32
			var cursors, sizes pq.Int64Array
			var payload []byte
			first = uint64(eventBlocksRow.FirstCursor)
			last = uint64(eventBlocksRow.LastCursor)
			kind = eventBlocksRow.Kind
			cursors = eventBlocksRow.Cursors
			sizes = blockSizes(eventBlocksRow.Sizes)
			payload = eventBlocksRow.Payload
			entries, _, err := decodeBlock(payload)
			if err != nil {
				return nil, err
			}
			if len(entries) != len(cursors) || len(entries) != len(sizes) || entries[0].Cursor != first || entries[len(entries)-1].Cursor != last {
				return nil, fmt.Errorf("event block index disagrees with its content")
			}
			for index, entry := range entries {
				if int64(entry.Cursor) != cursors[index] || int64(proto.Size(entry)) != sizes[index] || observationNumber(entry) != kind {
					return nil, fmt.Errorf("event block index disagrees at cursor %d", entry.Cursor)
				}
				if _, requested := byCursor[entry.GetCursor()]; requested {
					byCursor[entry.GetCursor()] = loadedEntry{entry, int(sizes[index])}
				}
			}
		}

	}
	entries := make([]*eventlogpb.EventEntry, 0, len(references))
	for _, reference := range references {
		loaded := byCursor[reference.cursor]
		if loaded.entry == nil || observationNumber(loaded.entry) != int32(reference.kind) || loaded.indexedSize != reference.size {
			return nil, fmt.Errorf("event %d disagrees with its storage index", reference.cursor)
		}
		entries = append(entries, loaded.entry)
	}
	return entries, nil
}

// ReadEntry reads an exact retained cursor, including a packed entry. Callers hold their own snapshot.
func ReadEntry(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, cursor uint64) (*eventlogpb.EventEntry, error) {
	if cursor == 0 {
		return nil, sql.ErrNoRows
	}
	refs, err := eventReferences(ctx, tx, sessionID, cursor-1, cursor, nil, 1, false)
	if err != nil {
		return nil, err
	}
	entries, err := loadEntries(ctx, tx, sessionID, refs)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, sql.ErrNoRows
	}
	return entries[0], nil
}

// CountEventPayloads counts logical events and uncompressed protobuf bytes, including packed entries.
// Block compression is shared across entries, so it has no exact per-entry physical byte cost.
func CountEventPayloads(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, first, last uint64) (int64, int64, error) {
	var count, size int64
	countEventPayloadsRow, err := sqlcdb.New(tx).CountEventPayloads(ctx, sqlcdb.CountEventPayloadsParams{
		SessionID: sessionID,
		Cursor:    int64(first),
		Cursor_2:  int64(last),
	})
	count = countEventPayloadsRow.Count
	size = countEventPayloadsRow.Total
	return count, size, err
}

func deleteEventRanges(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, ranges []*historypb.CursorRange) error {
	return deleteEventRangesObserved(ctx, tx, sessionID, ranges, nil)
}

func deleteEventRangesObserved(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, ranges []*historypb.CursorRange, measured *appendMeasurements) error {
	if len(ranges) == 0 {
		return nil
	}
	firsts, lasts := make([]int64, len(ranges)), make([]int64, len(ranges))
	for index, r := range ranges {
		firsts[index], lasts[index] = int64(r.First), int64(r.Last)
	}
	if err := sqlcdb.New(tx).DeleteEvents(ctx, sqlcdb.DeleteEventsParams{
		SessionID: sessionID,
		Column2:   firsts,
		Column3:   lasts,
	}); err != nil {
		return err
	}
	rows, err := sqlcdb.New(tx).AffectedBlocks(ctx, sqlcdb.AffectedBlocksParams{
		SessionID: sessionID,
		Column2:   firsts,
		Column3:   lasts,
	})
	if err != nil {
		return err
	}
	type retainedBlock struct {
		frames  [][]byte
		first   uint64
		entries []*eventlogpb.EventEntry
	}
	var retained []retainedBlock
	for _, affectedBlocksRow := range rows {
		var first uint64
		var payload []byte
		first = uint64(affectedBlocksRow.FirstCursor)
		payload = affectedBlocksRow.Payload
		entries, frames, err := decodeBlock(payload)
		if err != nil {
			return err
		}
		kept := retainedBlock{first: first}
		for i, entry := range entries {
			if slices.ContainsFunc(ranges, func(r *historypb.CursorRange) bool { return entry.Cursor >= r.First && entry.Cursor <= r.Last }) {
				continue
			}
			kept.entries = append(kept.entries, entry)
			kept.frames = append(kept.frames, frames[i])
		}
		if len(kept.entries) < len(entries) {
			retained = append(retained, kept)
		}
	}

	for _, block := range retained {
		if err := sqlcdb.New(tx).DeleteBlock(ctx, sqlcdb.DeleteBlockParams{
			SessionID:   sessionID,
			FirstCursor: int64(block.first),
		}); err != nil {
			return err
		}
		if len(block.frames) > 0 {
			// Restore exact survivor frames as ordinary rows; a later repack can seal them again.
			for i, f := range block.frames {
				e := block.entries[i]
				if err := sqlcdb.New(tx).RestoreEvent(ctx, sqlcdb.RestoreEventParams{
					SessionID: sessionID,
					Cursor:    int64(e.Cursor),
					Kind:      int32(observationNumber(e)),
					Payload:   f,
				}); err != nil {
					return err
				}
				measured.addStorageEvent(historypb.EventKind(observationNumber(e)), storageOperationSettlementSurvivorInsert, 1)
			}
		}
	}
	return nil
}
