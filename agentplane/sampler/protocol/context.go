package protocol

import (
	"encoding/json"
	"iter"
)

type APIStyle string

const (
	APIStyleResponses         APIStyle = "responses"
	APIStyleChatCompletions   APIStyle = "chat_completions"
	APIStyleAnthropicMessages APIStyle = "anthropic_messages"
)

// DisplayName names the wire API in user-visible failure reasons. The endpoint may be a proxy, so
// it names the API rather than a vendor.
func (s APIStyle) DisplayName() string {
	switch s {
	case APIStyleResponses:
		return "Responses API"
	case APIStyleChatCompletions:
		return "Chat Completions API"
	case APIStyleAnthropicMessages:
		return "Anthropic Messages API"
	}
	return string(s)
}

type ExecEncoding string

const (
	ExecEncodingFreeform ExecEncoding = "freeform"
	ExecEncodingJSON     ExecEncoding = "json"
)

type Context interface {
	json.Marshaler
	API() APIStyle
	Records() ([]json.RawMessage, error)
	RecordsFrom(int) ([]json.RawMessage, error)
	RecordCount() int
	// SetRecordOffset sets the number of preceding transcript records for an empty context.
	// The offset affects ToolInvocation.SourceRecord. Record access remains local.
	SetRecordOffset(int) error
	OriginAt(int) RecordOrigin
	Clone() Context
	AppendRecords([]json.RawMessage) error
	AppendContextRecords([]ContextRecord) error
	AppendUser([]ContentPart, RecordOrigin) error
	AppendNotice([]ContentPart, RecordOrigin) error
	// AddEnvironment places a rendered environment update in native context.
	// afterCompaction is true only for a newly validated replacement.
	AddEnvironment(parts []ContentPart, afterCompaction bool, origin RecordOrigin) error
	AppendToolResult(call ToolInvocation, parts []ContentPart, failed bool, origin RecordOrigin) error
	// AppendArchivedOutput records an asynchronous result for a call that the caller
	// verified was answered before the retained records. Only its ID, encoding and position are required.
	AppendArchivedOutput(ToolInvocation, []ContentPart) error
	ChangeEffort(string) error
	PendingCalls() ([]ToolInvocation, error)
	// CallsAfter iterates retained calls with an absolute source ordinal greater than the argument, including answered calls.
	CallsAfter(int) iter.Seq[ToolInvocation]
	FindCall(string) (ToolInvocation, error)
	CheckSettled() error
	TurnComplete() bool
}

type RecordOriginKind string

const (
	RecordOriginUnknown           RecordOriginKind = ""
	RecordOriginEnvironment       RecordOriginKind = "environment"
	RecordOriginExecutionSnapshot RecordOriginKind = "execution_snapshot"
	RecordOriginUserInput         RecordOriginKind = "user_input"
	RecordOriginProviderResult    RecordOriginKind = "provider_result"
	RecordOriginToolResult        RecordOriginKind = "tool_result"
	RecordOriginCompaction        RecordOriginKind = "compaction"
)

type RecordOriginProjection string

const (
	RecordProjectionTruncated       RecordOriginProjection = "truncated"
	RecordProjectionEnvironmentDiff RecordOriginProjection = "environment_diff"
)

// RecordOrigin identifies the sampler object or event represented by a record.
// SourceID references an existing command or intent, as determined by Kind.
// ObjectID instead references an immutable sampler content object.
type RecordOrigin struct {
	Kind       RecordOriginKind       `json:"kind"`
	SourceID   string                 `json:"source_id,omitempty"`
	ObjectID   string                 `json:"object_id,omitempty"`
	Projection RecordOriginProjection `json:"projection,omitempty"`
}

// ContextRecord couples a native record to its source. Provider request codecs
// only receive the native record.
type ContextRecord struct {
	Native json.RawMessage
	Origin RecordOrigin
}

func ContextRecords(records []json.RawMessage, origin RecordOrigin) []ContextRecord {
	out := make([]ContextRecord, len(records))
	for i, native := range records {
		out[i] = ContextRecord{Native: native, Origin: origin}
	}
	return out
}

type SessionAttribution struct {
	SessionID string
	ThreadID  string
	TurnID    string
}
