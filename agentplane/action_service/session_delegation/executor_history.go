package sessiondelegation

import (
	"context"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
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
