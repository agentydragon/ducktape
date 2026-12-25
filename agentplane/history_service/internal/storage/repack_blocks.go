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
	sizes       pq.Int32Array
	payload     []byte
	frames      []rawFrame
	storedBytes int64
}

func stored(row sqlcdb.FindRepackBlockRow) storedBlock {
	return storedBlock{first: uint64(row.FirstCursor), last: uint64(row.LastCursor), kind: historypb.EventKind(row.Kind), cursors: row.Cursors, sizes: row.Sizes, payload: row.Payload, storedBytes: int64(row.PgColumnSize)}
}

func scanStoredBlock(row sqlcdb.FindRepackBlockRow, err error) (storedBlock, error) {
	if err != nil {
		return storedBlock{}, err
	}
	return validateStoredBlock(stored(row))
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
			block.sizes[i] != int32(frame.size) {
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
	return sqlcdb.New(tx).InsertRawFrame(ctx, sqlcdb.InsertRawFrameParams{
		SessionID: sessionID,
		Cursor:    int64(frame.cursor),
		Kind:      int32(frame.kind),
		Payload:   frame.payload,
	})
}

// Bound payloads buffered by sqlc :many queries. Each block can hold 8 MiB.
const blockReadBatch = 4

// InventoryEventBlocks validates blocks in one repeatable-read snapshot and
// returns aggregate counts without exposing session identifiers or payloads.
func (s *Store) InventoryEventBlocks(ctx context.Context) (BlockInventory, error) {
	var inventory BlockInventory
	options := postgres.SnapshotOptions()
	tx, err := s.db.BeginTx(ctx, &options)
	if err != nil {
		return inventory, err
	}
	defer tx.Rollback()
	q := sqlcdb.New(tx)
	// First cursors are positive, so the zero key precedes even a nil UUID.
	var afterSession uuid.UUID
	var afterCursor int64
	for {
		rows, err := q.InventoryBlocks(ctx, afterSession, afterCursor, blockReadBatch)
		if err != nil {
			return inventory, err
		}
		for _, row := range rows {
			block := storedBlock{
				first: uint64(row.FirstCursor), last: uint64(row.LastCursor), kind: historypb.EventKind(row.Kind),
				cursors: row.Cursors, sizes: row.Sizes, payload: row.Payload, storedBytes: int64(row.PgColumnSize),
			}
			inventory.Blocks++
			inventory.StoredBytes += block.storedBytes
			frames, decodeErr := decodeStoredBlock(block.payload)
			valid := decodeErr == nil && validStoredBlockIndex(block, frames)
			if !valid {
				inventory.InvalidBlocks++
			}
		}

		if len(rows) < blockReadBatch {
			break
		}
		last := rows[len(rows)-1]
		afterSession, afterCursor = last.SessionID, last.FirstCursor
	}
	rawInventoryRow, err := q.RawInventory(ctx)
	inventory.OrdinaryRows = rawInventoryRow.Count
	inventory.OrdinaryStoredBytes = rawInventoryRow.Total
	if err != nil {
		return inventory, err
	}
	historyCountRow, err := q.SessionCount(ctx)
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
