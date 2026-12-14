package rpc

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/operator_action_servicepb"
)

type CalendarPreviewProvider interface {
	GoogleCalendarEventPreview(context.Context, string, string) *operator_action_servicepb.GoogleCalendarEventPreview
	GoogleCalendarSummary(context.Context, string) *operator_action_servicepb.GoogleCalendarSummary
}

func (s *OperatorService) GetGoogleCalendarEventPreview(ctx context.Context, input *operator_action_servicepb.GetGoogleCalendarEventPreviewRequest) (*operator_action_servicepb.GetGoogleCalendarEventPreviewResponse, error) {
	request, err := s.previewRequest(ctx, input.GetRequestId())
	if err != nil {
		return nil, err
	}
	var args struct {
		CalendarID       json.RawMessage `json:"calendar_id"`
		EventID          string          `json:"event_id"`
		RecurringEventID string          `json:"recurring_event_id"`
	}
	operation := presentationOperation(request.PresentationContract, calendarPresentationFamily)
	if operation == "" || json.Unmarshal(request.Arguments, &args) != nil {
		return nil, invalidRequest("request has no matching Calendar preview")
	}
	var eventID string
	hasEvent := true
	switch operation {
	case "get_event", "update_event", "delete_event":
		eventID = args.EventID
	case "list_event_instances":
		eventID = args.RecurringEventID
	case "create_event", "list_events":
		hasEvent = false
	default:
		return nil, invalidRequest("request has no matching Calendar preview")
	}
	calendarID := "primary"
	if len(args.CalendarID) != 0 {
		var explicit *string
		if json.Unmarshal(args.CalendarID, &explicit) != nil || explicit == nil {
			return nil, invalidRequest("request has no valid calendar ID")
		}
		calendarID = *explicit
	}
	response := &operator_action_servicepb.GetGoogleCalendarEventPreviewResponse{}
	if (hasEvent && !previewID.MatchString(eventID)) || strings.TrimSpace(calendarID) == "" || len(calendarID) > 1024 {
		return nil, invalidRequest("request has no valid calendar or event ID")
	}
	provider := s.previews.GoogleCalendar[request.PresentationBindingID]
	if request.State != action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING || provider == nil {
		return response, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var lookups sync.WaitGroup
	if calendarID != "primary" {
		lookups.Go(func() {
			response.Calendar = provider.GoogleCalendarSummary(ctx, calendarID)
		})
	}
	if hasEvent {
		lookups.Go(func() {
			response.Event = provider.GoogleCalendarEventPreview(ctx, calendarID, eventID)
		})
	}
	lookups.Wait()
	return response, nil
}
