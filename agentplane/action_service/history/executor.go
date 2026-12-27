package history

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/google/uuid"
)

// waitForTurnArgs follows the retained History events of one Session until the next turn
// completion. AfterCursor is an ordinary History cursor, so any prior History read can start
// a wait.
type waitForTurnArgs struct {
	SessionID   uuid.UUID `json:"session_id"`
	AfterCursor *string   `json:"after_cursor,omitempty" jsonschema_description:"Exclusive History cursor as a decimal string, usually the through_cursor of a prior history__list_session_turns reply or the last_cursor of a history__read_session_events reply. Omitted means from the start of retained History, where an earlier turn can already satisfy the wait." jsonschema:"pattern=^(0|[1-9][0-9]*)$,minLength=1,maxLength=20"`
	WaitSeconds float64   `json:"wait_seconds" jsonschema_description:"Maximum wait. The Action also stops within the execution budget this deployment grants the Action." jsonschema:"exclusiveMinimum=0,maximum=30"`
}

const waitAction = "wait_for_turn"

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	return serviceexec.ServicePeerRequirements{History: true}
}

func NewExecutor(delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	bindings, err := serviceexec.Bindings(delegated.Descriptor(&historypb.HistoryService_ServiceDesc), "history")
	if err != nil {
		return nil, err
	}
	wait, err := catalog.NewServiceInput[waitForTurnArgs](budget, waitAction,
		"Wait for the first completed turn after `after_cursor` in one exact Session retained History, for at most `wait_seconds`. History Service authorizes that Session for the selected authority. A reply with `completed` false reports `resume_after_cursor`; repeat with that cursor. A completed turn is a model-turn fact, not proof that the requested task was correct. This wait neither cancels nor replays work.",
		"Wait for session turn", &catalog.ToolAnnotations{ReadOnlyHint: new(true), OpenWorldHint: new(false)})
	if err != nil {
		return nil, err
	}
	if _, exists := bindings[waitAction]; exists {
		return nil, fmt.Errorf("duplicate action %s", waitAction)
	}
	bindings[waitAction] = serviceexec.Binding{
		Definition: func(time.Duration) (catalog.ActionDefinition, error) { return wait.Definition(), nil },
		Invoke: func(ctx context.Context, conn grpc.ClientConnInterface, raw json.RawMessage) (any, error) {
			return waitForTurn(ctx, historypb.NewHistoryServiceClient(conn), raw)
		},
	}
	return serviceexec.NewBound(delegated, service, budget, RequiredServicePeers, bindings, func(p serviceexec.SelectedPeers) grpc.ClientConnInterface { return p.History })
}

// TurnWait is one bounded History follow: whether a turn completed, which one, and the cursor to
// continue after.
type TurnWait struct {
	Completed         bool            `json:"completed"`
	Turn              *TurnCompletion `json:"turn,omitempty"`
	ResumeAfterCursor string          `json:"resume_after_cursor,omitempty"`
}

// waitForTurn follows retained History events for the next turn completion. The follow stops at the
// requested wait or at the budget remaining for this Action execution, whichever comes first, so a
// caller never receives a failed read because a deployment-wide timeout fired mid-wait.
// TODO: Retire this Action once callers can follow turn completion directly through notifications.
// Keep the intervening wait on the History stream; avoid a long-polling unary RPC.
func waitForTurn(ctx context.Context, client historypb.HistoryServiceClient, raw json.RawMessage) (any, error) {
	var args waitForTurnArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, catalog.ErrInvalidArguments
	}
	var err error
	var afterCursor uint64
	if args.AfterCursor != nil {
		afterCursor, err = strconv.ParseUint(*args.AfterCursor, 10, 64)
		if err != nil {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "after_cursor must be a decimal uint64 string")
		}
	}
	until, err := waitDeadline(ctx, args.WaitSeconds)
	if err != nil {
		return nil, err
	}
	followed, err := WaitForTurn(ctx, client, args.SessionID.String(), afterCursor, until)
	if err != nil {
		return nil, serviceexec.ReadFailure("History Service", err)
	}
	follow := TurnWait{Completed: followed.Completed, ResumeAfterCursor: strconv.FormatUint(followed.Cursor, 10)}
	if followed.Turn != nil {
		follow.Turn = followed.Turn
	}
	return follow, nil
}

// waitDeadline turns the requested seconds into an absolute stop time that fits the execution budget
// left for this Action, keeping a second for the reply to be recorded.
func waitDeadline(ctx context.Context, requestedSeconds float64) (time.Time, error) {
	until := time.Now().Add(time.Duration(requestedSeconds * float64(time.Second)))
	deadline, ok := ctx.Deadline()
	if !ok {
		return until, nil
	}
	if latest := deadline.Add(-time.Second); latest.Before(until) {
		until = latest
	}
	if !time.Now().Before(until) {
		return time.Time{}, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_WAIT_UNAVAILABLE, "the remaining execution budget must exceed one second for a History wait")
	}
	return until, nil
}
