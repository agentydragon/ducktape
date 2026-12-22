package store

import (
	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"google.golang.org/protobuf/proto"
)

func validateExecutionError(e *action_servicepb.ExecutionError) error {
	if e == nil {
		return nil
	}
	if _, known := action_servicepb.ExecutionErrorKind_name[int32(e.Kind)]; !known || e.Kind == action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNSPECIFIED || e.Kind == action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN {
		return invalid("an execution error names a kind it can store, not %v", e.GetKind())
	}
	if e.GetMcpUnavailable() != nil && e.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_MCP_UNAVAILABLE {
		return invalid("MCP diagnostics belong to an mcp_unavailable error, not %v", e.GetKind())
	}
	return nil
}

func encodeExecutionError(e *action_servicepb.ExecutionError) ([]byte, error) {
	if e == nil {
		return nil, nil
	}
	return proto.Marshal(e)
}

func decodeExecutionError(data []byte) (*action_servicepb.ExecutionError, error) {
	if data == nil {
		return nil, nil
	}
	e := new(action_servicepb.ExecutionError)
	if err := proto.Unmarshal(data, e); err != nil {
		return nil, err
	}
	return e, nil
}
