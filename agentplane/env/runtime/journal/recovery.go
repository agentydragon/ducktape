package journal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"go.uber.org/zap"
)

const harnessFailureBackfillPageSize = 1024

// Wire field numbers in Event.observation. The test checks them against the
// generated descriptors; protobuf's Go generator does not expose constants.
const (
	harnessStartedKind      = 4
	harnessExitedKind       = 5
	harnessLaunchFailedKind = 29
)

// LatestHarnessFailureCursor recovers attachment failure evidence independently
// from the one-shot launch/setup prefix. Stop at the latest start or failure;
// setup failures belong to SetupState, not the harness attachment.
func (j *Journal) LatestHarnessFailureCursor(ctx context.Context) (*uint64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var through int64
	var failure, validThrough sql.NullInt64
	if err := j.conn.QueryRowContext(ctx, "SELECT through_cursor, harness_failure_cursor, harness_failure_through_cursor FROM checkpoint WHERE id = 1").Scan(&through, &failure, &validThrough); err != nil {
		return nil, err
	}
	if through < 0 || uint64(through) != j.state.ThroughCursor {
		return nil, ErrChangedOutside
	}
	if validThrough.Valid && validThrough.Int64 == through {
		if !failure.Valid {
			return nil, nil
		}
		if failure.Int64 <= 0 || failure.Int64 > through {
			return nil, errors.New("invalid harness failure checkpoint cursor")
		}
		cursor := uint64(failure.Int64)
		return &cursor, nil
	}

	// Old journals are scanned in bounded pages. Persist the next cursor after
	// every page so a cancelled startup resumes instead of rescanning the tail.
	next := through
	var savedThrough, savedNext int64
	err := j.conn.QueryRowContext(ctx, "SELECT through_cursor, next_cursor FROM harness_failure_backfill WHERE id = 1").Scan(&savedThrough, &savedNext)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && savedThrough == through && savedNext >= 0 && savedNext <= through {
		next = savedNext
	}
	j.logger.Info("backfilling harness failure checkpoint", zap.Int64("through_cursor", through), zap.Int64("next_cursor", next))
	pages := 0
	for {
		rows, err := j.conn.QueryContext(ctx, "SELECT cursor, kind, timestamp_seconds, timestamp_nanos, metadata, details FROM event_entry INDEXED BY event_entry_kind_cursor WHERE kind IN (?, ?, ?) AND cursor <= ? ORDER BY cursor DESC LIMIT ?", harnessStartedKind, harnessExitedKind, harnessLaunchFailedKind, next, harnessFailureBackfillPageSize)
		if err != nil {
			return nil, err
		}
		var count int
		var result *uint64
		found := false
		for rows.Next() {
			var cursor int64
			var kind, seconds, nanos int64
			var metadata, details []byte
			if err := rows.Scan(&cursor, &kind, &seconds, &nanos, &metadata, &details); err != nil {
				rows.Close()
				return nil, err
			}
			if cursor <= 0 {
				rows.Close()
				return nil, errors.New("invalid journal cursor during harness failure backfill")
			}
			entry, err := decodeStoredEvent(kind, seconds, nanos, metadata, details, j.sourceID, uint64(cursor))
			if err != nil {
				rows.Close()
				return nil, err
			}
			count++
			next = cursor - 1
			event := entry.GetEvent()
			if event.GetHarnessStarted() != nil {
				found = true
				break
			}
			if event.GetHarnessLaunchFailed() != nil || event.GetHarnessExited() != nil && !event.GetHarnessExited().StoppedByRunner {
				value := uint64(cursor)
				result, found = &value, true
				break
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if found || count == 0 || next == 0 {
			updated, err := j.conn.ExecContext(ctx, "UPDATE checkpoint SET harness_failure_cursor = ?, harness_failure_through_cursor = ? WHERE id = 1 AND through_cursor = ?", result, through, through)
			if err != nil {
				return nil, err
			}
			if n, err := updated.RowsAffected(); err != nil || n != 1 {
				return nil, errors.Join(ErrChangedOutside, err)
			}
			j.logger.Info("harness failure checkpoint backfilled", zap.Int64("through_cursor", through))
			return result, nil
		}
		updated, err := j.conn.ExecContext(ctx, `INSERT INTO harness_failure_backfill (id, through_cursor, next_cursor)
			SELECT 1, ?, ? FROM checkpoint WHERE id = 1 AND through_cursor = ?
			ON CONFLICT(id) DO UPDATE SET through_cursor = excluded.through_cursor, next_cursor = excluded.next_cursor`, through, next, through)
		if err != nil {
			return nil, err
		}
		if n, err := updated.RowsAffected(); err != nil || n != 1 {
			return nil, errors.Join(ErrChangedOutside, err)
		}
		pages++
		if pages%16 == 0 {
			j.logger.Info("harness failure checkpoint backfill progress", zap.Int64("through_cursor", through), zap.Int64("next_cursor", next))
		}
	}
}

// ObservedItems reconstructs durable item evidence for a turn. Earlier events are replayed
// only for items that appear in the selected turn, which includes tools that finish later.
func (j *Journal) ObservedItems(ctx context.Context, turnID string) (map[string]harness.ObservedItem, error) {
	turnEntries, err := j.turnEvents(ctx, turnID, false)
	if err != nil {
		return nil, err
	}
	itemIDs := map[string]struct{}{}
	for _, entry := range turnEntries {
		if itemID := eventItemID(entry.GetEvent()); itemID != "" {
			itemIDs[itemID] = struct{}{}
		}
	}
	items := make(map[string]harness.ObservedItem, len(itemIDs))
	entries, err := j.turnEvents(ctx, turnID, true)
	if err != nil {
		return nil, err
	}
	ownerTurn := ""
	for _, entry := range entries {
		event := entry.GetEvent()
		if started := event.GetTurnStarted(); started != nil {
			ownerTurn = started.GetTurnId()
		}
		itemID := eventItemID(event)
		if _, belongs := itemIDs[itemID]; !belongs {
			continue
		}
		if event.GetItemStarted() == nil {
			if _, started := items[itemID]; !started {
				return nil, fmt.Errorf("cannot recover turn %q: item %q at cursor %d has no preceding start", turnID, itemID, entry.GetCursor())
			}
		}
		switch {
		case event.GetItemStarted() != nil:
			started := event.GetItemStarted()
			items[started.GetItemId()] = harness.ObservedItem{
				TurnID: ownerTurn, ItemID: started.GetItemId(), Kind: started.GetKind(), ToolName: started.GetToolName(), FirstCursor: entry.GetCursor(),
			}
		case event.GetTextDelta() != nil:
			delta := event.GetTextDelta()
			item := items[delta.GetItemId()]
			item.Text += delta.GetText()
			items[item.ItemID] = item
		case event.GetToolArgumentsDelta() != nil:
			delta := event.GetToolArgumentsDelta()
			item := items[delta.GetItemId()]
			item.Arguments += delta.GetPartialJson()
			items[item.ItemID] = item
		case event.GetToolArguments() != nil:
			arguments := event.GetToolArguments()
			item := items[arguments.GetItemId()]
			item.Arguments = arguments.GetArgumentsJson()
			items[item.ItemID] = item
		case event.GetToolOutputDelta() != nil:
			delta := event.GetToolOutputDelta()
			item := items[delta.GetItemId()]
			item.Output += delta.GetText()
			items[item.ItemID] = item
		case event.GetItemCompleted() != nil:
			completed := event.GetItemCompleted()
			item := items[completed.GetItemId()]
			item.Completed = true
			outcome := completed.ProtoReflect().WhichOneof(completed.ProtoReflect().Descriptor().Oneofs().ByName("outcome"))
			if outcome != nil && outcome.Name() == "text" {
				item.Text = completed.GetText()
			} else if tool := completed.GetTool(); tool != nil {
				item.Output = tool.GetOutput()
			}
			items[item.ItemID] = item
		}
	}
	return items, nil
}

func eventItemID(event *eventpb.Event) string {
	if event == nil {
		return ""
	}
	switch {
	case event.GetItemStarted() != nil:
		return event.GetItemStarted().GetItemId()
	case event.GetTextDelta() != nil:
		return event.GetTextDelta().GetItemId()
	case event.GetToolArgumentsDelta() != nil:
		return event.GetToolArgumentsDelta().GetItemId()
	case event.GetToolArguments() != nil:
		return event.GetToolArguments().GetItemId()
	case event.GetToolOutputDelta() != nil:
		return event.GetToolOutputDelta().GetItemId()
	case event.GetItemCompleted() != nil:
		return event.GetItemCompleted().GetItemId()
	default:
		return ""
	}
}
