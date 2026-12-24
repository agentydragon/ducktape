package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"

	"google.golang.org/protobuf/proto"
)

type eventReference struct {
	cursor uint64
	kind   historypb.EventKind
	size   int
	block  *blockReference
}

// blockReference names the block holding a packed entry, with the length of its stored payload.
type blockReference struct {
	first       uint64
	storedBytes int
}

// One EventBlocks result buffers at most as many payload bytes as blockReadBatch full blocks:
// sqlc :many reads a whole result set before returning it.
const blockReadBytes = blockReadBatch * eventblock.MaxStoredBytes

// blockBatches groups blocks, in cursor order, into EventBlocks reads of at most blockReadBytes each.
func blockBatches(blocks map[uint64]int) [][]int64 {
	firsts := slices.Sorted(maps.Keys(blocks))
	var batches [][]int64
	var batch []int64
	bytes := 0
	for _, first := range firsts {
		if len(batch) > 0 && bytes+blocks[first] > blockReadBytes {
			batches = append(batches, batch)
			batch, bytes = nil, 0
		}
		batch = append(batch, int64(first))
		bytes += blocks[first]
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}
	return batches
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
var readableKinds = func() []int32 {
	var result []int32
	for n := range historypb.EventKind_name {
		if n != 0 {
			result = append(result, n)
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
	selected := readableKinds
	if len(kinds) > 0 {
		selected = make([]int32, len(kinds))
		for i, k := range kinds {
			selected[i] = int32(k)
		}
	}
	q := sqlcdb.New(tx)
	references, err := rowReferences(ctx, q, sessionID, after, through, selected, len(kinds) == 0, limit, reverse)
	if err != nil {
		return nil, err
	}
	// Seek one straddling block and a bounded range per kind in one round trip.
	p := sqlcdb.BlocksForwardParams{SessionID: sessionID, Kinds: selected, AfterCursor: int64(after), ThroughCursor: int64(through), PageSize: int32(limit)}
	var prev historypb.EventKind
	count := 0
	addBlock := func(r sqlcdb.BlocksForwardRow) error {
		block, kind, cursors, sizes := &blockReference{uint64(r.FirstCursor), int(r.StoredBytes)}, historypb.EventKind(r.Kind), r.Cursors, r.Sizes
		if len(cursors) != len(sizes) {
			return fmt.Errorf("event block index lengths disagree")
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
				references = append(references, eventReference{uint64(c), kind, int(sizes[i]), block})
				count++
			}
		}
		return nil
	}
	if reverse {
		rows, err := q.BlocksReverse(ctx, sqlcdb.BlocksReverseParams{SessionID: p.SessionID, Kinds: p.Kinds, ThroughCursor: p.ThroughCursor, AfterCursor: p.AfterCursor, PageSize: p.PageSize})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if err := addBlock(sqlcdb.BlocksForwardRow(r)); err != nil {
				return nil, err
			}
		}
	} else {
		rows, err := q.BlocksForward(ctx, p)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if err := addBlock(r); err != nil {
				return nil, err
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

// rowReferences reads the ordinary rows' references in one round trip: the first limit of any kind, or with
// kinds selected up to limit of each.
func rowReferences(ctx context.Context, q *sqlcdb.Queries, sessionID uuid.UUID, after, through uint64, kinds []int32, anyKind bool, limit int, reverse bool) ([]eventReference, error) {
	var references []eventReference
	add := func(cursor int64, kind, size int32) {
		references = append(references, eventReference{cursor: uint64(cursor), kind: historypb.EventKind(kind), size: int(size)})
	}
	bounds := sqlcdb.EventsForwardParams{SessionID: sessionID, AfterCursor: int64(after), ThroughCursor: int64(through), PageSize: int32(limit)}
	kindBounds := sqlcdb.KindEventsForwardParams{SessionID: sessionID, Kinds: kinds, AfterCursor: int64(after), ThroughCursor: int64(through), PageSize: int32(limit)}
	switch {
	case anyKind && !reverse:
		rows, err := q.EventsForward(ctx, bounds)
		for _, r := range rows {
			add(r.Cursor, r.Kind, r.Bytes)
		}
		return references, err
	case anyKind:
		rows, err := q.EventsReverse(ctx, sqlcdb.EventsReverseParams(bounds))
		for _, r := range rows {
			add(r.Cursor, r.Kind, r.Bytes)
		}
		return references, err
	case !reverse:
		rows, err := q.KindEventsForward(ctx, kindBounds)
		for _, r := range rows {
			add(r.Cursor, r.Kind, r.Bytes)
		}
		return references, err
	default:
		rows, err := q.KindEventsReverse(ctx, sqlcdb.KindEventsReverseParams(kindBounds))
		for _, r := range rows {
			add(r.Cursor, r.Kind, r.Bytes)
		}
		return references, err
	}
}

func loadEntries(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, references []eventReference) ([]*eventlogpb.EventEntry, error) {
	q := sqlcdb.New(tx)
	if len(references) == 0 {
		return nil, nil
	}
	var cursors []int64
	blocks := map[uint64]int{}
	for _, reference := range references {
		if reference.block == nil {
			cursors = append(cursors, int64(reference.cursor))
		} else {
			blocks[reference.block.first] = reference.block.storedBytes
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
		rows, err := q.EventPayloads(ctx, sessionID, cursors)
		if err != nil {
			return nil, err
		}
		for _, eventPayloadsRow := range rows {
			cursor := uint64(eventPayloadsRow.Cursor)
			entry := &eventlogpb.EventEntry{}
			if err := proto.Unmarshal(eventPayloadsRow.Payload, entry); err != nil {
				return nil, err
			}
			if entry.GetCursor() != cursor {
				return nil, fmt.Errorf("event %d disagrees with its row cursor", entry.GetCursor())
			}
			byCursor[cursor] = loadedEntry{entry, len(eventPayloadsRow.Payload)}
		}
	}
	for _, batch := range blockBatches(blocks) {
		rows, err := q.EventBlocks(ctx, sessionID, batch)
		if err != nil {
			return nil, err
		}
		for _, eventBlocksRow := range rows {
			first := uint64(eventBlocksRow.FirstCursor)
			last := uint64(eventBlocksRow.LastCursor)
			sizes := eventBlocksRow.Sizes
			entries, _, err := decodeBlock(eventBlocksRow.Payload)
			if err != nil {
				return nil, err
			}
			if len(entries) != len(eventBlocksRow.Cursors) || len(entries) != len(sizes) || entries[0].Cursor != first || entries[len(entries)-1].Cursor != last {
				return nil, fmt.Errorf("event block index disagrees with its content")
			}
			for index, entry := range entries {
				if int64(entry.Cursor) != eventBlocksRow.Cursors[index] || proto.Size(entry) != int(sizes[index]) || observationNumber(entry) != eventBlocksRow.Kind {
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
	countEventPayloadsRow, err := sqlcdb.New(tx).CountEventPayloads(ctx, sessionID, int64(first), int64(last))
	return countEventPayloadsRow.Count, countEventPayloadsRow.Total, err
}

func deleteEventRangesObserved(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, ranges []*historypb.CursorRange, measured *appendMeasurements) error {
	q := sqlcdb.New(tx)
	if len(ranges) == 0 {
		return nil
	}
	firsts, lasts := make([]int64, len(ranges)), make([]int64, len(ranges))
	for index, r := range ranges {
		firsts[index], lasts[index] = int64(r.First), int64(r.Last)
	}
	if err := q.DeleteEvents(ctx, sessionID, firsts, lasts); err != nil {
		return err
	}
	rows, err := q.AffectedBlocks(ctx, sessionID, firsts, lasts)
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
		first := uint64(affectedBlocksRow.FirstCursor)
		entries, frames, err := decodeBlock(affectedBlocksRow.Payload)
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
		if err := q.DeleteBlock(ctx, sessionID, int64(block.first)); err != nil {
			return err
		}
		if len(block.frames) > 0 {
			// Restore exact survivor frames as ordinary rows; a later repack can seal them again.
			for i, f := range block.frames {
				e := block.entries[i]
				if err := q.RestoreEvent(ctx, sqlcdb.RestoreEventParams{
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
