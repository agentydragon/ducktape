package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

var errEventStorageCorrupt = errors.New("invalid History event storage")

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
	order := "ASC"
	if reverse {
		order = "DESC"
	}
	var references []eventReference
	readRaw := func(kind *historypb.EventKind) error {
		query := `SELECT cursor,kind,octet_length(payload) FROM session_event WHERE session_id=$1 AND cursor>$2 AND cursor<=$3`
		args := []any{sessionID, after, through, limit}
		if kind != nil {
			query += " AND kind=$5"
			args = append(args, *kind)
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY cursor "+order+" LIMIT $4", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var reference eventReference
			if err := rows.Scan(&reference.cursor, &reference.kind, &reference.size); err != nil {
				return err
			}
			references = append(references, reference)
		}
		return rows.Err()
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
	seek := `(SELECT first_cursor,cursors,sizes FROM session_event_block WHERE session_id=$1 AND kind=k.kind
                AND first_cursor<=$3 ORDER BY first_cursor DESC LIMIT 1)
            UNION ALL
            (SELECT first_cursor,cursors,sizes FROM session_event_block WHERE session_id=$1 AND kind=k.kind
                AND first_cursor>$3 AND first_cursor<=$4 ORDER BY first_cursor LIMIT $5)`
	if reverse {
		seek = `(SELECT first_cursor,cursors,sizes FROM session_event_block WHERE session_id=$1 AND kind=k.kind
                AND last_cursor>$4 ORDER BY last_cursor LIMIT 1)
            UNION ALL
            (SELECT first_cursor,cursors,sizes FROM session_event_block WHERE session_id=$1 AND kind=k.kind
                AND last_cursor<=$4 AND last_cursor>$3 ORDER BY last_cursor DESC LIMIT $5)`
	}
	query := `SELECT b.first_cursor,k.kind,b.cursors,b.sizes FROM unnest($2::integer[]) k(kind)
        CROSS JOIN LATERAL (` + seek + `) b ORDER BY k.kind,b.first_cursor ` + order
	rows, err := tx.QueryContext(ctx, query, sessionID, pq.Array(selected), after, through, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var prev historypb.EventKind
	count := 0
	for rows.Next() {
		var first uint64
		var kind historypb.EventKind
		var cursors, sizes pq.Int64Array
		if err := rows.Scan(&first, &kind, &cursors, &sizes); err != nil {
			return nil, err
		}
		if len(cursors) != len(sizes) {
			return nil, fmt.Errorf("%w: event block index lengths disagree", errEventStorageCorrupt)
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
	if err := rows.Err(); err != nil {
		return nil, err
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
		rows, err := tx.QueryContext(ctx, `SELECT cursor,payload FROM session_event WHERE session_id=$1 AND cursor=ANY($2)`, sessionID, pq.Array(cursors))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var cursor uint64
			var payload []byte
			if err := rows.Scan(&cursor, &payload); err != nil {
				rows.Close()
				return nil, err
			}
			entry := &eventlogpb.EventEntry{}
			if err := proto.Unmarshal(payload, entry); err != nil {
				rows.Close()
				return nil, fmt.Errorf("%w: decode entry at cursor %d: %v", errEventStorageCorrupt, cursor, err)
			}
			if entry.GetCursor() != cursor {
				rows.Close()
				return nil, fmt.Errorf("%w: event at cursor %d disagrees with its row cursor", errEventStorageCorrupt, cursor)
			}
			byCursor[cursor] = loadedEntry{entry, len(payload)}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	if len(blocks) > 0 {
		firsts := make([]int64, 0, len(blocks))
		for first := range blocks {
			firsts = append(firsts, int64(first))
		}
		rows, err := tx.QueryContext(ctx, `SELECT first_cursor,last_cursor,kind,cursors,sizes,payload
			FROM session_event_block WHERE session_id=$1 AND first_cursor=ANY($2)`, sessionID, pq.Array(firsts))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var first, last uint64
			var kind int32
			var cursors, sizes pq.Int64Array
			var payload []byte
			if err := rows.Scan(&first, &last, &kind, &cursors, &sizes, &payload); err != nil {
				rows.Close()
				return nil, err
			}
			entries, _, err := decodeBlock(payload)
			if err != nil {
				rows.Close()
				return nil, fmt.Errorf("%w: decode event block at cursor %d: %v", errEventStorageCorrupt, first, err)
			}
			if len(entries) != len(cursors) || len(entries) != len(sizes) || entries[0].Cursor != first || entries[len(entries)-1].Cursor != last {
				rows.Close()
				return nil, fmt.Errorf("%w: event block index disagrees with its content at cursor %d", errEventStorageCorrupt, first)
			}
			for index, entry := range entries {
				if int64(entry.Cursor) != cursors[index] || int64(proto.Size(entry)) != sizes[index] || observationNumber(entry) != kind {
					rows.Close()
					return nil, fmt.Errorf("%w: event block index disagrees at cursor %d", errEventStorageCorrupt, entry.Cursor)
				}
				if _, requested := byCursor[entry.GetCursor()]; requested {
					byCursor[entry.GetCursor()] = loadedEntry{entry, int(sizes[index])}
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	entries := make([]*eventlogpb.EventEntry, 0, len(references))
	for _, reference := range references {
		loaded := byCursor[reference.cursor]
		if loaded.entry == nil || observationNumber(loaded.entry) != int32(reference.kind) || loaded.indexedSize != reference.size {
			return nil, fmt.Errorf("%w: event at cursor %d disagrees with its storage index", errEventStorageCorrupt, reference.cursor)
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
	err := tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(sum(size),0) FROM (
		SELECT octet_length(payload) AS size FROM session_event WHERE session_id=$1 AND cursor BETWEEN $2 AND $3
		UNION ALL
		SELECT e.size FROM session_event_block b CROSS JOIN LATERAL unnest(b.cursors,b.sizes) e(cursor,size)
		WHERE b.session_id=$1 AND b.first_cursor<=$3 AND b.last_cursor>=$2 AND e.cursor BETWEEN $2 AND $3
	) events`, sessionID, first, last).Scan(&count, &size)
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
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_event e WHERE session_id=$1 AND EXISTS (
		SELECT FROM unnest($2::bigint[],$3::bigint[]) r(lo,hi) WHERE e.cursor BETWEEN r.lo AND r.hi)`, sessionID, pq.Array(firsts), pq.Array(lasts)); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT first_cursor,payload FROM session_event_block b WHERE session_id=$1 AND EXISTS (
		SELECT FROM unnest($2::bigint[],$3::bigint[]) r(lo,hi) WHERE b.first_cursor<=r.hi AND b.last_cursor>=r.lo)`, sessionID, pq.Array(firsts), pq.Array(lasts))
	if err != nil {
		return err
	}
	type retainedBlock struct {
		frames  [][]byte
		first   uint64
		entries []*eventlogpb.EventEntry
	}
	var retained []retainedBlock
	for rows.Next() {
		var first uint64
		var payload []byte
		if err := rows.Scan(&first, &payload); err != nil {
			rows.Close()
			return err
		}
		entries, frames, err := decodeBlock(payload)
		if err != nil {
			rows.Close()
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
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, block := range retained {
		if _, err := tx.ExecContext(ctx, `DELETE FROM session_event_block WHERE session_id=$1 AND first_cursor=$2`, sessionID, block.first); err != nil {
			return err
		}
		if len(block.frames) > 0 {
			// Restore exact survivor frames as ordinary rows; a later repack can seal them again.
			for i, f := range block.frames {
				e := block.entries[i]
				if _, err := tx.ExecContext(ctx, `INSERT INTO session_event(session_id,cursor,kind,payload) VALUES($1,$2,$3,$4)`, sessionID, e.Cursor, observationNumber(e), f); err != nil {
					return err
				}
				measured.addStorageEvent(historypb.EventKind(observationNumber(e)), storageOperationSettlementSurvivorInsert, 1)
			}
		}
	}
	return nil
}
