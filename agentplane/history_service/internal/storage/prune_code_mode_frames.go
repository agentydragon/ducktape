package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

const (
	// codeModeFrameBoundary names the Sampler's Code Mode host frames: its `javascript`
	// ExecutionProgress kind journaled as a boundary record.
	codeModeFrameBoundary     = "javascript"
	codeModeFrameKind         = historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD
	codeModeFrameOrdinaryPage = 64
)

// CodeModeFramePruneResult counts proposed changes on dry-run and committed changes on apply.
// Dry-run's after size is the encoded bytea size before TOAST; apply reports PostgreSQL column
// sizes of the new tuples, excluding table and index overhead and dead tuples.
type CodeModeFramePruneResult struct {
	OrdinaryRows            int64 `json:"ordinary_rows"`
	Blocks                  int64 `json:"blocks"`
	Frames                  int64 `json:"frames"`
	FrameBytes              int64 `json:"frame_bytes"`
	BeforeStoredBytes       int64 `json:"before_stored_payload_bytes"`
	AfterStoredBytes        int64 `json:"after_stored_payload_bytes"`
	ScannedBytes            int64 `json:"scanned_payload_bytes"`
	SkippedMalformedEntries int64 `json:"skipped_malformed_entries"`
	SkippedMalformedBlocks  int64 `json:"skipped_malformed_blocks"`
	SkippedOversizedRows    int64 `json:"skipped_oversized_rows"`
	SkippedChangedFrames    int64 `json:"skipped_changed_frames"`
	SkippedBusyFrames       int64 `json:"skipped_busy_frames"`
}

type codeModeFramePruneRun struct {
	store                     *Store
	packer                    *eventblock.Packer
	apply                     bool
	before                    func(context.Context, int64) error
	result                    CodeModeFramePruneResult
	firstSkipped, lastSkipped uint64
}

type codeModeFramePruneBatch struct {
	first, last             uint64
	rows, blocks, frames    int64
	frameBytes              int64
	beforeBytes, afterBytes int64
}

// PruneCodeModeFrames empties the payload of every Code Mode host frame in one Session through
// its current cursor. Each entry keeps its cursor, origin, timestamp, record ID, correlation,
// parent, fragment and unknown fields, so source links stay valid. before paces every batch
// outside the Session writer transaction. Run it after the Sampler's own pass: an entry exported
// later then arrives already pruned, and the Sampler resumes export from the cursor History
// announces, so it never resends an entry this pass changed.
func (s *Store) PruneCodeModeFrames(ctx context.Context, sessionID uuid.UUID, apply bool, before func(context.Context, int64) error) (CodeModeFramePruneResult, error) {
	if before == nil {
		return CodeModeFramePruneResult{}, errors.New("code-mode frame pruning requires a batch guard")
	}
	run := codeModeFramePruneRun{store: s, packer: s.options.EventPackers[codeModeFrameKind], apply: apply, before: before}
	if run.packer == nil {
		return run.result, errors.New("code-mode frame pruning requires the boundary record block packer")
	}
	var through uint64
	pruneEndRow, err := sqlcdb.New(s.db).PruneEnd(ctx, sessionID)
	through = uint64(pruneEndRow)
	if errors.Is(err, sql.ErrNoRows) {
		return run.result, fmt.Errorf("%w: %s", ErrNotFound, sessionID)
	}
	if err != nil {
		return run.result, err
	}
	// Scan rows before blocks so a row sealed by ingress during this pass is still found in
	// its block. The opening cursor keeps the scan from chasing a growing journal.
	for _, pass := range []struct {
		label string
		batch func(context.Context, uuid.UUID, uint64, uint64) (uint64, error)
	}{
		{"ordinary rows", run.ordinaryBatch},
		{"block", run.blockBatch},
	} {
		for after := uint64(0); after < through; {
			next, err := pass.batch(ctx, sessionID, after, through)
			if err != nil {
				return run.result, fmt.Errorf("prune History Code Mode frame %s for %s after cursor %d: %w", pass.label, sessionID, after, err)
			}
			if next == 0 {
				next = through // The index probe exhausted this pass.
			}
			after = next
		}
	}
	if run.firstSkipped != 0 {
		slog.WarnContext(ctx, "History Code Mode frame skips require review", "session_id", sessionID, "apply", apply,
			"first_skipped_cursor", run.firstSkipped, "last_skipped_cursor", run.lastSkipped)
	}
	return run.result, nil
}

func (r *codeModeFramePruneRun) noteSkip(first, last uint64) {
	if r.firstSkipped == 0 || first < r.firstSkipped {
		r.firstSkipped = first
	}
	r.lastSkipped = max(r.lastSkipped, last)
}

// replacement returns the entry's wire with an empty frame payload, or nil for any other entry.
func (r *codeModeFramePruneRun) replacement(entry *eventlogpb.EventEntry) (wire []byte, removed int) {
	record := entry.GetEvent().GetBoundaryRecord()
	if record.GetBoundary() != codeModeFrameBoundary || len(record.GetPayload()) == 0 {
		return nil, 0
	}
	removed = len(record.GetPayload())
	record.Payload = nil
	wire, err := marshal(entry)
	if err != nil {
		r.result.SkippedMalformedEntries++
		r.noteSkip(entry.Cursor, entry.Cursor)
		return nil, 0
	}
	return wire, removed
}

// applyBatch checks the guard before each transaction attempt. Preparing candidates and waiting
// on the guard hold neither a database snapshot nor the Session append lock.
func (r *codeModeFramePruneRun) applyBatch(ctx context.Context, sessionID uuid.UUID, sourceBytes int64, batch codeModeFramePruneBatch, update func(context.Context, *sql.Tx) (int64, error)) error {
	r.result.ScannedBytes += sourceBytes
	if !r.apply || batch.frames == 0 {
		if err := r.before(ctx, sourceBytes); err != nil {
			return err
		}
	} else {
		run := func() error {
			if err := r.before(ctx, sourceBytes); err != nil {
				return err
			}
			return r.store.runLockedHistoryBatch(ctx, sessionID, "prune_code_mode_frames", func(fields ...any) {
				slog.DebugContext(ctx, "History Code Mode frame batch transaction", fields...)
			}, func(txCtx context.Context, tx *sql.Tx, row *historyRow) error {
				if row.lastCursor < batch.last {
					return errStaleRepackCandidate
				}
				var err error
				batch.afterBytes, err = update(txCtx, tx)
				return err
			})
		}
		err := r.store.retryRepackBatch(ctx, sessionID, "prune_code_mode_frames", run)
		switch {
		case errors.Is(err, errStaleRepackCandidate), errors.Is(err, ErrNotFound):
			r.result.SkippedChangedFrames += batch.frames
			r.noteSkip(batch.first, batch.last)
			return nil
		case errors.Is(err, ErrCompactionSessionBusy), errors.Is(err, ErrCompactionBatchBudget):
			r.result.SkippedBusyFrames += batch.frames
			r.noteSkip(batch.first, batch.last)
			return nil
		case err != nil:
			return err
		}
	}
	r.result.OrdinaryRows += batch.rows
	r.result.Blocks += batch.blocks
	r.result.Frames += batch.frames
	r.result.FrameBytes += batch.frameBytes
	r.result.BeforeStoredBytes += batch.beforeBytes
	r.result.AfterStoredBytes += batch.afterBytes
	return nil
}

func (r *codeModeFramePruneRun) ordinaryBatch(ctx context.Context, sessionID uuid.UUID, after, through uint64) (uint64, error) {
	// The kind/cursor index limits the length probe to a small page. Read at most one block's
	// worth of ordinary payload from that page. An over-limit row advances the keyset alone.
	rows, err := sqlcdb.New(r.store.db).PruneCandidates(ctx, sqlcdb.PruneCandidatesParams{
		SessionID: sessionID,
		Kind:      int32(codeModeFrameKind),
		Cursor:    int64(after),
		Cursor_2:  int64(through),
		Limit:     int32(codeModeFrameOrdinaryPage),
		Column6:   int64(eventblock.MaxBytes),
	})
	if err != nil {
		return 0, err
	}
	var next uint64
	var sourceBytes int64
	var batch codeModeFramePruneBatch
	var cursors []int64
	var originals, replacements [][]byte
	var compactable []bool
	for _, pruneCandidatesRow := range rows {
		var cursor uint64
		var canPack, oversized bool
		var payload []byte
		var storedBytes int64
		cursor = uint64(pruneCandidatesRow.Cursor)
		canPack = pruneCandidatesRow.Compactable
		oversized = pruneCandidatesRow.Column3
		payload = pruneCandidatesRow.Payload
		storedBytes = int64(pruneCandidatesRow.PgColumnSize)
		next = cursor
		sourceBytes += storedBytes
		if oversized {
			r.result.SkippedOversizedRows++
			r.noteSkip(cursor, cursor)
			continue
		}
		entry, err := unmarshalRawEntry(payload)
		if err != nil || entry.Cursor != cursor || observationNumber(entry) != int32(codeModeFrameKind) {
			r.result.SkippedMalformedEntries++
			r.noteSkip(cursor, cursor)
			continue
		}
		wire, removed := r.replacement(entry)
		if wire == nil {
			continue
		}
		if batch.first == 0 {
			batch.first = cursor
		}
		batch.last = cursor
		cursors = append(cursors, int64(cursor))
		originals = append(originals, payload)
		replacements = append(replacements, wire)
		compactable = append(compactable, canPack)
		batch.rows++
		batch.frames++
		batch.frameBytes += int64(removed)
		batch.beforeBytes += storedBytes
		batch.afterBytes += int64(len(wire) + 4)
	}

	if next == 0 {
		return 0, nil
	}
	err = r.applyBatch(ctx, sessionID, sourceBytes, batch, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		result, err := sqlcdb.New(tx).ReplaceFrames(ctx, sqlcdb.ReplaceFramesParams{
			SessionID: sessionID,
			Kind:      int32(codeModeFrameKind),
			Column3:   cursors,
			Column4:   originals,
			Column5:   replacements,
			Column6:   compactable,
		})
		if err := expectCodeModeFrameUpdates(result, err, batch.rows); err != nil {
			return 0, err
		}
		var stored int64
		prunedSizeRow, err := sqlcdb.New(tx).PrunedSize(ctx, sqlcdb.PrunedSizeParams{
			SessionID: sessionID,
			Column2:   cursors,
		})
		stored = prunedSizeRow
		return stored, err
	})
	return next, err
}

func (r *codeModeFramePruneRun) blockBatch(ctx context.Context, sessionID uuid.UUID, after, through uint64) (uint64, error) {
	var source storedBlock

	pruneBlockRow, err := sqlcdb.New(r.store.db).PruneBlock(ctx, sqlcdb.PruneBlockParams{
		SessionID:     sessionID,
		Kind:          int32(codeModeFrameKind),
		FirstCursor:   int64(after),
		FirstCursor_2: int64(through),
		Column5:       eventblock.MaxStoredBytes,
	})
	source.first = uint64(pruneBlockRow.FirstCursor)
	source.last = uint64(pruneBlockRow.LastCursor)
	source.kind = historypb.EventKind(pruneBlockRow.Kind)
	source.cursors = pruneBlockRow.Cursors
	source.sizes = blockSizes(pruneBlockRow.Sizes)
	source.payload = pruneBlockRow.Payload
	source.storedBytes = int64(pruneBlockRow.PgColumnSize)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	sourceBytes := int64(len(source.payload))
	entries, frames, err := decodeBlock(source.payload)
	if err != nil ||
		!validStoredBlockIndex(source, storedBlockFrames(entries, frames)) {
		r.result.SkippedMalformedBlocks++
		r.noteSkip(source.first, source.last)
		return source.first, r.applyBatch(ctx, sessionID, sourceBytes, codeModeFramePruneBatch{}, nil)
	}
	var batch codeModeFramePruneBatch
	sizes := slices.Clone(source.sizes)
	for index, entry := range entries {
		if entry.Cursor > through {
			break
		}
		if wire, removed := r.replacement(entry); wire != nil {
			batch.frames++
			batch.frameBytes += int64(removed)
			if batch.first == 0 {
				batch.first = entry.Cursor
			}
			batch.last = entry.Cursor
			frames[index], sizes[index] = wire, int64(len(wire))
		}
	}
	if batch.frames == 0 {
		return source.first, r.applyBatch(ctx, sessionID, sourceBytes, batch, nil)
	}
	payload, err := r.packer.Encode(frames)
	if err != nil {
		return 0, err
	}
	batch.blocks = 1
	batch.beforeBytes = source.storedBytes
	batch.afterBytes = int64(len(payload) + 4)
	err = r.applyBatch(ctx, sessionID, sourceBytes, batch, func(ctx context.Context, tx *sql.Tx) (int64, error) {
		result, err := sqlcdb.New(tx).ReplaceBlock(ctx, sqlcdb.ReplaceBlockParams{
			SessionID:   sessionID,
			FirstCursor: int64(source.first),
			LastCursor:  int64(source.last),
			Kind:        int32(source.kind),
			Cursors:     source.cursors,
			Sizes:       storedSizes(source.sizes),
			Payload:     source.payload,
			Sizes_2:     storedSizes(sizes),
			Payload_2:   payload,
		})
		if err := expectCodeModeFrameUpdates(result, err, 1); err != nil {
			return 0, err
		}
		var stored int64
		blockBytesRow, err := sqlcdb.New(tx).BlockBytes(ctx, sqlcdb.BlockBytesParams{
			SessionID:   sessionID,
			FirstCursor: int64(source.first),
		})
		stored = int64(blockBytesRow)
		return stored, err
	})
	return source.first, err
}

func expectCodeModeFrameUpdates(result int64, err error, count int64) error {
	if err != nil {
		return err
	}
	updated := result
	if err == nil && updated != count {
		return errStaleRepackCandidate
	}
	return err
}
