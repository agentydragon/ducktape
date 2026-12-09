package sessiondelegation

import (
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// rpcReadResult preserves the owning RPC's response and classifies read failures without exposing backend error detail.
func rpcReadResult(source string, response proto.Message, err error) (any, error) {
	if err == nil {
		return protoResult(response)
	}
	var kind action_servicepb.ExecutionErrorKind
	switch status.Code(err) {
	case codes.NotFound:
		kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND
	case codes.Unauthenticated, codes.PermissionDenied:
		kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED
	case codes.InvalidArgument, codes.OutOfRange:
		kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS
	default:
		return nil, readFailure(source, err)
	}
	return nil, refuse(kind, "%s read failed: %s", source, status.Code(err))
}
