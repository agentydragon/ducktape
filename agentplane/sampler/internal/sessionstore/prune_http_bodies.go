package sessionstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"google.golang.org/protobuf/proto"
)

// HTTPBodyPruneOptions configures a single operator-initiated scan.
type HTTPBodyPruneOptions struct {
	Apply          bool
	LockBudget     JournalLockBudget
	ConfirmHandoff func(context.Context, string) (uint64, error)
	BeforeBatch    func(context.Context, int64) error
	OnProgress     func(events uint64, scannedBytes, savedBytes int64)
}

type HTTPBodyPruneResult struct {
	OpeningCursor, ReclaimedThrough uint64
	Through                         uint64 // Estimated from the checkpoint in dry runs.
	ScannedEvents                   uint64
	PrunedFragments                 int64
	PendingFragments                int64
	OversizedSources                int64
	UnfitBlocks                     int64
	OriginalBodyBytes               int64
	PendingBodyBytes                int64
	SourceBytes                     int64
	ReplacementBytes                int64
	ChangedBlocks                   int64
	ChangedOrdinaryRows             int64
}

// HTTPBodyPruneWorkEstimate uses only Session cursor metadata. The scan opens each
// Session later, so active Sessions can add more work after this estimate.
func (s *Store) HTTPBodyPruneWorkEstimate(ctx context.Context) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var units uint64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(sum(s.cursor-COALESCE(p.reclaimed_through,0)),0)+count(*) FROM sampler_session s
 LEFT JOIN sampler_journal_protection p ON p.session_id=s.id`).Scan(&units)
	return units, err
}

// PruneLegacyHTTPBodies scans a fixed opening prefix. The physical layout can
// change under an active sampler. Re-read a disputed batch from the last finished
// cursor, including a block that now straddles that cursor.
func (s *Store) PruneLegacyHTTPBodies(ctx context.Context, sessionID string, options HTTPBodyPruneOptions) (HTTPBodyPruneResult, error) {
	var result HTTPBodyPruneResult
	if options.Apply && (s.httpBodyReleaseTarget == "" || options.ConfirmHandoff == nil || options.BeforeBatch == nil) {
		return result, errors.New("applying legacy HTTP body pruning requires configured release, a live handoff, and a maintenance guard")
	}
	bounds, err := s.journalBounds(ctx, sessionID)
	if err != nil {
		return result, err
	}
	opening := bounds.tail
	result.ReclaimedThrough = bounds.floor
	result.OpeningCursor = opening
	packer, err := eventblock.NewPacker(s.eventBlockProfile)
	if err != nil {
		return result, err
	}
	var handoffChecked bool
	var handoffErr error
	for next, retries := bounds.floor+1, 0; next <= opening; {
		batch, err := s.readHTTPBodyPruneSource(ctx, sessionID, next, opening)
		if err != nil {
			return result, err
		}
		frames, candidates, err := inspectHTTPBodyPruneSource(batch, next, opening)
		if err != nil {
			return result, err
		}
		if len(candidates) != 0 && !handoffChecked {
			if options.Apply {
				if err := options.BeforeBatch(ctx, 0); err != nil {
					return result, err
				}
			}
			result.Through, handoffErr = s.httpBodyPruneThrough(ctx, sessionID, options)
			result.Through = min(result.Through, opening)
			handoffChecked = true
		}
		change, replacement, err := prepareHTTPBodyPrune(batch, frames, candidates, result.Through, packer)
		if err != nil {
			return result, err
		}
		if options.BeforeBatch != nil {
			if err := options.BeforeBatch(ctx, int64(len(batch.payload))); err != nil {
				return result, err
			}
		}
		if options.Apply && replacement != nil {
			err := s.applyHTTPBodyPrune(ctx, sessionID, batch, replacement, result.Through, options.LockBudget)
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
		result.addChange(change)
		events := min(opening, batch.last) - next + 1
		result.ScannedEvents += events
		if options.OnProgress != nil {
			options.OnProgress(events, int64(len(batch.payload)), change.SourceBytes-change.ReplacementBytes)
		}
		next, retries = batch.last+1, 0
	}
	return result, handoffErr
}

func (result *HTTPBodyPruneResult) addChange(change HTTPBodyPruneResult) {
	result.PrunedFragments += change.PrunedFragments
	result.PendingFragments += change.PendingFragments
	result.OversizedSources += change.OversizedSources
	result.UnfitBlocks += change.UnfitBlocks
	result.OriginalBodyBytes += change.OriginalBodyBytes
	result.PendingBodyBytes += change.PendingBodyBytes
	result.SourceBytes += change.SourceBytes
	result.ReplacementBytes += change.ReplacementBytes
	result.ChangedBlocks += change.ChangedBlocks
	result.ChangedOrdinaryRows += change.ChangedOrdinaryRows
}

func (s *Store) httpBodyPruneThrough(ctx context.Context, sessionID string, options HTTPBodyPruneOptions) (uint64, error) {
	if options.Apply {
		through, err := options.ConfirmHandoff(ctx, sessionID)
		if err != nil {
			return 0, fmt.Errorf("confirm durable History handoff: %w", err)
		}
		return through, nil
	}
	if s.httpBodyReleaseTarget == "" {
		return 0, nil
	}
	checkpoint, err := s.Checkpoint(ctx, sessionID, s.httpBodyReleaseTarget)
	if checkpoint == nil {
		return 0, err
	}
	return *checkpoint, err
}

func (s *Store) readHTTPBodyPruneSource(ctx context.Context, sessionID string, next, opening uint64) (repackStorage, error) {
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

func inspectHTTPBodyPruneSource(batch repackStorage, next, opening uint64) ([][]byte, []*eventlogpb.EventEntry, error) {
	if batch.payload == nil {
		return nil, nil, nil // Stored payload exceeds the bounded inspection size.
	}
	var frames [][]byte
	if batch.block {
		var err error
		frames, _, err = decodeJournalBlock(batch.payload, batch.first, batch.last)
		if err != nil {
			return nil, nil, err
		}
	} else {
		frame, err := eventcodec.UnpackPackableEntry(batch.payload)
		if err != nil {
			return nil, nil, fmt.Errorf("unpack sampler journal at cursor %d: %w", batch.first, err)
		}
		if frame == nil {
			return nil, nil, nil // Decoded ordinary row exceeds the bounded inspection size.
		}
		frames = [][]byte{frame}
	}
	var candidates []*eventlogpb.EventEntry
	for cursor := next; cursor <= min(opening, batch.last); cursor++ {
		entry := new(eventlogpb.EventEntry)
		if err := proto.Unmarshal(frames[cursor-batch.first], entry); err != nil {
			return nil, nil, fmt.Errorf("decode sampler journal at cursor %d: %w", cursor, err)
		}
		if entry.GetCursor() != cursor {
			return nil, nil, fmt.Errorf("event at cursor %d contains cursor %d", cursor, entry.GetCursor())
		}
		if isLegacyInlineProviderHTTPBody(entry) {
			candidates = append(candidates, entry)
		}
	}
	return frames, candidates, nil
}

func isLegacyInlineProviderHTTPBody(entry *eventlogpb.EventEntry) bool {
	record := entry.GetEvent().GetBoundaryRecord()
	return record.GetBoundary() == "provider_wire" && record.GetDirection() == "received" &&
		len(record.GetPayload()) != 0 && len(record.GetHttpBodySha256()) == 0
}

func prepareHTTPBodyPrune(batch repackStorage, frames [][]byte, candidates []*eventlogpb.EventEntry, through uint64, packer *eventblock.Packer) (HTTPBodyPruneResult, []byte, error) {
	var change HTTPBodyPruneResult
	if frames == nil {
		change.OversizedSources = 1
		return change, nil, nil
	}
	for _, entry := range candidates {
		record := entry.GetEvent().GetBoundaryRecord()
		if entry.GetCursor() > through {
			change.PendingFragments++
			change.PendingBodyBytes += int64(len(record.GetPayload()))
			continue
		}
		change.PrunedFragments++
		change.OriginalBodyBytes += int64(len(record.GetPayload()))
		digest := sha256.Sum256(record.GetPayload())
		record.Payload, record.HttpBodySha256 = nil, digest[:]
		frame, err := proto.MarshalOptions{Deterministic: true}.Marshal(entry)
		if err != nil {
			return change, nil, err
		}
		frames[entry.GetCursor()-batch.first] = frame
	}
	if change.PrunedFragments == 0 {
		return change, nil, nil
	}
	var replacement []byte
	var err error
	if batch.block {
		var framedBytes int
		for _, frame := range frames {
			framedBytes += len(frame) + 4
		}
		if framedBytes > eventblock.MaxBytes {
			// A digest can be larger than a tiny body. Keep this exact block if
			// the replacement would exceed the bounded APB format.
			return HTTPBodyPruneResult{
				UnfitBlocks:      1,
				PendingFragments: change.PendingFragments + change.PrunedFragments,
				PendingBodyBytes: change.PendingBodyBytes + change.OriginalBodyBytes,
			}, nil, nil
		}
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

func (s *Store) applyHTTPBodyPrune(ctx context.Context, sessionID string, batch repackStorage, replacement []byte, through uint64, budget JournalLockBudget) error {
	_, err := s.withJournalSessionLock(ctx, sessionID, budget, func(ctx context.Context, tx *sql.Tx, current uint64) error {
		if current < max(batch.last, through) {
			return ErrJournalBatchChanged
		}
		// Update the original row in place. The byte predicate detects a concurrently
		// repacked block, a live seal, or another maintenance run without touching neighbors.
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
