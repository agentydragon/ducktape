package sessionclient

import (
	"context"
	"fmt"
	"io"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TurnCompletion is one retained turn's completion fact, as History recorded it.
type TurnCompletion struct {
	TurnID string  `json:"turn_id"`
	Status string  `json:"status"`
	Error  *string `json:"error,omitempty"`
}

// TurnWaitResult reports whether the follow reached a turn completion and how far History covered.
// Cursor is a fact, not authority.
type TurnWaitResult struct {
	Completed bool
	Turn      *TurnCompletion
	Cursor    uint64
}

// WaitForTurn follows retained History events from startCursor until the first turn completion, the
// follow reaches until, or the read fails. A follower resumes at its own cursor when History asks for a
// reconnect, so a continued wait never re-counts an earlier turn. An elapsed wait returns the coverage
// reached so far; only a failed read returns an error. The caller keeps parent live past until, so a
// canceled parent stays distinguishable from a wait that simply ended. Each caller authorizes the
// Session before calling: this read carries no authority of its own.
func WaitForTurn(
	parent context.Context,
	history historypb.HistoryServiceClient,
	sessionID string,
	startCursor uint64,
	until time.Time,
) (TurnWaitResult, error) {
	ctx, cancel := context.WithDeadline(parent, until)
	defer cancel()
	deadline := until
	result := TurnWaitResult{Cursor: startCursor}
	for {
		stream, err := history.FollowSession(ctx, &historypb.FollowSessionRequest{
			SessionId: sessionID,
			Start:     &historypb.FollowSessionRequest_AfterCursor{AfterCursor: result.Cursor},
			Kinds:     []historypb.EventKind{historypb.EventKind_EVENT_KIND_TURN_COMPLETED},
			Follow:    true,
		})
		if err == nil {
			for {
				var frame *historypb.FollowSessionResponse
				frame, err = stream.Recv()
				if err != nil {
					break
				}
				for _, entry := range frame.GetEntries().GetEntries() {
					if completed := entry.GetEvent().GetTurnCompleted(); completed != nil {
						result.Completed = true
						result.Turn = &TurnCompletion{TurnID: completed.GetTurnId(), Status: completed.GetStatus().String()}
						if completed.GetError() != "" {
							result.Turn.Error = new(completed.GetError())
						}
						result.Cursor = entry.GetCursor()
						return result, nil
					}
				}
				result.Cursor = frame.GetThroughCursor()
				if _, renew := frame.GetFrame().(*historypb.FollowSessionResponse_ReconnectRequired); renew {
					break
				}
			}
		}
		// History can exhaust the propagated deadline before the local context timer fires.
		if ctx.Err() != nil || (status.Code(err) == codes.DeadlineExceeded && !time.Now().Before(deadline)) {
			if parent.Err() == nil {
				return result, nil
			}
			if err == nil {
				err = ctx.Err()
			}
		}
		if err == nil {
			continue
		}
		if err == io.EOF {
			err = status.Error(codes.Unavailable, "History follow ended without reconnect")
		}
		return TurnWaitResult{}, fmt.Errorf("follow Session: %w", err)
	}
}
