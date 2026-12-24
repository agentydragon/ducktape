package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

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
		return err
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

func readJournalBounds(ctx context.Context, db sqlcdb.DBTX, id string) (journalBounds, error) {
	row, err := sqlcdb.New(db).JournalBounds(ctx, id)
	b := journalBounds{floor: uint64(row.Floor), tail: uint64(row.Cursor)}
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

func readJournalRange(ctx context.Context, q sqlcdb.DBTX, sessionID string, first, last uint64) ([]*eventlogpb.EventEntry, error) {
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

func earliestJournalBlockStart(first uint64) uint64 {
	return max(first, eventblock.MaxEntries) - eventblock.MaxEntries + 1
}

func journalFrames(ctx context.Context, db sqlcdb.DBTX, sessionID string, first, last uint64) ([]journalFrame, error) {
	// One MVCC snapshot sees either a sealed block or all its former standalone rows.
	rows, err := sqlcdb.New(db).JournalFrames(ctx, journalRange(sessionID, first, last))
	if err != nil {
		return nil, err
	}
	var frames []journalFrame
	var previous uint64
	for _, row := range rows {
		start, end, wire, blockRow := uint64(row.FirstSequence), uint64(row.LastSequence), row.Payload, row.IsBlock
		if start <= previous {
			return nil, fmt.Errorf("overlapping journal storage at cursor %d", start)
		}
		previous = end
		// A one-entry block still requires an APB envelope.
		if !blockRow {
			if blockPayloadInEventRow(wire) {
				return nil, fmt.Errorf("block payload in standalone event at cursor %d", start)
			}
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
	return frames, nil
}

// journalRange selects storage intersecting [first, last]. The lower bound on a block's first sequence keeps
// the lookup on the primary key.
func journalRange(sessionID string, first, last uint64) sqlcdb.JournalFramesParams {
	return sqlcdb.JournalFramesParams{
		SessionID: sessionID, First: int64(first), Last: int64(last), Earliest: int64(earliestJournalBlockStart(first)),
	}
}
