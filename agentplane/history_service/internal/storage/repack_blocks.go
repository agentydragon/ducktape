package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

type rawFrame struct {
	cursor  uint64
	kind    historypb.EventKind
	size    int
	payload []byte
}

type storedBlock struct {
	first, last uint64
	kind        historypb.EventKind
	cursors     pq.Int64Array
	sizes       pq.Int64Array
	payload     []byte
	frames      []rawFrame
	storedBytes int64
}

func blockSizes(sizes []int32) pq.Int64Array {
	out := make(pq.Int64Array, len(sizes))
	for i, size := range sizes {
		out[i] = int64(size)
	}
	return out
}

func stored(row sqlcdb.InventoryBlocksRow) storedBlock {
	return storedBlock{first: uint64(row.FirstCursor), last: uint64(row.LastCursor), kind: historypb.EventKind(row.Kind), cursors: row.Cursors, sizes: blockSizes(row.Sizes), payload: row.Payload, storedBytes: int64(row.PgColumnSize)}
}

func scanStoredBlock(row sqlcdb.FindRepackBlockRow, err error) (storedBlock, error) {
	if err != nil {
		return storedBlock{}, err
	}
	return validateStoredBlock(stored(sqlcdb.InventoryBlocksRow(row)))
}

func validateStoredBlock(block storedBlock) (storedBlock, error) {
	frames, err := decodeStoredBlock(block.payload)
	if err != nil {
		return storedBlock{}, err
	}
	if !validStoredBlockIndex(block, frames) {
		return storedBlock{}, errors.New("event block cursor index disagrees with payload")
	}
	block.frames = frames
	return block, nil
}

func validStoredBlockIndex(block storedBlock, frames []rawFrame) bool {
	if block.first == 0 || block.last < block.first || block.kind == 0 ||
		len(historypb.EventKind_name[int32(block.kind)]) == 0 ||
		len(block.cursors) != len(frames) || len(block.sizes) != len(frames) ||
		len(frames) == 0 || block.first != frames[0].cursor || block.last != frames[len(frames)-1].cursor {
		return false
	}
	for i, frame := range frames {
		if frame.cursor != uint64(block.cursors[i]) || frame.kind != block.kind ||
			block.sizes[i] != int64(frame.size) {
			return false
		}
	}
	return true
}

func decodeStoredBlock(payload []byte) ([]rawFrame, error) {
	entries, wire, err := decodeBlock(payload)
	if err != nil {
		return nil, err
	}
	return storedBlockFrames(entries, wire), nil
}

func storedBlockFrames(entries []*eventlogpb.EventEntry, wire [][]byte) []rawFrame {
	frames := make([]rawFrame, len(entries))
	for i, entry := range entries {
		frames[i] = rawFrame{cursor: entry.Cursor, kind: historypb.EventKind(observationNumber(entry)), size: proto.Size(entry), payload: wire[i]}
	}
	return frames
}

func insertRawFrame(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, frame rawFrame) error {
	err := sqlcdb.New(tx).InsertRawFrame(ctx, sqlcdb.InsertRawFrameParams{
		SessionID: sessionID,
		Cursor:    int64(int64(frame.cursor)),
		Kind:      int32(frame.kind),
		Payload:   frame.payload,
	})
	return err
}

// InventoryEventBlocks validates each block and returns aggregate counts without
// exposing session identifiers or payloads. One repeatable-read snapshot lets a
// reproducible inventory snapshot while writers continue.
func (s *Store) InventoryEventBlocks(ctx context.Context) (BlockInventory, error) {
	var inventory BlockInventory
	options := postgres.SnapshotOptions()
	tx, err := s.db.BeginTx(ctx, &options)
	if err != nil {
		return inventory, err
	}
	defer tx.Rollback()
	rows, err := sqlcdb.New(tx).InventoryBlocks(ctx)
	if err != nil {
		return inventory, err
	}
	for _, inventoryBlocksRow := range rows {
		block := stored(sqlcdb.InventoryBlocksRow(inventoryBlocksRow))
		inventory.Blocks++
		inventory.StoredBytes += block.storedBytes
		frames, decodeErr := decodeStoredBlock(block.payload)
		valid := decodeErr == nil && validStoredBlockIndex(block, frames)
		if !valid {
			inventory.InvalidBlocks++
		}
	}

	rawInventoryRow, err := sqlcdb.New(tx).RawInventory(ctx)
	inventory.OrdinaryRows = rawInventoryRow.Count
	inventory.OrdinaryStoredBytes = rawInventoryRow.Total
	if err != nil {
		return inventory, err
	}
	historyCountRow, err := sqlcdb.New(tx).HistoryCount(ctx)
	inventory.Sessions = historyCountRow
	if err != nil {
		return inventory, err
	}
	return inventory, tx.Commit()
}

type BlockInventory struct {
	Sessions            int64 `json:"sessions"`
	OrdinaryRows        int64 `json:"ordinary_rows"`
	OrdinaryStoredBytes int64 `json:"ordinary_stored_bytes"`
	Blocks              int64 `json:"blocks"`
	InvalidBlocks       int64 `json:"invalid_blocks"`
	StoredBytes         int64 `json:"block_stored_bytes"`
}

func storedSizes[T ~int64 | ~int](sizes []T) []int32 {
	out := make([]int32, len(sizes))
	for i, size := range sizes {
		out[i] = int32(size)
	}
	return out
}
