package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"google.golang.org/protobuf/proto"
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
	entries, err := readJournalRange(ctx, s.db, id, after+1, min(after+uint64(limit), math.MaxInt32))
	if err != nil {
		return nil, err
	}
	if err := attachHTTPBodies(ctx, s.db, id, entries); err != nil {
		return nil, err
	}
	return entries, nil
}

var ErrJournalDataLoss = errors.New("Sampler journal data loss")

// FollowEventsPage checks Session ownership and selects a local page or its
// bound History range in one snapshot. The caller reads History after the
// transaction closes and rechecks the grant before every subsequent page.
func (s *Store) FollowEventsPage(ctx context.Context, id, ownerKey string, after uint64, limit int) ([]*eventlogpb.EventEntry, *historyexport.ProtectedJournalRange, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	if limit <= 0 || limit > settings.MaxJournalPageEntries {
		return nil, nil, protocol.ErrInvalid
	}
	var entries []*eventlogpb.EventEntry
	var history *historyexport.ProtectedJournalRange
	err := postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var owner, source string
		var tail, floor uint64
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(ss.service_spiffe_id,ss.account_uid),ss.source_id,ss.cursor,
			COALESCE(p.reclaimed_through,0)
			FROM sampler_session ss LEFT JOIN sampler_journal_protection p ON p.session_id=ss.id
			WHERE ss.id=$1`, id).Scan(&owner, &source, &tail, &floor)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		if ownerKey == "" || owner != ownerKey {
			return ErrForbidden
		}
		if floor > tail {
			return fmt.Errorf("%w: reclaimed cursor %d exceeds journal tail %d", ErrJournalDataLoss, floor, tail)
		}
		if after < floor {
			history, err = readProtectedJournalRange(ctx, tx, id, source, floor)
			return err
		}
		if after >= tail {
			return nil
		}
		through := min(tail, after+uint64(limit))
		entries, err = readJournalRange(ctx, tx, id, after+1, through)
		if err != nil {
			return err
		}
		for i, entry := range entries {
			cursor := after + uint64(i) + 1
			if entry.GetCursor() != cursor {
				return fmt.Errorf("%w: missing local entry at cursor %d", ErrJournalDataLoss, cursor)
			}
		}
		if after+uint64(len(entries)) != through {
			return fmt.Errorf("%w: missing local entry at cursor %d", ErrJournalDataLoss, after+uint64(len(entries))+1)
		}
		return attachHTTPBodies(ctx, tx, id, entries)
	})
	if err != nil {
		return nil, nil, err
	}
	return entries, history, nil
}

func readProtectedJournalRange(ctx context.Context, tx *sql.Tx, id, source string, floor uint64) (*historyexport.ProtectedJournalRange, error) {
	history := &historyexport.ProtectedJournalRange{Through: floor, Binding: &ingresspb.SamplerJournalBinding{}}
	var binding, configuration []byte
	var verified uint64
	if err := tx.QueryRowContext(ctx, `SELECT p.destination,p.store_id,p.verified_through,p.writer_service_uri,p.binding,ss.configuration
		FROM sampler_journal_protection p JOIN sampler_session ss ON ss.id=p.session_id WHERE p.session_id=$1`, id).
		Scan(&history.Destination, &history.StoreID, &verified, &history.WriterURI, &binding, &configuration); err != nil {
		return nil, err
	}
	launch := &sessionconfig.Configuration{}
	if verified < floor || proto.Unmarshal(binding, history.Binding) != nil || proto.Unmarshal(configuration, launch) != nil ||
		history.Binding.GetSessionId() != id || history.Binding.GetSourceId() != source ||
		!proto.Equal(history.Binding.GetExecutionIdentity(), launch.GetExecutionIdentity()) ||
		!proto.Equal(history.Binding.GetExecutor(), launch.GetExecutor().GetTarget()) {
		return nil, fmt.Errorf("%w: invalid History binding for reclaimed prefix through cursor %d", ErrJournalDataLoss, floor)
	}
	return history, nil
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
		return nil, fmt.Errorf("%w: decode event at cursor %d: %w", ErrJournalDataLoss, sequence, err)
	}
	if entry.GetCursor() != sequence {
		return nil, fmt.Errorf("%w: event at cursor %d contains cursor %d", ErrJournalDataLoss, sequence, entry.GetCursor())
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
			return nil, fmt.Errorf("%w: overlapping journal storage at cursor %d", ErrJournalDataLoss, start)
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
			return nil, fmt.Errorf("%w: %w", ErrJournalDataLoss, err)
		}
		for cursor := max(first, start); cursor <= min(last, end); cursor++ {
			frames = append(frames, journalFrame{sequence: cursor, wire: block[cursor-start]})
		}
	}
	return frames, rows.Err()
}
