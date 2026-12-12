package protocol

import (
	"slices"
	"strings"
)

// ToolInvocation is a provider-neutral projection of a model tool call. SourceRecord is the
// one-based position in the native conversation, so an adapter can answer the originating call
// without embedding provider-specific item types in the execution layer.
type ToolInvocation struct {
	Encoding     ExecEncoding `json:"encoding"`
	CallID       string       `json:"call_id"`
	Name         string       `json:"name"`
	Input        string       `json:"input"`
	SourceRecord int          `json:"source_record,omitempty"`
}

func FindToolCall(calls []ToolInvocation, callID string) (ToolInvocation, error) {
	for _, call := range calls {
		if call.CallID == callID {
			return call, nil
		}
	}
	return ToolInvocation{}, ErrMissing
}

// DeleteAnsweredCalls filters a freshly decoded slice in place, preserving call order.
func DeleteAnsweredCalls(calls []ToolInvocation, answered map[string]bool) []ToolInvocation {
	return slices.DeleteFunc(calls, func(call ToolInvocation) bool { return answered[call.CallID] })
}

// MatchesRecord checks a result against its native call. A result without
// a source position can use the position resolved by call ID.
func (call ToolInvocation) MatchesRecord(record ToolInvocation) bool {
	if call.SourceRecord == 0 {
		call.SourceRecord = record.SourceRecord
	}
	return call == record
}

func (call ToolInvocation) HasValidShape() bool {
	return (call.Encoding == ExecEncodingJSON || call.Encoding == ExecEncodingFreeform) &&
		strings.TrimSpace(call.CallID) != "" && strings.TrimSpace(call.Name) != ""
}

func (call ToolInvocation) IsConfiguredToolName(encoding ExecEncoding) bool {
	if encoding == ExecEncodingJSON {
		return call.Name == "exec"
	}
	return call.Name == "exec" || call.Name == "wait"
}

// IsModelTool checks the exact tool surface declared for this model route.
func (call ToolInvocation) IsModelTool(encoding ExecEncoding) bool {
	if encoding == ExecEncodingJSON {
		return call.Name == "exec" && call.Encoding == ExecEncodingJSON
	}
	return call.Name == "exec" && call.Encoding == ExecEncodingFreeform ||
		call.Name == "wait" && call.Encoding == ExecEncodingJSON
}
