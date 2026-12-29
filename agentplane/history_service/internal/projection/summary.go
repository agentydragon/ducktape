package projection

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"google.golang.org/protobuf/proto"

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

// summary carries the current attachment and the optional stream end ({} for clean EOF).
type summary struct {
	FirstEventAt   sql.NullTime
	LastEventAt    sql.NullTime
	LastTurnStatus sql.NullInt64
	Attached       *sessionpb.Attached
	End            json.RawMessage
	IdleSince      sql.NullTime
}

func loadSummary(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) (*summary, error) {
	row, err := sqlcdb.New(tx).LoadSummary(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	found := summary{FirstEventAt: row.FirstEventAt, LastEventAt: row.LastEventAt, LastTurnStatus: row.LastTurnStatus, End: row.End, IdleSince: row.IdleSince}
	if row.Attached != nil {
		found.Attached = new(sessionpb.Attached)
		if err := proto.Unmarshal(row.Attached, found.Attached); err != nil {
			return nil, fmt.Errorf("%w: saved attachment: %w", ErrInconsistentFold, err)
		}
	}
	return &found, nil
}

// store writes the columns the projection derives from events. last_model_activity_at has its own writer.
func (s *summary) store(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) error {
	var attached []byte
	var err error
	if s.Attached != nil {
		p := s.Attached.GetSpec().GetPlacement()
		if p != nil && !sessionplacement.SetTargetUID(p, sessionplacement.TargetUID(p)) {
			return fmt.Errorf("%w: invalid attachment placement", ErrInconsistentFold)
		}
		attached, err = proto.Marshal(s.Attached)
		if err != nil {
			return err
		}
	}
	return sqlcdb.New(tx).StoreSummary(ctx, sqlcdb.StoreSummaryParams{
		SessionID: sessionID, FirstEventAt: s.FirstEventAt, LastEventAt: s.LastEventAt, LastTurnStatus: s.LastTurnStatus,
		Attached: attached, EndState: s.End, IdleSince: s.IdleSince,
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
	attached := proto.Equal(s.Attached, other.Attached)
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

// isModelActivity is a conservative proxy for the Session view having used a model. It is not an observed provider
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

// recordModelActivity updates the Session view's last model activity from a newly admitted batch.
func recordModelActivity(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, entries []*eventlogpb.EventEntry) error {
	for index := len(entries) - 1; index >= 0; index-- {
		if isModelActivity(entries[index].GetEvent()) {
			return sqlcdb.New(tx).RecordModelActivity(ctx, sessionID, sql.NullTime{Time: eventTime(entries[index].GetEvent()), Valid: true})
		}
	}
	return nil
}
