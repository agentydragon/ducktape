package codestore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"google.golang.org/protobuf/proto"
)

// ErrOutputBackpressure means the whole batch must wait for the Sampler to read output.
var ErrOutputBackpressure = errors.New("Code Mode unread output is full")

// UnreadOutputBytes is the payload size charged to the cell's unread budget.
// Text keeps its original raw byte accounting; media is charged by its serialized size.
func UnreadOutputBytes(output *codemodepb.Output) uint64 {
	return uint64(len(output.GetText()) + proto.Size(output.GetImage()) + proto.Size(output.GetAudio()) + proto.Size(output.GetGeneratedImage()))
}

// Append publishes an ordered batch. A refused batch leaves no events or
// cursor changes. Its caller retries backpressure only after a wakeup or rescan.
func (s *Store) Append(ctx context.Context, cell *Cell, events []*codemodepb.CellEvent, maxEventBytes uint64) ([]int64, error) {
	if len(events) == 0 {
		return nil, nil
	}
	rows := make([]sqlcdb.InsertCodeModeEventParams, 0, len(events))
	var outputBytes uint64
	for _, event := range events {
		var kind string
		switch payload := event.GetPayload().(type) {
		case *codemodepb.CellEvent_Output:
			kind = "output"
			outputBytes += UnreadOutputBytes(payload.Output)
		case *codemodepb.CellEvent_YieldSignal:
			kind = "yield"
		case *codemodepb.CellEvent_Call:
			kind = "call"
		default:
			return nil, errors.New("Code Mode append requires output, a yield, or a call")
		}
		row, err := encodeEvent(cell, event, kind, maxEventBytes)
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}

	seq := make([]int64, 0, len(rows))
	var unreadAtRefusal int64
	err := s.transaction(ctx, "code_mode.append", func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		var last, unread int64
		if err := cellLeases.FenceRow(ctx, tx, cell.lease, "last_event_seq", "unread_output_bytes").Scan(&last, &unread); err != nil {
			return err
		}
		limit := cell.Start.GetLimits().GetUnreadOutputBytes()
		if outputBytes > 0 && (uint64(unread) >= limit || outputBytes > limit-uint64(unread)) {
			unreadAtRefusal = unread
			return ErrOutputBackpressure
		}
		for i := range rows {
			seq = append(seq, last+int64(i)+1)
		}
		if err := insertEvents(ctx, q, rows, seq); err != nil {
			return err
		}
		return q.UpdateCodeModeEventCursor(ctx, sqlcdb.UpdateCodeModeEventCursorParams{
			SessionID: cell.SessionID, CellID: cell.ID,
			LastEventSeq: seq[len(seq)-1], UnreadOutputBytes: unread + int64(outputBytes),
		})
	})
	if err != nil {
		if errors.Is(err, ErrOutputBackpressure) {
			codemetrics.Backpressure(ctx)
			codemetrics.ObserveUnreadAtRefusal(ctx, unreadAtRefusal)
		}
		return nil, err
	}
	return seq, nil
}

func insertEvents(ctx context.Context, q *sqlcdb.Queries, rows []sqlcdb.InsertCodeModeEventParams, seq []int64) error {
	// Keep the scalar parameter for single events to avoid pq.ByteaArray's hex expansion.
	if len(rows) == 1 {
		row := rows[0]
		row.Seq = seq[0]
		return q.InsertCodeModeEvent(ctx, row)
	}
	kinds := make([]string, len(rows))
	payloads := make([][]byte, len(rows))
	for i, row := range rows {
		kinds[i] = row.Kind
		payloads[i] = row.EventProto
	}
	return q.InsertCodeModeEvents(ctx, sqlcdb.InsertCodeModeEventsParams{
		SessionID: rows[0].SessionID, CellID: rows[0].CellID, Seqs: seq, Kinds: kinds, Events: payloads,
	})
}

// Finish commits the final event and releases the lease together.
func (s *Store) Finish(ctx context.Context, cell *Cell, finished *codemodepb.Finished, maxEventBytes uint64) error {
	if finished.GetStatus() == codemodepb.Finished_STATUS_UNSPECIFIED {
		return errors.New("Code Mode finish requires a terminal status")
	}
	event := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Finished{Finished: finished}}
	row, err := encodeEvent(cell, event, "finished", maxEventBytes)
	if err != nil {
		return err
	}
	return s.transaction(ctx, "code_mode.finish", func(tx *sql.Tx) error {
		q := s.q.WithTx(tx)
		var last int64
		if err := cellLeases.FenceRow(ctx, tx, cell.lease, "last_event_seq").Scan(&last); err != nil {
			return err
		}
		row.Seq = last + 1
		if err := q.InsertCodeModeEvent(ctx, row); err != nil {
			return err
		}
		// The cell row cannot be finished while still holding a lease;
		// PostgreSQL checks that constraint at each statement.
		if err := cellLeases.Release(ctx, tx, cell.lease); err != nil {
			return err
		}
		return q.MarkCodeModeCellFinished(ctx, cell.SessionID, cell.ID, row.Seq)
	})
}

func encodeEvent(cell *Cell, event *codemodepb.CellEvent, kind string, maxBytes uint64) (sqlcdb.InsertCodeModeEventParams, error) {
	payload, err := proto.Marshal(event)
	if err != nil {
		return sqlcdb.InsertCodeModeEventParams{}, fmt.Errorf("encode Code Mode event: %w", err)
	}
	if uint64(len(payload)) > maxBytes {
		return sqlcdb.InsertCodeModeEventParams{}, errors.New("Code Mode event exceeds configured row size")
	}
	return sqlcdb.InsertCodeModeEventParams{
		SessionID: cell.SessionID, CellID: cell.ID, Kind: kind, EventProto: payload,
	}, nil
}
