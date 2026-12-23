package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"google.golang.org/protobuf/proto"
)

// CodeModeFrameBoundary is the BoundaryRecord name of a Code Mode host frame.
var CodeModeFrameBoundary = boundaryName(eventpb.ExecutionProgress_KIND_JAVASCRIPT.String(), "KIND_")

// CodeModeFramePruneOptions configures one operator-initiated scan of one Session.
type CodeModeFramePruneOptions struct {
	Apply       bool
	LockBudget  JournalLockBudget
	BeforeBatch func(context.Context, int64) error
	OnProgress  func(events uint64, scannedBytes, savedBytes int64)
}

// CodeModeFramePruneResult counts proposed changes on dry-run and committed changes on apply.
type CodeModeFramePruneResult struct {
	OpeningCursor, ReclaimedThrough uint64
	ScannedEvents                   uint64
	PrunedFrames                    int64
	OversizedSources                int64
	FrameBytes                      int64
	SourceBytes                     int64
	ReplacementBytes                int64
	ChangedBlocks                   int64
	ChangedOrdinaryRows             int64
}

func (result *CodeModeFramePruneResult) add(change CodeModeFramePruneResult) {
	result.PrunedFrames += change.PrunedFrames
	result.OversizedSources += change.OversizedSources
	result.FrameBytes += change.FrameBytes
	result.SourceBytes += change.SourceBytes
	result.ReplacementBytes += change.ReplacementBytes
	result.ChangedBlocks += change.ChangedBlocks
	result.ChangedOrdinaryRows += change.ChangedOrdinaryRows
}

// PruneCodeModeFrames empties the payload of every Code Mode host frame in one Session's journal.
// Each entry keeps its cursor, origin, timestamp, record ID, correlation, parent and fragment
// fields, so cursors and source links stay valid. Export resumes from the cursor History
// announces, so History never compares a pruned entry with an exported original; an entry not
// yet exported reaches History already pruned. The physical layout can change under an active
// Sampler: a disputed batch is re-read from the last finished cursor.
func (s *Store) PruneCodeModeFrames(ctx context.Context, sessionID string, options CodeModeFramePruneOptions) (CodeModeFramePruneResult, error) {
	var result CodeModeFramePruneResult
	if options.Apply && options.BeforeBatch == nil {
		return result, errors.New("applying code-mode frame pruning requires a maintenance guard")
	}
	bounds, err := s.journalBounds(ctx, sessionID)
	if err != nil {
		return result, err
	}
	result.ReclaimedThrough, result.OpeningCursor = bounds.floor, bounds.tail
	packer, err := eventblock.NewPacker(s.eventBlockProfile)
	if err != nil {
		return result, err
	}
	for next, retries := bounds.floor+1, 0; next <= bounds.tail; {
		batch, err := s.readJournalStorageAt(ctx, sessionID, next, bounds.tail)
		if err != nil {
			return result, err
		}
		change, replacement, err := prepareCodeModeFramePrune(batch, next, bounds.tail, packer)
		if err != nil {
			return result, err
		}
		if options.BeforeBatch != nil {
			if err := options.BeforeBatch(ctx, int64(len(batch.payload))); err != nil {
				return result, err
			}
		}
		if options.Apply && replacement != nil {
			err := s.replaceJournalStorage(ctx, sessionID, batch, replacement, options.LockBudget)
			if (errors.Is(err, ErrJournalBusy) || errors.Is(err, ErrJournalBatchChanged)) && retries < 3 {
				retries++
				if err := waitForJournalCompaction(ctx, 250*time.Millisecond); err != nil {
					return result, err
				}
				continue
			}
			if err != nil {
				return result, err
			}
		}
		result.add(change)
		events := min(bounds.tail, batch.last) - next + 1
		result.ScannedEvents += events
		if options.OnProgress != nil {
			options.OnProgress(events, int64(len(batch.payload)), change.SourceBytes-change.ReplacementBytes)
		}
		next, retries = batch.last+1, 0
	}
	return result, nil
}

// readJournalStorageAt reads the standalone row or block holding cursor next. A payload
// over the bounded inspection size is returned without its bytes.
func (s *Store) readJournalStorageAt(ctx context.Context, sessionID string, next, opening uint64) (repackStorage, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var row repackStorage
	var storedBytes int
	err := s.db.QueryRowContext(ctx, `
		WITH next_storage AS (
			(SELECT sequence AS first_sequence,sequence AS last_sequence,entry AS payload,FALSE AS is_block
			 FROM sampler_event WHERE session_id=$1 AND sequence BETWEEN $2 AND $3 ORDER BY sequence LIMIT 1)
			UNION ALL
			(SELECT first_sequence,last_sequence,payload,TRUE FROM sampler_event_block
			 WHERE `+overlappingJournalBlocks+` ORDER BY first_sequence LIMIT 1)
		)
		SELECT first_sequence,last_sequence,CASE WHEN octet_length(payload)<=$5 THEN payload END,is_block,
			octet_length(payload)
		FROM next_storage ORDER BY first_sequence LIMIT 1`,
		sessionID, next, opening, earliestJournalBlockStart(next), eventblock.MaxStoredBytes).
		Scan(&row.first, &row.last, &row.payload, &row.block, &storedBytes)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.first > next) {
		return row, fmt.Errorf("missing sampler journal storage at cursor %d", next)
	}
	if err == nil && storedBytes == 0 {
		return row, fmt.Errorf("empty sampler journal storage at cursor %d", next)
	}
	return row, err
}

// prepareCodeModeFramePrune returns the change and the replacement payload, or nil when the
// source holds no frame payload.
func prepareCodeModeFramePrune(batch repackStorage, next, opening uint64, packer *eventblock.Packer) (CodeModeFramePruneResult, []byte, error) {
	var change CodeModeFramePruneResult
	if batch.payload == nil {
		change.OversizedSources = 1
		return change, nil, nil
	}
	var frames [][]byte
	if batch.block {
		var err error
		if frames, _, err = decodeJournalBlock(batch.payload, batch.first, batch.last); err != nil {
			return change, nil, err
		}
	} else {
		frame, err := eventcodec.UnpackPackableEntry(batch.payload)
		if err != nil {
			return change, nil, fmt.Errorf("unpack sampler journal at cursor %d: %w", batch.first, err)
		}
		if frame == nil {
			change.OversizedSources = 1 // The decoded row exceeds the bounded inspection size.
			return change, nil, nil
		}
		frames = [][]byte{frame}
	}
	for cursor := next; cursor <= min(opening, batch.last); cursor++ {
		entry := new(eventlogpb.EventEntry)
		if err := proto.Unmarshal(frames[cursor-batch.first], entry); err != nil {
			return change, nil, fmt.Errorf("decode sampler journal at cursor %d: %w", cursor, err)
		}
		if entry.GetCursor() != cursor {
			return change, nil, fmt.Errorf("event at cursor %d contains cursor %d", cursor, entry.GetCursor())
		}
		record := entry.GetEvent().GetBoundaryRecord()
		if record.GetBoundary() != CodeModeFrameBoundary || len(record.GetPayload()) == 0 {
			continue
		}
		change.PrunedFrames++
		change.FrameBytes += int64(len(record.GetPayload()))
		record.Payload = nil
		frame, err := proto.MarshalOptions{Deterministic: true}.Marshal(entry)
		if err != nil {
			return change, nil, err
		}
		frames[cursor-batch.first] = frame
	}
	if change.PrunedFrames == 0 {
		return change, nil, nil
	}
	var replacement []byte
	var err error
	if batch.block {
		replacement, err = packer.Encode(frames)
		change.ChangedBlocks = 1
	} else {
		replacement, err = eventcodec.Encode(frames[0])
		change.ChangedOrdinaryRows = 1
	}
	if err != nil {
		return change, nil, fmt.Errorf("encode pruned sampler journal at cursor %d: %w", batch.first, err)
	}
	change.SourceBytes = int64(len(batch.payload))
	change.ReplacementBytes = int64(len(replacement))
	return change, replacement, nil
}

// replaceJournalStorage updates one row or block in place. The byte predicate detects a
// concurrently repacked block, a live seal or another maintenance run without touching neighbors.
func (s *Store) replaceJournalStorage(ctx context.Context, sessionID string, batch repackStorage, replacement []byte, budget JournalLockBudget) error {
	_, err := s.withJournalSessionLock(ctx, sessionID, budget, func(ctx context.Context, tx *sql.Tx, current uint64) error {
		if current < batch.last {
			return ErrJournalBatchChanged
		}
		var updated sql.Result
		var err error
		if batch.block {
			updated, err = tx.ExecContext(ctx, `
				UPDATE sampler_event_block SET payload=$4
				WHERE session_id=$1 AND first_sequence=$2 AND last_sequence=$3 AND payload=$5`,
				sessionID, batch.first, batch.last, replacement, batch.payload)
		} else {
			updated, err = tx.ExecContext(ctx, `
				UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2 AND entry=$4`,
				sessionID, batch.first, replacement, batch.payload)
		}
		if err != nil {
			return err
		}
		count, err := updated.RowsAffected()
		if err == nil && count != 1 {
			return ErrJournalBatchChanged
		}
		return err
	})
	return err
}
