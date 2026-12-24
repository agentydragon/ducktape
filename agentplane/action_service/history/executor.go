package history

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/history/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sessionclient"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
)

type executor struct{ inputs contract.Inputs }

func NewExecutor(delegated, service serviceexec.Peers, patternBudget time.Duration) (*serviceexec.Executor, error) {
	inputs, err := contract.NewInputs(patternBudget)
	if err != nil {
		return nil, err
	}
	e := executor{inputs: inputs}
	return serviceexec.New(delegated, service, RequiredServicePeers, inputs.HistoryActions(), e.dispatch), nil
}

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	switch action {
	case contract.ActionGetSessionSummary, contract.ActionReadSessionEvents, contract.ActionListSessionTurns, contract.ActionReadTurns, contract.ActionWaitForTurn:
		return serviceexec.ServicePeerRequirements{History: true}
	}
	return serviceexec.ServicePeerRequirements{}
}

func (e *executor) dispatch(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	switch request.Action.Name {
	case contract.ActionGetSessionSummary:
		return e.getSessionSummary(ctx, request, peers)
	case contract.ActionReadSessionEvents:
		return e.readSessionEvents(ctx, request, peers)
	case contract.ActionListSessionTurns:
		return e.listSessionTurns(ctx, request, peers)
	case contract.ActionReadTurns:
		return e.readTurns(ctx, request, peers)
	case contract.ActionWaitForTurn:
		return e.waitForTurn(ctx, request, peers)
	default:
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "this executor does not expose %q", request.Action.Name)
	}
}

// getSessionSummary forwards the caller's exact Session ID to History and returns its summary directly.
func (e *executor) getSessionSummary(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	args, err := e.inputs.GetSessionSummary.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	response, err := peers.History.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: args.SessionID.String()})
	return serviceexec.RPCReadResult("History Service", response, err)
}

// readSessionEvents passes the request to History as is and returns its page without projecting or aggregating it.
func (e *executor) readSessionEvents(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	if _, err := e.inputs.ReadSessionEvents.Decode(ctx, request.Arguments); err != nil {
		return nil, err
	}
	var read historypb.ReadSessionEventsRequest
	if err := protojson.Unmarshal(request.Arguments, &read); err != nil {
		// The schema leaves two checks to the request's own decoding: at most one selection, and cursors within uint64.
		return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS,
			"the arguments are not a History ReadSessionEvents request: %v", err)
	}
	response, err := peers.History.ReadSessionEvents(ctx, &read)
	return serviceexec.RPCReadResult("History Service", response, err)
}

// listSessionTurns passes the request to History as is and returns its listing.
func (e *executor) listSessionTurns(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	if _, err := e.inputs.ListSessionTurns.Decode(ctx, request.Arguments); err != nil {
		return nil, err
	}
	var list historypb.ListSessionTurnsRequest
	if err := protojson.Unmarshal(request.Arguments, &list); err != nil {
		return nil, fmt.Errorf("decode validated arguments: %w", err)
	}
	response, err := peers.History.ListSessionTurns(ctx, &list)
	return serviceexec.RPCReadResult("History Service", response, err)
}

// readTurns compacts the retained events of one Session into turns. Only History Service answers this
// read: the Dispatcher holds neither turns nor completion status.
func (e *executor) readTurns(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	args, err := e.inputs.ReadTurns.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	var pageCursor string
	if args.PageCursor != nil {
		pageCursor = *args.PageCursor
	}
	page, err := sessionclient.ReadTurns(ctx, peers.History, sessionclient.ReadTurnsRequest{
		SessionID: args.SessionID, Count: uint32(args.Count), PageCursor: pageCursor,
	})
	if err != nil {
		if status.Code(err) == codes.InvalidArgument {
			return nil, serviceexec.Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "History rejected the Session page cursor or count")
		}
		// ReadTurns can return already projected turns alongside a context error. Its coverage
		// error belongs to History, so attach it there and keep the partial page.
		page.Error = sessionclient.NewSourceError(err)
	}
	return page, nil
}

// TurnWait is one bounded History follow: whether a turn completed, which one, and the cursor to
// continue after.
type TurnWait struct {
	Completed         bool                          `json:"completed"`
	Turn              *sessionclient.TurnCompletion `json:"turn,omitempty"`
	ResumeAfterCursor string                        `json:"resume_after_cursor,omitempty"`
}

// waitForTurn follows retained History events for the next turn completion. The follow stops at the
// requested wait or at the budget remaining for this Action execution, whichever comes first, so a
// caller never receives a failed read because a deployment-wide timeout fired mid-wait.
func (e *executor) waitForTurn(ctx context.Context, request store.ExecutionRequest, peers serviceexec.SelectedPeers) (any, error) {
	args, err := e.inputs.WaitForTurn.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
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
	followed, err := sessionclient.WaitForTurn(ctx, peers.History, args.SessionID.String(), afterCursor, until)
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
