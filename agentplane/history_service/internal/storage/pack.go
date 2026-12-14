package storage

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Include the cursor and size bigint arrays and a fixed allowance for the row,
// array headers and B-tree entries when comparing a block with ordinary rows.
func estimatedBlockBytes(payload []byte, entries int) int64 {
	return int64(len(payload) + 16*entries + 160)
}

// A nil payload denotes an ordinary row from an earlier commit. Read only
// lengths until the packer has selected a complete, bounded block.
type tailFrame struct {
	cursor       int64
	size, stored int
	payload      []byte
}

func (s *Store) writeEvents(ctx context.Context, tx *sql.Tx, id uuid.UUID, pending []pendingEvent) error {
	groups := make(map[historypb.EventKind][]tailFrame)
	for _, event := range pending {
		if event.entry == nil { // Settled by a completion in this append.
			continue
		}
		kind := historypb.EventKind(observationNumber(event.entry))
		// New frames have no pg_column_size yet. Estimate their standalone
		// cost from the wire length, excluding row overhead and TOAST savings.
		size := len(event.payload)
		frame := tailFrame{cursor: int64(event.entry.Cursor), size: size, stored: size, payload: event.payload}
		if s.options.EventPackers[kind] == nil || size > eventblock.MaxBytes-4 {
			if err := frame.insert(ctx, tx, id, kind, false); err != nil {
				return err
			}
			continue
		}
		groups[kind] = append(groups[kind], frame)
	}
	for kind, frames := range groups {
		if err := appendKind(ctx, tx, id, kind, s.options.EventPackers[kind], frames); err != nil {
			return err
		}
	}
	return nil
}

func (f tailFrame) insert(ctx context.Context, tx *sql.Tx, id uuid.UUID, kind historypb.EventKind, compactable bool) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO session_event(session_id,cursor,payload,kind,compactable) VALUES($1,$2,$3,$4,$5)`,
		id, f.cursor, f.payload, kind, compactable)
	return err
}

// appendKind runs under the Session lock. A full page of persisted rows
// always yields at least one cut. Drain such pages before mixing in new
// frames, even after a change to a smaller packing profile.
func appendKind(ctx context.Context, tx *sql.Tx, id uuid.UUID, kind historypb.EventKind, p *eventblock.Packer, fresh []tailFrame) error {
	for {
		tail, err := readTail(ctx, tx, id, kind)
		if err != nil {
			return err
		}
		more := len(tail) == eventblock.MaxEntries
		if !more {
			tail = append(tail, fresh...)
		}
		for len(tail) > 0 {
			var sizes [eventblock.MaxEntries]int
			n := min(len(tail), len(sizes))
			for i, f := range tail[:n] {
				sizes[i] = f.size
			}
			cut := p.NextSizes(sizes[:n], false)
			if cut.Decision == eventblock.NeedMore {
				for _, f := range tail {
					if f.payload != nil {
						if err := f.insert(ctx, tx, id, kind, true); err != nil {
							return err
						}
					}
				}
				break
			}
			if err := writeCut(ctx, tx, id, kind, p, tail[:cut.N], cut.Decision); err != nil {
				return err
			}
			tail = tail[cut.N:]
		}
		if !more {
			return nil
		}
	}
}

// Only the compactable suffix after the last sealed block is eligible.
func readTail(ctx context.Context, tx *sql.Tx, id uuid.UUID, kind historypb.EventKind) ([]tailFrame, error) {
	rows, err := tx.QueryContext(ctx, `SELECT cursor,octet_length(payload),pg_column_size(payload) FROM session_event
		WHERE session_id=$1 AND kind=$2 AND compactable AND cursor>COALESCE(
			(SELECT last_cursor FROM session_event_block WHERE session_id=$1 AND kind=$2 ORDER BY last_cursor DESC LIMIT 1),0)
		ORDER BY cursor LIMIT $3`, id, kind, eventblock.MaxEntries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tail []tailFrame
	for rows.Next() {
		var f tailFrame
		if err := rows.Scan(&f.cursor, &f.size, &f.stored); err != nil {
			return nil, err
		}
		tail = append(tail, f)
	}
	return tail, rows.Err()
}

func writeCut(ctx context.Context, tx *sql.Tx, id uuid.UUID, kind historypb.EventKind, p *eventblock.Packer, cut []tailFrame, decision eventblock.Decision) error {
	cursors := make([]int64, len(cut))
	sizes := make([]int, len(cut))
	var old int
	var standalone int64
	for i, f := range cut {
		cursors[i], sizes[i] = f.cursor, f.size
		standalone += int64(f.stored)
		if f.payload == nil {
			old++
		}
	}
	if decision == eventblock.Seal {
		var frames [][]byte
		if old > 0 {
			var err error
			frames, err = postgres.QueryColumn[[]byte](ctx, tx, `SELECT payload FROM session_event WHERE session_id=$1 AND cursor=ANY($2) ORDER BY cursor`, id, pq.Array(cursors[:old]))
			if err != nil {
				return err
			}
			if len(frames) != old {
				return fmt.Errorf("event tail changed during seal")
			}
		}
		for _, f := range cut[old:] {
			frames = append(frames, f.payload)
		}
		block, err := p.Encode(frames)
		if err != nil {
			return err
		}
		if estimatedBlockBytes(block, len(cut)) < standalone {
			if _, err := tx.ExecContext(ctx, `INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
				VALUES($1,$2,$3,$4,$5,$6,$7)`, id, cursors[0], cursors[len(cursors)-1], kind, pq.Array(cursors), pq.Array(sizes), block); err != nil {
				return err
			}
			if old > 0 {
				_, err = tx.ExecContext(ctx, `DELETE FROM session_event WHERE session_id=$1 AND cursor=ANY($2)`, id, pq.Array(cursors[:old]))
			}
			return err
		}
	}
	// Never revisit an uneconomical group on a later append.
	if old > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE session_event SET compactable=false WHERE session_id=$1 AND cursor=ANY($2)`, id, pq.Array(cursors[:old])); err != nil {
			return err
		}
	}
	for _, f := range cut[old:] {
		if err := f.insert(ctx, tx, id, kind, false); err != nil {
			return err
		}
	}
	return nil
}
