// Package readiness follows an exact Environment UID through the EnvironmentService watch.
package readiness

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Outcome string

const (
	Ready       Outcome = "ready"
	NotReady    Outcome = "not_ready"
	TargetGone  Outcome = "target_gone"
	SourceError Outcome = "source_error"
)

type Result struct {
	Outcome Outcome
	Last    *environmentpb.WatchEnvironmentResponse
	Err     error
}

type Watcher interface {
	WatchEnvironment(context.Context, *environmentpb.WatchEnvironmentRequest, ...grpc.CallOption) (grpc.ServerStreamingClient[environmentpb.WatchEnvironmentResponse], error)
}

// Wait stops at the first ready descriptor, the caller's deadline, or the source's
// terminal status. With a context that has no deadline it reads only the first snapshot.
func Wait(ctx context.Context, client Watcher, uid string) Result {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	deadline, bounded := ctx.Deadline()
	var result Result
	stream, err := client.WatchEnvironment(ctx, &environmentpb.WatchEnvironmentRequest{EnvironmentUid: uid})
	if err == nil {
		for {
			response, recvErr := stream.Recv()
			if recvErr != nil {
				err = recvErr
				break
			}
			descriptor := response.GetEnvironment()
			if descriptor == nil || descriptor.GetUid() != uid {
				result.Outcome = SourceError
				result.Err = status.Error(codes.Aborted, "WatchEnvironment returned an incomplete or different target")
				return result
			}
			result.Last = response
			if descriptor.GetObservedState().GetReadiness().GetState() == environmentpb.ReadinessState_READINESS_STATE_READY {
				result.Outcome = Ready
				return result
			}
			if !bounded {
				result.Outcome = NotReady
				return result
			}
		}
	}

	switch {
	case status.Code(err) == codes.NotFound:
		// The source uses NOT_FOUND for both missing and no longer visible UIDs.
		result.Outcome, result.Err = TargetGone, err
	case errors.Is(err, context.DeadlineExceeded) ||
		((status.Code(err) == codes.DeadlineExceeded || status.Code(err) == codes.Canceled) &&
			bounded && !time.Now().Before(deadline)):
		result.Outcome = NotReady
	default:
		if errors.Is(err, io.EOF) {
			err = status.Error(codes.Unavailable, "WatchEnvironment ended before readiness")
		} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			err = status.FromContextError(err).Err()
		}
		result.Outcome, result.Err = SourceError, err
	}
	return result
}
