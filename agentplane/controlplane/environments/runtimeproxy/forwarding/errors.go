package forwarding

import (
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func Unavailable(err error) error {
	if err == nil {
		return nil
	}
	if rpcStatus, ok := status.FromError(err); ok && rpcStatus.Code() != codes.Unknown {
		return err
	}
	return status.Error(codes.Unavailable, "Environment or Environment Runtime routing is unavailable")
}

type executionEnvironmentUnavailableError struct {
	state executorpb.ExecutionEnvironmentFailure_State
	code  codes.Code
	msg   string
}

func (e *executionEnvironmentUnavailableError) Error() string { return e.msg }

func (e *executionEnvironmentUnavailableError) GRPCStatus() *status.Status {
	return status.New(e.code, e.msg)
}

func EnvironmentUnavailable(state executorpb.ExecutionEnvironmentFailure_State) error {
	switch state {
	case executorpb.ExecutionEnvironmentFailure_STATE_SUSPENDED:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.Unavailable, msg: "Environment is suspended or suspending",
		}
	case executorpb.ExecutionEnvironmentFailure_STATE_STARTING:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.Unavailable, msg: "Environment is starting",
		}
	case executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.Unavailable, msg: "Environment workload is not ready",
		}
	case executorpb.ExecutionEnvironmentFailure_STATE_QUIESCING:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.FailedPrecondition, msg: "Environment Runtime or Environment state refused the request",
		}
	case executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE:
		return &executionEnvironmentUnavailableError{
			state: state, code: codes.Unavailable, msg: "Environment Runtime control route is unavailable",
		}
	default:
		return nil
	}
}
