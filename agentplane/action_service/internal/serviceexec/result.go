package serviceexec

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type Refusal struct {
	Kind    action_servicepb.ExecutionErrorKind
	Message string
}

func (r *Refusal) Error() string { return r.Message }

func Refuse(kind action_servicepb.ExecutionErrorKind, format string, args ...any) error {
	return &Refusal{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

func ProtoResult(message proto.Message) (json.RawMessage, error) {
	if message == nil || !message.ProtoReflect().IsValid() {
		return nil, errors.New("backend returned no result message")
	}
	return protojson.MarshalOptions{UseProtoNames: true}.Marshal(message)
}

// ReadFailure is safe to return as a failed Action because reads do not mutate backend state.
func ReadFailure(source string, err error) error {
	return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "%s read failed: %s", source, status.Convert(err).Code())
}

// rpcReadFailure classifies read failures without exposing backend error detail.
func rpcReadFailure(source string, err error) error {
	var kind action_servicepb.ExecutionErrorKind
	switch status.Code(err) {
	case codes.NotFound:
		kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND
	case codes.Unauthenticated, codes.PermissionDenied:
		kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED
	case codes.InvalidArgument, codes.OutOfRange:
		kind = action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS
	default:
		return ReadFailure(source, err)
	}
	return Refuse(kind, "%s read failed: %s", source, status.Code(err))
}
