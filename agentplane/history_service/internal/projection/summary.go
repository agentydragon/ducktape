package projection

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
)

// ChannelSummaries is notified when the fold committed Session summaries.
const ChannelSummaries = "agentplane_history_summary_changes"

func notify(ctx context.Context, tx *sql.Tx, channel string) error {
	return postgres.Notify(ctx, tx, channel, "")
}

// summary is the event-derived sidebar metadata of a Thread. attached and end are JSON documents: NULL, or
// the Attached snapshot as protobuf JSON, and `{}` for a stream that ended cleanly or an object carrying the
// failure that ended it.
type summary sqlcdb.LoadSummaryRow

func loadSummary(ctx context.Context, tx *sql.Tx, threadID uuid.UUID) (*summary, error) {
	row, err := sqlcdb.New(tx).LoadSummary(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return (*summary)(&row), err
}

// store writes the columns the projection derives from events. last_model_activity_at has its own writer.
func (s *summary) store(ctx context.Context, tx *sql.Tx, threadID uuid.UUID) error {
	return sqlcdb.New(tx).StoreSummary(ctx, sqlcdb.StoreSummaryParams{
		ThreadID:       threadID,
		FirstEventAt:   s.FirstEventAt,
		LastEventAt:    s.LastEventAt,
		LastTurnStatus: s.LastTurnStatus,
		Column5:        s.Attached,
		Column6:        s.End,
		IdleSince:      s.IdleSince,
	})
}

// sameJSON reports whether two JSON documents hold the same value, whatever their formatting.
func sameJSON(a, b json.RawMessage) (bool, error) {
	if a == nil || b == nil {
		return a == nil && b == nil, nil
	}
	var left, right any
	if err := json.Unmarshal(a, &left); err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, &right); err != nil {
		return false, err
	}
	return reflect.DeepEqual(left, right), nil
}

func sameTime(a, b sql.NullTime) bool {
	return a.Valid == b.Valid && a.Time.Equal(b.Time)
}

func (s *summary) sameAs(other *summary) (bool, error) {
	attached, err := sameJSON(s.Attached, other.Attached)
	if err != nil {
		return false, err
	}
	end, err := sameJSON(s.End, other.End)
	if err != nil {
		return false, err
	}
	return attached && end && sameTime(s.FirstEventAt, other.FirstEventAt) && sameTime(s.LastEventAt, other.LastEventAt) &&
		sameTime(s.IdleSince, other.IdleSince) && s.LastTurnStatus == other.LastTurnStatus, nil
}

// nextIdleSince is when a harness last became idle: from its start, or from the end of a turn, until the next
// turn starts or it stops.
func nextIdleSince(idleSince sql.NullTime, event *eventpb.Event) sql.NullTime {
	switch event.GetObservation().(type) {
	case *eventpb.Event_HarnessStarted, *eventpb.Event_TurnCompleted:
		return sql.NullTime{Time: eventTime(event), Valid: true}
	case *eventpb.Event_TurnStarted, *eventpb.Event_HarnessExited, *eventpb.Event_HarnessLost:
		return sql.NullTime{}
	}
	return idleSince
}

// isModelActivity is a conservative proxy for the Thread having used a model. It is not an observed provider
// request or evidence of a cache hit: tool results and harness bookkeeping can arrive much later than the
// request that caused them.
func isModelActivity(event *eventpb.Event) bool {
	switch observation := event.GetObservation().(type) {
	case *eventpb.Event_TextDelta:
		return observation.TextDelta.GetText() != ""
	case *eventpb.Event_ToolArgumentsDelta:
		return observation.ToolArgumentsDelta.GetPartialJson() != ""
	case *eventpb.Event_ToolArguments:
		return observation.ToolArguments.GetArgumentsJson() != ""
	case *eventpb.Event_ItemStarted:
		switch observation.ItemStarted.GetKind() {
		case eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT, eventpb.ItemKind_ITEM_KIND_REASONING, eventpb.ItemKind_ITEM_KIND_TOOL_CALL:
			return true
		}
	case *eventpb.Event_ItemCompleted:
		return observation.ItemCompleted.GetText() != ""
	}
	return false
}

// recordModelActivity updates the Thread's last model activity from a newly admitted batch.
func recordModelActivity(ctx context.Context, tx *sql.Tx, threadID uuid.UUID, entries []*eventlogpb.EventEntry) error {
	for index := len(entries) - 1; index >= 0; index-- {
		if isModelActivity(entries[index].GetEvent()) {
			return sqlcdb.New(tx).RecordModelActivity(ctx, threadID, sql.NullTime{Time: eventTime(entries[index].GetEvent()), Valid: true})
		}
	}
	return nil
}
