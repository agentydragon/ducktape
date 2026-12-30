package protocol

import (
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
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

// Proto is the call as intent records store it.
func (call ToolInvocation) Proto() *intentrecord.ToolCall {
	return &intentrecord.ToolCall{
		Encoding: string(call.Encoding), CallId: call.CallID, Name: call.Name, Input: call.Input, SourceRecord: int64(call.SourceRecord),
	}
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
	return call.hasValidIDAndEncoding() && strings.TrimSpace(call.Name) != ""
}

func (call ToolInvocation) HasValidArchivedReference() bool {
	return call.hasValidIDAndEncoding() && call.SourceRecord > 0
}

func (call ToolInvocation) hasValidIDAndEncoding() bool {
	return (call.Encoding == ExecEncodingJSON || call.Encoding == ExecEncodingFreeform) && ValidCallID(call.CallID)
}

// ValidCallID enforces the same byte limit as sampler_tool_call before dispatch.
func ValidCallID(id string) bool {
	return len(id) <= 256 && strings.TrimSpace(id) != ""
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
