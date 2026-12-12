package serviceexec_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	historycontract "github.com/agentydragon/ducktape/agentplane/action_service/history/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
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
	backend := &delegatedBackend{
		testing: t,
		summary: &historypb.SessionSummary{SessionId: testSessionID, CommittedCursor: ^uint64(0), FoldedThrough: 12},
		readEvents: func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
			return eventResponse, nil
		},
	}
	executor := newDelegatedExecutorForGroup(t, backend, historycontract.GroupHistory)
	// History reads have no dependency on the Session Dispatcher.
	const maxCursor = "18446744073709551615"

	summaryRequest := requestFor(historycontract.ActionGetSessionSummary, map[string]any{"session_id": testSessionID})
	summaryRequest.Action.Group = historycontract.GroupHistory
	summary, err := executor.Attempt(t.Context(), summaryRequest)
	if err != nil || summary.State != store.ExecutionSucceeded || !proto.Equal(backend.gotSummary,
		&historypb.GetSessionSummaryRequest{SessionId: testSessionID}) {
		t.Fatalf("summary outcome=%+v error=%v request=%v", summary, err, backend.gotSummary)
	}
	var gotSummary historypb.SessionSummary
	if err := protojson.Unmarshal(summary.Result, &gotSummary); err != nil || !proto.Equal(&gotSummary, backend.summary) {
		t.Fatalf("summary result = %s, parsed = %v, err = %v", summary.Result, &gotSummary, err)
	}

	eventsRequest := requestFor(historycontract.ActionReadSessionEvents, map[string]any{
		"session_id": testSessionID, "after_cursor": maxCursor, "limit": 1000,
	})
	eventsRequest.Action.Group = historycontract.GroupHistory
	events, err := executor.Attempt(t.Context(), eventsRequest)
	wantRequest := &historypb.ReadSessionEventsRequest{SessionId: testSessionID, AfterCursor: ^uint64(0), Limit: 1000}
	if err != nil || events.State != store.ExecutionSucceeded || !proto.Equal(backend.gotReadEvents, wantRequest) {
		t.Fatalf("events outcome=%+v error=%v request=%v, want %v", events, err, backend.gotReadEvents, wantRequest)
	}
	var gotEvents historypb.ReadSessionEventsResponse
	if err := protojson.Unmarshal(events.Result, &gotEvents); err != nil || !proto.Equal(&gotEvents, eventResponse) {
		t.Fatalf("events result = %s, parsed = %v, err = %v", events.Result, &gotEvents, err)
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
			backend := &delegatedBackend{testing: t, readEvents: func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
				return nil, status.Error(test.code, "private History backend detail")
			}}
			executor := newDelegatedExecutorForGroup(t, backend, historycontract.GroupHistory)
			request := requestFor(historycontract.ActionReadSessionEvents, map[string]any{
				"session_id": testSessionID, "after_cursor": "0", "limit": 1,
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
	backend := &delegatedBackend{testing: t, direct: true, summary: &historypb.SessionSummary{SessionId: testSessionID, FoldedThrough: 3}}
	executor := newServiceProfileExecutor(t, historycontract.GroupHistory, backend, nil)
	request := requestFor(historycontract.ActionGetSessionSummary, map[string]any{"session_id": testSessionID})
	request.Action.Group = historycontract.GroupHistory
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded ||
		!proto.Equal(backend.gotSummary, &historypb.GetSessionSummaryRequest{SessionId: testSessionID}) {
		t.Fatalf("service-profile outcome=%+v error=%v History request=%v", outcome, err, backend.gotSummary)
	}
	var got historypb.SessionSummary
	if err := protojson.Unmarshal(outcome.Result, &got); err != nil || !proto.Equal(&got, backend.summary) {
		t.Fatalf("service-profile result=%s parsed=%v error=%v", outcome.Result, &got, err)
	}
}

func TestHistoryReadRejectsCursorOutsideUint64Range(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutorForGroup(t, backend, historycontract.GroupHistory)
	request := requestFor(historycontract.ActionReadSessionEvents, map[string]any{
		"session_id": testSessionID, "after_cursor": "18446744073709551616", "limit": 1,
	})
	request.Action.Group = historycontract.GroupHistory
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed ||
		outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS || backend.gotReadEvents != nil {
		t.Fatalf("overflow cursor outcome=%+v error=%v request=%v", outcome, err, backend.gotReadEvents)
	}
}

func TestReadTurnsReturnsPartialTurnsAndSanitizedHistoryError(t *testing.T) {
	const historyTail = uint64(1003)
	backend := &delegatedBackend{testing: t}
	backend.readEvents = func(request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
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
	executor := newDelegatedExecutorForGroup(t, backend, historycontract.GroupHistory)
	turnRequest := requestFor(historycontract.ActionReadTurns, map[string]any{"session_id": testSessionID, "count": 2})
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
	backend := &delegatedBackend{testing: t, follow: func(request *historypb.FollowSessionRequest, stream historypb.HistoryService_FollowSessionServer) error {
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
	executor := newDelegatedExecutorForGroup(t, backend, historycontract.GroupHistory)
	waitRequest := requestFor(historycontract.ActionWaitForTurn, map[string]any{"session_id": testSessionID, "after_cursor": "1000", "wait_seconds": 5})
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
	backend := &delegatedBackend{testing: t, follow: func(request *historypb.FollowSessionRequest, stream historypb.HistoryService_FollowSessionServer) error {
		resumed = append(resumed, request.GetAfterCursor())
		if err := stream.Send(&historypb.FollowSessionResponse{ThroughCursor: 1003, Frame: &historypb.FollowSessionResponse_Entries{Entries: &historypb.Entries{Entries: []*eventlogpb.EventEntry{
			{Cursor: 1003, Event: &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "running-turn"}}}},
		}}}}); err != nil {
			return err
		}
		<-stream.Context().Done()
		return stream.Context().Err()
	}}
	executor := newDelegatedExecutorForGroup(t, backend, historycontract.GroupHistory)
	// The executor shortens the requested wait to the budget this execution still has, so the caller
	// receives coverage facts instead of a failed read.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	waitRequest := requestFor(historycontract.ActionWaitForTurn, map[string]any{"session_id": testSessionID, "after_cursor": "1000", "wait_seconds": 30})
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
	backend := &delegatedBackend{testing: t, follow: func(*historypb.FollowSessionRequest, historypb.HistoryService_FollowSessionServer) error {
		t.Error("a spent History budget must not start a follow")
		return nil
	}}
	executor := newDelegatedExecutorForGroup(t, backend, historycontract.GroupHistory)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	waitRequest := requestFor(historycontract.ActionWaitForTurn, map[string]any{"session_id": testSessionID, "wait_seconds": 5})
	waitRequest.Action.Group = historycontract.GroupHistory
	outcome, err := executor.Attempt(ctx, waitRequest)
	if err != nil || outcome.State != store.ExecutionFailed ||
		outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_WAIT_UNAVAILABLE {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
}
