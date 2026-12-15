package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type journalQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s *Store) Events(ctx context.Context, id string, after uint64, limit int) ([]*eventlogpb.EventEntry, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	if limit <= 0 || limit > settings.MaxJournalPageEntries {
		return nil, protocol.ErrInvalid
	}
	if after >= math.MaxInt32 {
		return nil, nil
	}
	var entries []*eventlogpb.EventEntry
	err := postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		bounds, err := readJournalBounds(ctx, tx, id)
		if err != nil {
			return err
		}
		if after < bounds.floor {
			return fmt.Errorf("%w: requested after %d, reclaimed through %d", historyexport.ErrJournalReclaimed, after, bounds.floor)
		}
		if after >= bounds.tail {
			return nil
		}
		last := min(after+uint64(limit), bounds.tail)
		entries, err = readJournalRange(ctx, tx, id, after+1, last)
		if err != nil {
			return err
		}
		return attachHTTPBodies(ctx, tx, id, entries)
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// The floor is inclusive. Verification and export checkpoints alone never
// change which absolute cursors must still exist locally.
type journalBounds struct{ floor, tail uint64 }

func (s *Store) journalBounds(ctx context.Context, id string) (journalBounds, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	return readJournalBounds(ctx, s.db, id)
}

func readJournalBounds(ctx context.Context, q protectionQueryer, id string) (journalBounds, error) {
	var b journalBounds
	err := q.QueryRowContext(ctx, `SELECT COALESCE(p.reclaimed_through,0), s.cursor
 FROM sampler_session s LEFT JOIN sampler_journal_protection p ON p.session_id=s.id
 WHERE s.id=$1`, id).Scan(&b.floor, &b.tail)
	if errors.Is(err, sql.ErrNoRows) {
		return b, protocol.ErrMissing
	}
	if err == nil && b.floor > b.tail {
		return b, fmt.Errorf("journal floor %d exceeds tail %d", b.floor, b.tail)
	}
	return b, err
}

type journalFrame struct {
	sequence uint64
	wire     []byte
}

func readJournalRange(ctx context.Context, q journalQueryer, sessionID string, first, last uint64) ([]*eventlogpb.EventEntry, error) {
	if tx, ok := q.(*sql.Tx); ok {
		if err := flushPendingJournalBeforeSessionRead(ctx, tx, sessionID); err != nil {
			return nil, err
		}
	}
	frames, err := journalFrames(ctx, q, sessionID, first, last)
	if err != nil {
		return nil, err
	}
	if last >= first && uint64(len(frames)) != last-first+1 {
		return nil, fmt.Errorf("missing sampler journal storage in cursors %d–%d", first, last)
	}
	var entries []*eventlogpb.EventEntry
	for _, frame := range frames {
		entry, err := decodeJournalEvent(frame.wire, frame.sequence)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func decodeJournalEvent(wire []byte, sequence uint64) (*eventlogpb.EventEntry, error) {
	entry := &eventlogpb.EventEntry{}
	if err := eventcodec.Decode(wire, entry); err != nil {
		return nil, fmt.Errorf("decode event at cursor %d: %w", sequence, err)
	}
	if entry.GetCursor() != sequence {
		return nil, fmt.Errorf("event at cursor %d contains cursor %d", sequence, entry.GetCursor())
	}
	return entry, nil
}

// Check the APB frame count against the PostgreSQL interval during replay
// and before either writer installs a new block.
func decodeAPBJournalBlock(wire []byte, first, last uint64) ([][]byte, error) {
	frames, err := eventblock.Decode(wire)
	if err != nil {
		return nil, err
	}
	if uint64(len(frames)) != last-first+1 {
		return nil, fmt.Errorf("event block %d–%d contains %d frames", first, last, len(frames))
	}
	return frames, nil
}

func decodeJournalBlock(wire []byte, first, last uint64) ([][]byte, JournalClassification, error) {
	if last < first {
		return nil, journalInvalid, fmt.Errorf("reversed block interval %d–%d", first, last)
	}
	if !eventblock.IsBlock(wire) {
		return nil, journalUnsupported, fmt.Errorf("unsupported event block encoding at cursors %d–%d", first, last)
	}
	frames, err := decodeAPBJournalBlock(wire, first, last)
	if errors.Is(err, eventblock.ErrUnsupportedVersion) {
		return nil, journalUnsupported, fmt.Errorf("event block %d–%d: %w", first, last, err)
	}
	if err != nil {
		return nil, journalInvalid, fmt.Errorf("decode event block %d–%d: %w", first, last, err)
	}
	return frames, journalCurrent, nil
}

// Replay must find any stored APB block intersecting [first, last].
// The lower bound on first_sequence keeps the lookup on the primary key.
const overlappingJournalBlocks = `session_id=$1 AND first_sequence BETWEEN $4 AND $3 AND last_sequence >= $2`

func earliestJournalBlockStart(first uint64) uint64 {
	return max(first, eventblock.MaxEntries) - eventblock.MaxEntries + 1
}

func journalFrames(ctx context.Context, q journalQueryer, sessionID string, first, last uint64) ([]journalFrame, error) {
	// One MVCC snapshot sees either a sealed block or all its former standalone rows.
	rows, err := q.QueryContext(ctx, `
		SELECT sequence,sequence,entry FROM sampler_event
		WHERE session_id=$1 AND sequence BETWEEN $2 AND $3
		UNION ALL
		SELECT first_sequence,last_sequence,payload FROM sampler_event_block
		WHERE `+overlappingJournalBlocks+`
		ORDER BY 1`, sessionID, first, last, earliestJournalBlockStart(first))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var frames []journalFrame
	var previous uint64
	for rows.Next() {
		var start, end uint64
		var wire []byte
		if err := rows.Scan(&start, &end, &wire); err != nil {
			return nil, err
		}
		if start <= previous {
			return nil, fmt.Errorf("overlapping journal storage at cursor %d", start)
		}
		previous = end
		// Replay also recovers readable singletons stored in the wrong table.
		// Maintenance uses the physical row kind before it may replace storage.
		if start == end && !eventblock.IsBlock(wire) {
			frames = append(frames, journalFrame{sequence: start, wire: wire})
			continue
		}
		block, _, err := decodeJournalBlock(wire, start, end)
		if err != nil {
			return nil, err
		}
		for cursor := max(first, start); cursor <= min(last, end); cursor++ {
			frames = append(frames, journalFrame{sequence: cursor, wire: block[cursor-start]})
		}
	}
	return frames, rows.Err()
}
