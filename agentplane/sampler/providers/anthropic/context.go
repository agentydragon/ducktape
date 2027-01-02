package anthropic

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Context stores one native Messages API message per record. Messages are kept as raw
// JSON so provider-owned fields, content block boundaries, signatures, and usage survive replay.
type Context struct {
	messages      []protocol.ContextRecord
	recordOffset  int
	tail          protocol.RecordTail[protocol.ContextRecord]
	tools         toolIndex
	PendingEffort *string `json:"pending_effort,omitempty"`
}

func (*Context) API() protocol.APIStyle { return protocol.APIStyleAnthropicMessages }

func (c *Context) RecordCount() int { return len(c.messages) }

func (c *Context) SetRecordOffset(offset int) error {
	if c == nil || c.RecordCount() != 0 || offset < 0 {
		return protocol.ErrInvalid
	}
	c.recordOffset = offset
	return nil
}

func (c *Context) Clone() protocol.Context {
	clone := *c
	clone.PendingEffort = cloneString(c.PendingEffort)
	return &clone
}

func (c *Context) Records() ([]json.RawMessage, error) { return c.RecordsFrom(0) }

func (c *Context) RecordsFrom(start int) ([]json.RawMessage, error) {
	if c == nil {
		return nil, errors.New("nil Anthropic context")
	}
	if start < 0 || start > len(c.messages) {
		return nil, protocol.ErrInvalid
	}
	result := make([]json.RawMessage, len(c.messages)-start)
	for i, record := range c.messages[start:] {
		result[i] = slices.Clone(record.Native)
	}
	return result, nil
}

// WireMessages removes response-envelope metadata that belongs only in storage while preserving
// the native role, content block sequence, and per-message effort control sent to Anthropic.
func (c *Context) WireMessages() ([]json.RawMessage, error) {
	return c.ProjectRecords(0)
}

func (c *Context) ProjectRecords(start int) ([]json.RawMessage, error) {
	if _, err := c.PendingCalls(); err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("nil Anthropic context")
	}
	if start < 0 || start > len(c.messages) {
		return nil, protocol.ErrInvalid
	}
	result := make([]json.RawMessage, len(c.messages)-start)
	for i, record := range c.messages[start:] {
		encoded, err := wireRecord(record.Native)
		if err != nil {
			return nil, fmt.Errorf("encode Anthropic wire record %d: %w", i+1, err)
		}
		result[i] = encoded
	}
	return result, nil
}

// wireRecord is a stored message as a request carries it.
func wireRecord(record json.RawMessage) (json.RawMessage, error) {
	fields := messageFields(record)
	return json.Marshal(wireMessage{Role: fields["role"], Content: fields["content"], OutputConfig: fields["output_config"]})
}

func (c *Context) OriginAt(i int) protocol.RecordOrigin {
	if i < 0 || i >= len(c.messages) {
		return protocol.RecordOrigin{}
	}
	return c.messages[i].Origin
}

func (c *Context) AppendRecords(records []json.RawMessage) error {
	return c.AppendContextRecords(protocol.ContextRecords(records, protocol.RecordOrigin{}))
}

func (c *Context) AppendContextRecords(records []protocol.ContextRecord) error {
	if c == nil {
		return errors.New("nil Anthropic context")
	}
	tools := c.tools
	for i, record := range records {
		if err := tools.validate(messageFields(record.Native), len(c.messages)+i+1, c.recordOffset); err != nil {
			return fmt.Errorf("Anthropic record %d: %w", i+1, err)
		}
	}
	for _, record := range records {
		record.Native = slices.Clone(record.Native)
		c.messages = c.tail.Append(c.messages, record)
	}
	c.tools = tools
	return nil
}

func (c *Context) AppendUser(parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	if err := c.appendUserMessage(parts, origin); err != nil {
		return err
	}
	if c.PendingEffort != nil {
		return c.ChangeEffort(*c.PendingEffort)
	}
	return nil
}

// Recovery notices use the user role but leave deferred effort for the next authored input.
func (c *Context) AppendNotice(parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	return c.appendUserMessage(parts, origin)
}

func (c *Context) appendUserMessage(parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	if c == nil {
		return errors.New("nil Anthropic context")
	}
	blocks, err := anthropicParts(parts)
	if err != nil {
		return err
	}
	return c.appendInput(inputMessage{Role: RoleUser, Content: blocks}, origin)
}

func (c *Context) appendInput(message inputMessage, origin protocol.RecordOrigin) error {
	record, err := json.Marshal(message)
	if err != nil {
		return err
	}
	return c.AppendContextRecords([]protocol.ContextRecord{{Native: record, Origin: origin}})
}

func (c *Context) AddEnvironment(parts []protocol.ContentPart, _ bool, origin protocol.RecordOrigin) error {
	// Leave the signed summary and kept turns adjacent. Only authored user
	// input may activate deferred effort restoration.
	return c.AppendNotice(parts, origin)
}

func (c *Context) AppendToolResult(call protocol.ToolInvocation, parts []protocol.ContentPart, failed bool, origin protocol.RecordOrigin) error {
	if c == nil {
		return errors.New("nil Anthropic context")
	}
	found, err := c.FindCall(call.CallID)
	if err != nil {
		return err
	}
	if found != call {
		return fmt.Errorf("tool invocation provenance changed for %q", call.CallID)
	}
	if err := c.tools.checkResults(); err != nil {
		return err
	}
	_, answeredAt, _ := c.tools.calls.Lookup(call.CallID)
	if failed && answeredAt == 0 {
		// Keep is_error so the model gets an explicit failure even when the
		// output contains no error text. Messages requires text-only content
		// in that case; the original image stays in the tool evidence.
		var adapted []protocol.ContentPart
		for i, part := range parts {
			if part.Type == "input_image" {
				if adapted == nil {
					adapted = slices.Clone(parts)
				}
				adapted[i] = protocol.ContentPart{Type: "input_text", Text: "[Image omitted from failed tool result.]"}
			}
		}
		if adapted != nil {
			parts = adapted
		}
	}
	blocks, err := anthropicParts(parts)
	if err != nil {
		return err
	}
	if answeredAt != 0 {
		return c.appendAsyncOutput(call.CallID, blocks, origin)
	}
	return c.appendInput(inputMessage{Role: RoleUser, Content: []inputBlock{newToolResultBlock(call.CallID, blocks, failed)}}, origin)
}

func (c *Context) AppendArchivedOutput(call protocol.ToolInvocation, parts []protocol.ContentPart) error {
	if c == nil || call.Encoding != protocol.ExecEncodingJSON || !call.HasValidArchivedReference() {
		return protocol.ErrInvalid
	}
	if _, err := c.FindCall(call.CallID); !errors.Is(err, protocol.ErrMissing) {
		if err != nil {
			return err
		}
		return protocol.ErrInvalid
	}
	if err := c.tools.checkResults(); err != nil {
		return err
	}
	blocks, err := anthropicParts(parts)
	if err != nil {
		return err
	}
	return c.appendAsyncOutput(call.CallID, blocks, protocol.RecordOrigin{})
}

func (c *Context) appendAsyncOutput(id string, blocks []inputBlock, origin protocol.RecordOrigin) error {
	encoded, err := json.Marshal(blocks)
	if err != nil {
		return err
	}
	text := "Asynchronous output from exec call " + id + ":\n" + string(encoded)
	return c.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: text}}, origin)
}

func (c *Context) ChangeEffort(effort string) error {
	if c == nil {
		return errors.New("nil Anthropic context")
	}
	if strings.TrimSpace(effort) == "" {
		return errors.New("Anthropic effort must be non-empty")
	}
	control := inputMessage{Role: RoleSystem, Content: []inputBlock{}, OutputConfig: &OutputConfig{Effort: effort}}
	if err := c.appendInput(control, protocol.RecordOrigin{}); err != nil {
		return err
	}
	// An explicit effort change supersedes any compaction restoration not yet activated.
	c.PendingEffort = nil
	return nil
}

func anthropicContentBlocks(raw json.RawMessage) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		return nil, nil
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return nil, err
	}
	return blocks, nil
}

func (c *Context) FindCall(callID string) (protocol.ToolInvocation, error) {
	if c == nil {
		return protocol.ToolInvocation{}, errors.New("nil Anthropic context")
	}
	if c.tools.callError != nil {
		return protocol.ToolInvocation{}, c.tools.callError
	}
	return c.tools.calls.Find(callID)
}

func (c *Context) CallsAfter(after int) iter.Seq[protocol.ToolInvocation] {
	return c.tools.calls.CallsAfter(after)
}

func (c *Context) PendingCalls() ([]protocol.ToolInvocation, error) {
	if c == nil {
		return nil, errors.New("nil Anthropic context")
	}
	if c.tools.callError != nil {
		return nil, c.tools.callError
	}
	if err := c.tools.checkResults(); err != nil {
		return nil, err
	}
	return c.tools.calls.Pending(), nil
}

// Native append checks message shape. Cross-record checks are deferred until
// inspection, including results whose tool_use arrives in a later record.
type toolIndex struct {
	calls     protocol.CallIndex
	callError error
	unmatched []unmatchedResult
	tail      protocol.RecordTail[unmatchedResult]
}

type unmatchedResult struct {
	id     string
	record int
}

func (index *toolIndex) add(call protocol.ToolInvocation) {
	if !index.calls.Add(call) {
		if index.callError == nil {
			index.callError = fmt.Errorf("duplicate Anthropic tool call ID %q", call.CallID)
		}
		return
	}
	for i, result := range index.unmatched {
		if result.id == call.CallID {
			index.calls.Answer(call.CallID, result.record)
			index.unmatched = slices.Delete(slices.Clone(index.unmatched), i, i+1)
			index.tail = protocol.RecordTail[unmatchedResult]{}
			break
		}
	}
}

func (index toolIndex) checkResults() error {
	if len(index.unmatched) > 0 {
		return fmt.Errorf("invalid or duplicate Anthropic tool_result at record %d", index.unmatched[0].record)
	}
	return nil
}

func (c *Context) CheckSettled() error {
	calls, err := c.PendingCalls()
	if err != nil {
		return err
	}
	if len(calls) != 0 {
		ids := make([]string, len(calls))
		for index, call := range calls {
			ids[index] = call.CallID
		}
		slices.Sort(ids)
		return &protocol.UnknownEffectError{Reason: fmt.Sprintf("unresolved Anthropic tool calls %v", ids)}
	}
	return nil
}

func (c *Context) TurnComplete() bool {
	if c == nil || len(c.messages) == 0 {
		return false
	}
	var message struct {
		Role       Role       `json:"role"`
		StopReason StopReason `json:"stop_reason"`
	}
	if json.Unmarshal(c.messages[len(c.messages)-1].Native, &message) != nil {
		return false
	}
	return message.Role == RoleAssistant && message.StopReason == StopEndTurn
}

func (c *Context) MarshalJSON() ([]byte, error) {
	if c == nil {
		return []byte("null"), nil
	}
	messages, err := c.Records()
	if err != nil {
		return nil, err
	}
	if c.PendingEffort != nil && strings.TrimSpace(*c.PendingEffort) == "" {
		return nil, errors.New("Anthropic pending effort must be non-empty")
	}
	return json.Marshal(struct {
		Messages      []json.RawMessage `json:"messages"`
		PendingEffort *string           `json:"pending_effort,omitempty"`
	}{Messages: messages, PendingEffort: c.PendingEffort})
}

func (c *Context) UnmarshalJSON(data []byte) error {
	if c == nil {
		return errors.New("nil Anthropic context")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("Anthropic context must be an object")
	}
	for key := range fields {
		if key != "messages" && key != "pending_effort" {
			return fmt.Errorf("unknown Anthropic context field %q", key)
		}
	}
	var messages []json.RawMessage
	if encoded, ok := fields["messages"]; ok {
		if err := json.Unmarshal(encoded, &messages); err != nil {
			return fmt.Errorf("Anthropic context messages: %w", err)
		}
	} else {
		return errors.New("Anthropic context has no messages field")
	}
	var pending *string
	if encoded, ok := fields["pending_effort"]; ok {
		var effort string
		if err := json.Unmarshal(encoded, &effort); err != nil {
			return fmt.Errorf("Anthropic pending effort: %w", err)
		}
		if strings.TrimSpace(effort) == "" {
			return errors.New("Anthropic pending effort must be non-empty")
		}
		pending = &effort
	}
	decoded := Context{PendingEffort: pending}
	if err := decoded.AppendRecords(messages); err != nil {
		return err
	}
	*c = decoded
	return nil
}

func (tools *toolIndex) validate(fields map[string]json.RawMessage, record, offset int) error {
	if fields == nil {
		return errors.New("message must be an object")
	}
	var role Role
	if err := json.Unmarshal(fields["role"], &role); err != nil {
		return errors.New("message role is required")
	}
	switch role {
	case RoleUser, RoleAssistant:
		if len(fields["content"]) == 0 || bytes.Equal(bytes.TrimSpace(fields["content"]), []byte("null")) {
			return errors.New("message content is required")
		}
		blocks, err := anthropicContentBlocks(fields["content"])
		if err != nil {
			return fmt.Errorf("invalid content blocks: %w", err)
		}
		for index, blockRaw := range blocks {
			var block map[string]json.RawMessage
			if err := json.Unmarshal(blockRaw, &block); err != nil || block == nil {
				return fmt.Errorf("content block %d must be an object", index+1)
			}
			kind := blockTypeOf(block)
			switch kind {
			case BlockText:
				if _, ok := block["text"]; !ok {
					return fmt.Errorf("content block %d text block has no text", index+1)
				}
			case BlockImage:
				if role != RoleUser {
					return fmt.Errorf("content block %d image is only valid on a user message", index+1)
				}
			case BlockToolUse:
				if role != RoleAssistant || !protocol.ValidCallID(rawString(block, "id")) || rawString(block, "name") == "" {
					return fmt.Errorf("content block %d has invalid tool_use identity", index+1)
				}
				var input map[string]json.RawMessage
				if err := json.Unmarshal(block["input"], &input); err != nil || input == nil {
					return fmt.Errorf("content block %d tool_use input must be an object", index+1)
				}
				tools.add(protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, CallID: rawString(block, "id"), Name: rawString(block, "name"), Input: string(bytes.TrimSpace(block["input"])), SourceRecord: offset + record})
			case BlockToolResult:
				if role != RoleUser || rawString(block, "tool_use_id") == "" || len(block["content"]) == 0 {
					return fmt.Errorf("content block %d has invalid tool_result", index+1)
				}
				id := rawString(block, "tool_use_id")
				if !tools.calls.Answer(id, record) {
					tools.unmatched = tools.tail.Append(tools.unmatched, unmatchedResult{id, record})
				}
			case BlockThinking:
				if role != RoleAssistant || rawString(block, "signature") == "" {
					return fmt.Errorf("content block %d has invalid or unsigned thinking", index+1)
				}
			case BlockRedactedThinking:
				if role != RoleAssistant {
					return fmt.Errorf("content block %d redacted thinking is only valid on an assistant message", index+1)
				}
			case BlockCompaction:
				if role != RoleAssistant || rawString(block, "content") == "" || rawString(block, "signature") == "" {
					return fmt.Errorf("content block %d has invalid or unsigned compaction", index+1)
				}
			default:
				return fmt.Errorf("content block %d has unsupported Anthropic type %q", index+1, kind)
			}
		}
	case RoleSystem:
		var content []json.RawMessage
		if err := json.Unmarshal(fields["content"], &content); err != nil || len(content) != 0 {
			return errors.New("system effort control must have empty content")
		}
		var outputConfig map[string]json.RawMessage
		if err := json.Unmarshal(fields["output_config"], &outputConfig); err != nil || rawString(outputConfig, "effort") == "" {
			return errors.New("system effort control requires output_config.effort")
		}
	default:
		return fmt.Errorf("unsupported message role %q", role)
	}
	return nil
}
