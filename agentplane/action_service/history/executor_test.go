package history_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	historycontract "github.com/agentydragon/ducktape/agentplane/action_service/history/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	serviceexectest "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestHistoryReadsForwardTheCallerAndExactHistoryResultsWithoutDispatcher(t *testing.T) {
	eventResponse := &historypb.ReadSessionEventsResponse{
		LastCursor:  ^uint64(0),
		Entries:     []*eventlogpb.EventEntry{{Cursor: ^uint64(0), Event: &eventpb.Event{Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("event")}}}}},
		Settlements: []*historypb.SettledDeltas{{ItemId: "item", CompletionCursor: ^uint64(0), Ranges: []*historypb.CursorRange{{First: 4, Last: 5}}}},
		Removed:     []*historypb.CursorRange{{First: 6, Last: 7}},
	}
	backend := &serviceexectest.RecordingBackend{
		T:       t,
		Summary: &historypb.SessionSummary{SessionId: serviceexectest.SessionID, CommittedCursor: ^uint64(0), FoldedThrough: 12},
		ReadEvents: func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
			return eventResponse, nil
		},
		Turns: &historypb.ListSessionTurnsResponse{ThroughCursor: ^uint64(0), Turns: []*historypb.SessionTurn{{
			TurnId: "listed-turn", FirstCursor: 4, CompletedCursor: proto.Uint64(9), Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
			Counts: []*historypb.KindCount{{Kind: historypb.EventKind_EVENT_KIND_TURN_STARTED, Count: 1}},
		}}},
	}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
	// History reads have no dependency on the Session Dispatcher.
	const maxCursor = "18446744073709551615"

	summaryRequest := requestFor(historycontract.ActionGetSessionSummary, map[string]any{"session_id": serviceexectest.SessionID})
	summaryRequest.Action.Group = historycontract.GroupHistory
	summary, err := executor.Attempt(t.Context(), summaryRequest)
	if err != nil || summary.State != store.ExecutionSucceeded || !proto.Equal(backend.GotSummary,
		&historypb.GetSessionSummaryRequest{SessionId: serviceexectest.SessionID}) {
		t.Fatalf("summary outcome=%+v error=%v request=%v", summary, err, backend.GotSummary)
	}
	var gotSummary historypb.SessionSummary
	if err := protojson.Unmarshal(summary.Result, &gotSummary); err != nil || !proto.Equal(&gotSummary, backend.Summary) {
		t.Fatalf("summary result = %s, parsed = %v, err = %v", summary.Result, &gotSummary, err)
	}

	eventsRequest := requestFor(historycontract.ActionReadSessionEvents, map[string]any{
		"session_id": serviceexectest.SessionID, "after_cursor": maxCursor, "limit": 1000,
	})
	eventsRequest.Action.Group = historycontract.GroupHistory
	events, err := executor.Attempt(t.Context(), eventsRequest)
	wantRequest := &historypb.ReadSessionEventsRequest{SessionId: serviceexectest.SessionID, Select: &historypb.ReadSessionEventsRequest_AfterCursor{AfterCursor: ^uint64(0)}, Limit: 1000}
	if err != nil || events.State != store.ExecutionSucceeded || !proto.Equal(backend.GotReadEvents, wantRequest) {
		t.Fatalf("events outcome=%+v error=%v request=%v, want %v", events, err, backend.GotReadEvents, wantRequest)
	}
	var gotEvents historypb.ReadSessionEventsResponse
	if err := protojson.Unmarshal(events.Result, &gotEvents); err != nil || !proto.Equal(&gotEvents, eventResponse) {
		t.Fatalf("events result = %s, parsed = %v, err = %v", events.Result, &gotEvents, err)
	}

	turnsRequest := requestFor(historycontract.ActionListSessionTurns, map[string]any{
		"session_id": serviceexectest.SessionID, "limit": 100, "before_turn_id": "newer-turn",
	})
	turnsRequest.Action.Group = historycontract.GroupHistory
	turns, err := executor.Attempt(t.Context(), turnsRequest)
	wantList := &historypb.ListSessionTurnsRequest{SessionId: serviceexectest.SessionID, Limit: 100, BeforeTurnId: "newer-turn"}
	if err != nil || turns.State != store.ExecutionSucceeded || !proto.Equal(backend.GotListTurns, wantList) {
		t.Fatalf("turns outcome=%+v error=%v request=%v, want %v", turns, err, backend.GotListTurns, wantList)
	}
	var gotTurns historypb.ListSessionTurnsResponse
	if err := protojson.Unmarshal(turns.Result, &gotTurns); err != nil || !proto.Equal(&gotTurns, backend.Turns) {
		t.Fatalf("turns result = %s, parsed = %v, err = %v", turns.Result, &gotTurns, err)
	}
}

// The schema names History's own fields and enum values, so each selection and the view filter reach History as
// the caller wrote them.
func TestReadSessionEventsPassesSelectionsKindsAndViewToHistory(t *testing.T) {
	for _, test := range []struct {
		name      string
		arguments map[string]any
		want      *historypb.ReadSessionEventsRequest
	}{
		{
			name:      "before cursor",
			arguments: map[string]any{"before_cursor": "18446744073709551615"},
			want:      &historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_BeforeCursor{BeforeCursor: ^uint64(0)}},
		},
		{
			name:      "turns",
			arguments: map[string]any{"turns": map[string]any{"turn_ids": []string{"selected-turn"}}},
			want:      &historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_Turns{Turns: &historypb.TurnIds{TurnIds: []string{"selected-turn"}}}},
		},
		{
			name:      "items",
			arguments: map[string]any{"items": map[string]any{"item_ids": []string{"selected-item"}, "after_cursor": "7"}},
			want:      &historypb.ReadSessionEventsRequest{Select: &historypb.ReadSessionEventsRequest_Items{Items: &historypb.ItemIds{ItemIds: []string{"selected-item"}, AfterCursor: 7}}},
		},
		{
			name: "commands with kinds and view",
			arguments: map[string]any{
				"commands": map[string]any{"command_ids": []string{"selected-command"}},
				"kinds":    []string{"EVENT_KIND_COMMAND_ADMITTED", "EVENT_KIND_ITEM_COMPLETED"},
				"view": map[string]any{
					"skip_superseded_deltas": true,
					"bodies":                 []map[string]any{{"field": "BODY_FIELD_TOOL_OUTPUT", "item_kinds": []string{"ITEM_KIND_REASONING"}, "max_bytes": 4096, "prefix_bytes": 512}},
					"follow_items":           []map[string]any{{"item_id": "followed-item"}},
					"window_context":         true,
				},
			},
			want: &historypb.ReadSessionEventsRequest{
				Select: &historypb.ReadSessionEventsRequest_Commands{Commands: &historypb.CommandIds{CommandIds: []string{"selected-command"}}},
				Kinds:  []historypb.EventKind{historypb.EventKind_EVENT_KIND_COMMAND_ADMITTED, historypb.EventKind_EVENT_KIND_ITEM_COMPLETED},
				View: &historypb.ViewFilter{
					SkipSupersededDeltas: true,
					Bodies: []*historypb.BodyBudget{{
						Field: historypb.BodyField_BODY_FIELD_TOOL_OUTPUT, ItemKinds: []eventpb.ItemKind{eventpb.ItemKind_ITEM_KIND_REASONING}, MaxBytes: 4096, PrefixBytes: 512,
					}},
					FollowItems:   []*historypb.FollowedItem{{ItemId: "followed-item"}},
					WindowContext: true,
				},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &serviceexectest.RecordingBackend{T: t, ReadEvents: func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
				return &historypb.ReadSessionEventsResponse{}, nil
			}}
			executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
			test.arguments["session_id"] = serviceexectest.SessionID
			test.arguments["limit"] = 5
			request := requestFor(historycontract.ActionReadSessionEvents, test.arguments)
			request.Action.Group = historycontract.GroupHistory
			outcome, err := executor.Attempt(t.Context(), request)
			test.want.SessionId = serviceexectest.SessionID
			test.want.Limit = 5
			if err != nil || outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.GotReadEvents, test.want) {
				t.Fatalf("outcome=%+v error=%v request=%v, want %v", outcome, err, backend.GotReadEvents, test.want)
			}
		})
	}
}

func TestHistoryReadErrorsStaySafeAndNeverBecomeUnknownOutcomes(t *testing.T) {
	for _, test := range []struct {
		code codes.Code
		kind action_servicepb.ExecutionErrorKind
	}{
		{codes.NotFound, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND},
		{codes.PermissionDenied, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED},
		{codes.Unauthenticated, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED},
		{codes.InvalidArgument, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS},
		{codes.OutOfRange, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS},
		{codes.Unavailable, action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE},
	} {
		t.Run(test.code.String(), func(t *testing.T) {
			backend := &serviceexectest.RecordingBackend{T: t, ReadEvents: func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
				return nil, status.Error(test.code, "private History backend detail")
			}}
			executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
			request := requestFor(historycontract.ActionReadSessionEvents, map[string]any{
				"session_id": serviceexectest.SessionID, "after_cursor": "0", "limit": 1,
			})
			request.Action.Group = historycontract.GroupHistory
			outcome, err := executor.Attempt(t.Context(), request)
			if err != nil || outcome.State != store.ExecutionFailed || outcome.Error == nil || outcome.Error.GetKind() != test.kind ||
				strings.Contains(outcome.Error.GetMessage(), "private History backend detail") {
				t.Fatalf("outcome=%+v error=%v; want safe read failure kind %s", outcome, err, test.kind)
			}
		})
	}
}

func TestHistoryServiceProfileUsesItsIndependentServiceIdentityWithoutDispatcher(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, Direct: true, Summary: &historypb.SessionSummary{SessionId: serviceexectest.SessionID, FoldedThrough: 3}}
	executor := serviceexectest.NewServiceProfileExecutor(t, backend, history.NewExecutor, nil, true)
	request := requestFor(historycontract.ActionGetSessionSummary, map[string]any{"session_id": serviceexectest.SessionID})
	request.Action.Group = historycontract.GroupHistory
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded ||
		!proto.Equal(backend.GotSummary, &historypb.GetSessionSummaryRequest{SessionId: serviceexectest.SessionID}) {
		t.Fatalf("service-profile outcome=%+v error=%v History request=%v", outcome, err, backend.GotSummary)
	}
	var got historypb.SessionSummary
	if err := protojson.Unmarshal(outcome.Result, &got); err != nil || !proto.Equal(&got, backend.Summary) {
		t.Fatalf("service-profile result=%s parsed=%v error=%v", outcome.Result, &got, err)
	}
}

func TestHistoryReadRefusesArgumentsThatAreNotOneHistoryRequest(t *testing.T) {
	for name, arguments := range map[string]map[string]any{
		"cursor outside uint64": {"after_cursor": "18446744073709551616"},
		"two selections":        {"after_cursor": "3", "turns": map[string]any{"turn_ids": []string{"selected-turn"}}},
	} {
		t.Run(name, func(t *testing.T) {
			backend := &serviceexectest.RecordingBackend{T: t}
			executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
			arguments["session_id"] = serviceexectest.SessionID
			arguments["limit"] = 1
			request := requestFor(historycontract.ActionReadSessionEvents, arguments)
			request.Action.Group = historycontract.GroupHistory
			outcome, err := executor.Attempt(t.Context(), request)
			if err != nil || outcome.State != store.ExecutionFailed ||
				outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS || backend.GotReadEvents != nil {
				t.Fatalf("outcome=%+v error=%v request=%v", outcome, err, backend.GotReadEvents)
			}
		})
	}
}

func TestReadTurnsReturnsPartialTurnsAndSanitizedHistoryError(t *testing.T) {
	const historyTail = uint64(1003)
	backend := &serviceexectest.RecordingBackend{T: t}
	backend.ReadEvents = func(request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
		if request.GetAfterCursor() == 1000 {
			return nil, status.Error(codes.Unavailable, "private history detail")
		}
		response := &historypb.ReadSessionEventsResponse{LastCursor: historyTail}
		for cursor := request.GetAfterCursor() + 1; cursor <= historyTail && uint32(len(response.Entries)) < request.GetLimit(); cursor++ {
			var observation *eventpb.Event
			switch cursor {
			case 1:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "first-turn"}}}
			case 2:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
					TurnId: "first-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
				}}}
			case 3:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "partial-turn"}}}
			case historyTail:
				observation = &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
					TurnId: "partial-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
				}}}
			default:
				observation = &eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{
					ItemId: fmt.Sprintf("tool-%d", cursor), Kind: eventpb.ItemKind_ITEM_KIND_TOOL_CALL, ToolName: "exec",
				}}}
			}
			response.Entries = append(response.Entries, &eventlogpb.EventEntry{Cursor: cursor, Event: observation})
		}
		return response, nil
	}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
	turnRequest := requestFor(historycontract.ActionReadTurns, map[string]any{"session_id": serviceexectest.SessionID, "count": 2})
	turnRequest.Action.Group = historycontract.GroupHistory
	outcome, err := executor.Attempt(t.Context(), turnRequest)
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		Turns []struct {
			TurnID    string `json:"turn_id"`
			ToolCalls []struct {
				Name string `json:"name"`
			} `json:"tool_calls"`
			Status *string `json:"status"`
		} `json:"turns"`
		ThroughCursor string `json:"through_cursor"`
		NextCursor    string `json:"next_cursor"`
		Error         struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Turns) != 2 || result.Turns[0].TurnID != "first-turn" || result.Turns[0].Status == nil ||
		*result.Turns[0].Status != eventpb.TurnStatus_TURN_STATUS_COMPLETED.String() {
		t.Fatalf("completed turn facts = %+v", result.Turns)
	}
	if result.Turns[1].TurnID != "partial-turn" || result.Turns[1].Status != nil || len(result.Turns[1].ToolCalls) != 997 {
		t.Fatalf("partial turn facts were lost or finalized: id=%q status=%v tool_calls=%d", result.Turns[1].TurnID, result.Turns[1].Status, len(result.Turns[1].ToolCalls))
	}
	if result.ThroughCursor != "1000" || result.NextCursor == "" || result.Error.Code != codes.Unavailable.String() ||
		result.Error.Message != "service unavailable" {
		t.Fatalf("partial History page = %+v", result)
	}
}

func TestHistoryWaitStopsAtTheFirstCompletionAfterTheReadCursor(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, Follow: func(request *historypb.FollowSessionRequest, stream historypb.HistoryService_FollowSessionServer) error {
		if !request.GetFollow() || request.GetAfterCursor() != 1000 || len(request.GetKinds()) != 1 ||
			request.GetKinds()[0] != historypb.EventKind_EVENT_KIND_TURN_COMPLETED {
			t.Errorf("wait follow request = %v", request)
		}
		return stream.Send(&historypb.FollowSessionResponse{ThroughCursor: 1005, Frame: &historypb.FollowSessionResponse_Entries{Entries: &historypb.Entries{Entries: []*eventlogpb.EventEntry{
			{Cursor: 1004, Event: &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
				TurnId: "first-turn", Status: eventpb.TurnStatus_TURN_STATUS_FAILED, Error: "test failure",
			}}}},
			{Cursor: 1005, Event: &eventpb.Event{Observation: &eventpb.Event_TurnCompleted{TurnCompleted: &eventpb.TurnCompleted{
				TurnId: "next-turn", Status: eventpb.TurnStatus_TURN_STATUS_COMPLETED,
			}}}},
		}}}})
	}}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
	waitRequest := requestFor(historycontract.ActionWaitForTurn, map[string]any{"session_id": serviceexectest.SessionID, "after_cursor": "1000", "wait_seconds": 5})
	waitRequest.Action.Group = historycontract.GroupHistory
	outcome, err := executor.Attempt(t.Context(), waitRequest)
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result history.TurnWait
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Completed || result.Turn == nil || result.Turn.TurnID != "first-turn" ||
		result.Turn.Status != eventpb.TurnStatus_TURN_STATUS_FAILED.String() ||
		result.Turn.Error == nil || *result.Turn.Error != "test failure" ||
		result.ResumeAfterCursor != "1004" {
		t.Fatalf("wait result = %+v", result)
	}
}

func TestHistoryWaitReportsAnElapsedWaitWithTheCursorReached(t *testing.T) {
	var resumed []uint64
	backend := &serviceexectest.RecordingBackend{T: t, Follow: func(request *historypb.FollowSessionRequest, stream historypb.HistoryService_FollowSessionServer) error {
		resumed = append(resumed, request.GetAfterCursor())
		if err := stream.Send(&historypb.FollowSessionResponse{ThroughCursor: 1003, Frame: &historypb.FollowSessionResponse_Entries{Entries: &historypb.Entries{Entries: []*eventlogpb.EventEntry{
			{Cursor: 1003, Event: &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "running-turn"}}}},
		}}}}); err != nil {
			return err
		}
		<-stream.Context().Done()
		return stream.Context().Err()
	}}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
	// The executor shortens the requested wait to the budget this execution still has, so the caller
	// receives coverage facts instead of a failed read.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	waitRequest := requestFor(historycontract.ActionWaitForTurn, map[string]any{"session_id": serviceexectest.SessionID, "after_cursor": "1000", "wait_seconds": 30})
	waitRequest.Action.Group = historycontract.GroupHistory
	outcome, err := executor.Attempt(ctx, waitRequest)
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("an elapsed wait must answer with facts: outcome=%+v error=%v", outcome, err)
	}
	var result history.TurnWait
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Completed || result.Turn != nil || result.ResumeAfterCursor != "1003" {
		t.Fatalf("elapsed wait result = %+v", result)
	}
	if len(resumed) == 0 || resumed[0] != 1000 {
		t.Fatalf("follow resumed from %v", resumed)
	}
}

func TestHistoryWaitRefusesBeforeReadingWhenTheBudgetIsAlreadySpent(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, Follow: func(*historypb.FollowSessionRequest, historypb.HistoryService_FollowSessionServer) error {
		t.Error("a spent History budget must not start a follow")
		return nil
	}}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, history.NewExecutor, true)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	waitRequest := requestFor(historycontract.ActionWaitForTurn, map[string]any{"session_id": serviceexectest.SessionID, "wait_seconds": 5})
	waitRequest.Action.Group = historycontract.GroupHistory
	outcome, err := executor.Attempt(ctx, waitRequest)
	if err != nil || outcome.State != store.ExecutionFailed ||
		outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_WAIT_UNAVAILABLE {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
}

func requestFor(action string, args any) store.ExecutionRequest {
	return serviceexectest.RequestForGroup(historycontract.GroupHistory, action, args)
}

func TestExecutorOffersOnlyHistoryActions(t *testing.T) {
	executor, err := history.NewExecutor(serviceexectest.Peers{}, serviceexectest.Peers{
		History: historypb.NewHistoryServiceClient(nil),
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(maps.Keys(executor.Actions()))
	if want := []string{"get_session_summary", "list_session_turns", "read_session_events", "read_turns", "wait_for_turn"}; !slices.Equal(got, want) {
		t.Fatalf("offered actions = %v, want %v", got, want)
	}
	for _, action := range got {
		for _, mode := range []executionprofile.Mode{executionprofile.CallerIdentity, executionprofile.ActionService} {
			if !executor.SupportsExecutionProfile(action, mode) {
				t.Errorf("action %s does not support %s", action, mode)
			}
		}
	}
}
