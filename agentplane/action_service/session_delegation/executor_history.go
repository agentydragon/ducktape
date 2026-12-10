package sessiondelegation

import (
	"context"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	sessionclient "github.com/agentydragon/ducktape/agentplane/action_service/internal/sessionclient"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// getSessionSummary forwards the caller's exact Session ID to History and returns its summary directly.
func (e *Executor) getSessionSummary(ctx context.Context, request store.ExecutionRequest, peers executionPeers) (any, error) {
	args, err := e.inputs.GetSessionSummary.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	response, err := peers.History.GetSessionSummary(ctx, &historypb.GetSessionSummaryRequest{SessionId: args.SessionID.String()})
	return rpcReadResult("History Service", response, err)
}

// readSessionEvents forwards the full uint64 cursor and returns the History page without projecting or aggregating it.
func (e *Executor) readSessionEvents(ctx context.Context, request store.ExecutionRequest, peers executionPeers) (any, error) {
	args, err := e.inputs.ReadSessionEvents.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	var afterCursor uint64
	if args.AfterCursor != nil {
		afterCursor, err = strconv.ParseUint(*args.AfterCursor, 10, 64)
		if err != nil {
			return nil, refuse(
				action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS,
				"after_cursor must be a decimal uint64 string",
			)
		}
	}
	response, err := peers.History.ReadSessionEvents(ctx, &historypb.ReadSessionEventsRequest{
		SessionId: args.SessionID.String(), AfterCursor: afterCursor, Limit: uint32(args.Limit),
	})
	return rpcReadResult("History Service", response, err)
}

// readTurns compacts the retained events of one Session into turns. Only History Service answers this
// read: the Dispatcher holds neither turns nor completion status.
func (e *Executor) readTurns(ctx context.Context, request store.ExecutionRequest, peers executionPeers) (any, error) {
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
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "History rejected the Session page cursor or count")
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
func (e *Executor) waitForTurn(ctx context.Context, request store.ExecutionRequest, peers executionPeers) (any, error) {
	args, err := e.inputs.WaitForTurn.Decode(ctx, request.Arguments)
	if err != nil {
		return nil, err
	}
	var afterCursor uint64
	if args.AfterCursor != nil {
		afterCursor, err = strconv.ParseUint(*args.AfterCursor, 10, 64)
		if err != nil {
			return nil, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "after_cursor must be a decimal uint64 string")
		}
	}
	until, err := waitDeadline(ctx, args.WaitSeconds)
	if err != nil {
		return nil, err
	}
	followed, err := sessionclient.WaitForTurn(ctx, peers.History, args.SessionID.String(), afterCursor, until)
	if err != nil {
		return nil, readFailure("History Service", err)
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
		return time.Time{}, refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_WAIT_UNAVAILABLE, "the remaining execution budget must exceed one second for a History wait")
	}
	return until, nil
}
