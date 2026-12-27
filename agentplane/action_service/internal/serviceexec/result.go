package serviceexec

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type Refusal struct {
	Kind    action_servicepb.ExecutionErrorKind
	Message string
}

type OutcomeError struct {
	Outcome store.ExecutionOutcome
}

func (e *OutcomeError) Error() string { return "executor returned a terminal execution outcome" }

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

func ProtoEnvelope(field string, message proto.Message) (map[string]json.RawMessage, error) {
	result, err := ProtoResult(message)
	if err != nil {
		return nil, err
	}
	return map[string]json.RawMessage{field: result}, nil
}

// ReadFailure is safe to return as a failed Action because reads do not mutate backend state.
func ReadFailure(source string, err error) error {
	return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "%s read failed: %s", source, status.Convert(err).Code())
}

// WriteFailure distinguishes explicit backend refusals from transport/deadline errors whose mutation outcome is unknown.
func WriteFailure(source string, err error) error {
	converted := status.Convert(err)
	switch converted.Code() {
	case codes.InvalidArgument:
		return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS, "%s rejected the request", source)
	case codes.NotFound:
		return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_TARGET_NOT_FOUND, "%s could not find the requested resource", source)
	case codes.AlreadyExists:
		return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_ID_REUSED, "%s reports that a caller ID was used for different work", source)
	case codes.PermissionDenied, codes.Unauthenticated:
		return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_BACKEND_REFUSED, "%s refused the request", source)
	case codes.FailedPrecondition:
		return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED, "%s rejected the current resource state", source)
	case codes.ResourceExhausted:
		return Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CAPACITY_EXHAUSTED, "%s could not accept the request", source)
	default:
		return fmt.Errorf("%w: %s call outcome is unknown: %w", worker.ErrOutcomeUnknown, source, err)
	}
}

// RPCReadResult preserves the owning RPC's response and classifies read failures without exposing backend error detail.
func RPCReadResult(source string, response proto.Message, err error) (any, error) {
	if err == nil {
		return ProtoResult(response)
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
		return nil, ReadFailure(source, err)
	}
	return nil, Refuse(kind, "%s read failed: %s", source, status.Code(err))
}
