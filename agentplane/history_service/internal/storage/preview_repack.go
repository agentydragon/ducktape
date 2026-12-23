package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

type repackPreviewStream struct {
	tx        *sql.Tx
	sessionID uuid.UUID
	kind      historypb.EventKind
	through   uint64

	rawAfter uint64
	rawPage  []repackRawMeta
	rawIndex int

	blockAfter uint64
	block      *storedBlock
	blockIndex int
	lastBlock  uint64

	result CompactionResult
}

// previewHistorySession runs the same packer over a bounded cursor merge of ordinary rows and
// decoded blocks. It uses a read-only MVCC snapshot and never changes journal or checkpoint rows.
func (s *Store) previewHistorySession(ctx context.Context, sessionID uuid.UUID,
	kinds []historypb.EventKind, before RepackBeforeBatch,
) (CompactionResult, error) {
	var total CompactionResult
	options := postgres.SnapshotOptions()
	tx, err := s.db.BeginTx(ctx, &options)
	if err != nil {
		return total, err
	}
	defer tx.Rollback()
	previewEndRow, err := sqlcdb.New(tx).LastCursor(ctx, sessionID)
	through := uint64(previewEndRow)
	if err != nil {
		return total, err
	}
	for _, kind := range kinds {
		stream := &repackPreviewStream{tx: tx, sessionID: sessionID, kind: kind, through: through}
		result, err := s.previewRepackKind(ctx, stream, s.options.EventPackers[kind], before)
		result.SourceBlocks += stream.result.SourceBlocks
		addCompactionResult(&total, result)
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (s *Store) previewRepackKind(ctx context.Context, stream *repackPreviewStream, packer *eventblock.Packer,
	before RepackBeforeBatch,
) (CompactionResult, error) {
	result := CompactionResult{}
	var pending []repackRawFrame
	var done bool
	for {
		if len(pending) == 0 && !done {
			frame, ok, err := stream.next(ctx)
			if err != nil {
				return result, err
			}
			if !ok {
				done = true
			} else {
				pending = append(pending, frame)
			}
		}
		if len(pending) == 0 && done {
			return result, nil
		}
		sizes := make([]int, len(pending))
		totalBytes := 0
		for i, frame := range pending {
			sizes[i] = frame.meta.size
			totalBytes += frame.meta.size + 4
		}
		cut := packer.NextSizes(sizes, false)
		if cut.Decision == eventblock.NeedMore && !done && len(pending) < eventblock.MaxEntries && totalBytes < eventblock.MaxBytes {
			frame, ok, err := stream.next(ctx)
			if err != nil {
				return result, err
			}
			if ok {
				pending = append(pending, frame)
				continue
			}
			done = true
			cut = packer.NextSizes(sizes, true)
		}
		if cut.Decision == eventblock.NeedMore && done {
			cut = packer.NextSizes(sizes, true)
		}
		if cut.N < 1 {
			return result, errors.New("event block profile did not advance the dry-run stream")
		}
		frames := pending[:cut.N]
		if err := stream.materialize(ctx, frames); err != nil {
			return result, err
		}
		plan, err := buildRepackPlan(packer, frames, cut)
		if err != nil {
			return result, err
		}
		var rateBytes int64
		for _, frame := range frames {
			rateBytes += frame.meta.storedBytes
			result.UncompressedBytes += int64(frame.meta.size)
		}
		if before != nil {
			if err := before(ctx, rateBytes); err != nil {
				return result, err
			}
		}
		result.Entries += int64(len(frames))
		if plan.pack {
			result.Blocks++
			result.PackedBytes += int64(len(plan.encoded))
		} else {
			result.Skipped += int64(len(frames))
		}
		pending = pending[cut.N:]
	}
}

func (stream *repackPreviewStream) next(ctx context.Context) (repackRawFrame, bool, error) {
	for {
		if stream.rawIndex >= len(stream.rawPage) {
			if err := stream.loadRawPage(ctx); err != nil {
				return repackRawFrame{}, false, err
			}
		}
		if stream.block == nil || stream.blockIndex >= len(stream.block.frames) {
			if stream.block != nil {
				stream.lastBlock = stream.block.last
				stream.block = nil
			}
			block, found, err := stream.loadBlock(ctx)
			if err != nil {
				return repackRawFrame{}, false, err
			}
			if found {
				stream.block = &block
				stream.blockIndex = 0
				stream.blockAfter = block.first
				stream.result.SourceBlocks++
			}
		}
		rawOK := stream.rawIndex < len(stream.rawPage)
		blockOK := stream.block != nil && stream.blockIndex < len(stream.block.frames)
		for blockOK && stream.block.frames[stream.blockIndex].cursor > stream.through {
			stream.blockIndex++
			blockOK = stream.blockIndex < len(stream.block.frames)
		}
		if !rawOK && !blockOK {
			return repackRawFrame{}, false, nil
		}
		if rawOK && blockOK && stream.rawPage[stream.rawIndex].cursor == stream.block.frames[stream.blockIndex].cursor {
			return repackRawFrame{}, false, fmt.Errorf("ordinary row and block both contain cursor %d", stream.rawPage[stream.rawIndex].cursor)
		}
		if blockOK && (!rawOK || stream.block.frames[stream.blockIndex].cursor < stream.rawPage[stream.rawIndex].cursor) {
			frame := stream.block.frames[stream.blockIndex]
			stream.blockIndex++
			return repackRawFrame{meta: repackRawMeta{
				cursor: frame.cursor, size: len(frame.payload), indexSize: frame.size,
				storedBytes: int64(len(frame.payload) + 4),
			}, payload: bytes.Clone(frame.payload)}, true, nil
		}
		meta := stream.rawPage[stream.rawIndex]
		stream.rawIndex++
		stream.rawAfter = meta.cursor
		return repackRawFrame{meta: meta}, true, nil
	}
}

func (stream *repackPreviewStream) loadRawPage(ctx context.Context) error {
	stream.rawPage, stream.rawIndex = nil, 0
	rows, err := sqlcdb.New(stream.tx).RawPage(ctx, sqlcdb.RawPageParams{
		SessionID:     stream.sessionID,
		Kind:          int32(stream.kind),
		AfterCursor:   int64(stream.rawAfter),
		ThroughCursor: int64(stream.through),
		PageSize:      int32(eventblock.MaxEntries),
	})
	if err != nil {
		return err
	}

	for _, rawPageRow := range rows {
		var meta repackRawMeta
		meta.cursor = uint64(rawPageRow.Cursor)
		meta.size = int(rawPageRow.OctetLength)
		meta.storedBytes = int64(rawPageRow.PgColumnSize)
		stream.rawPage = append(stream.rawPage, meta)
	}
	return nil
}

func (stream *repackPreviewStream) loadBlock(ctx context.Context) (storedBlock, bool, error) {
	row, err := sqlcdb.New(stream.tx).PreviewBlock(ctx, sqlcdb.PreviewBlockParams{
		SessionID:     stream.sessionID,
		Kind:          int32(stream.kind),
		AfterCursor:   int64(stream.blockAfter),
		ThroughCursor: int64(stream.through),
	})
	block, err := scanStoredBlock(sqlcdb.FindRepackBlockRow(row), err)
	if errors.Is(err, sql.ErrNoRows) {
		return storedBlock{}, false, nil
	}
	if err != nil {
		return storedBlock{}, false, err
	}
	if block.first <= stream.lastBlock {
		return storedBlock{}, false, errors.New("overlapping History event block spans")
	}
	return block, true, nil
}

func (stream *repackPreviewStream) materialize(ctx context.Context, frames []repackRawFrame) error {
	want := make(map[uint64]*repackRawFrame)
	for i := range frames {
		if frames[i].payload != nil || frames[i].meta.size+4 > eventblock.MaxBytes {
			continue
		}
		want[frames[i].meta.cursor] = &frames[i]
	}
	if len(want) == 0 {
		return nil
	}
	return readRepackRows(ctx, stream.tx, stream.sessionID, stream.kind, want)
}
