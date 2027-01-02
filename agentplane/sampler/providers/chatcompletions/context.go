package chatcompletions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"iter"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type function struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type toolCall struct {
	ID       string   `json:"id,omitempty"`
	Type     string   `json:"type,omitempty"`
	Function function `json:"function"`
}

// Role is a Chat Completions message role.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

type message struct {
	Origin protocol.RecordOrigin `json:"-"`
	Role   Role                  `json:"role"`
	// Older stored handoffs may have this marker without a typed origin. Provider requests omit it.
	// CLEANUP(added 2026-12-31): After the last marker writer is gone, remove this fallback
	// once the retained-record census finds no records that rely on the marker, or an approved
	// compatibility cut retires those records.
	CompactionGenerated bool       `json:"sampler_compaction_summary,omitempty"`
	Content             string     `json:"content,omitempty"`
	Reasoning           string     `json:"reasoning_content,omitempty"`
	ToolCalls           []toolCall `json:"tool_calls,omitempty"`
	ToolID              string     `json:"tool_call_id,omitempty"`
	// Keep inline tool images in native history even on text-only routes so a
	// later image-capable route can replay them. Project them only on such routes.
	ToolContent []toolContentPart `json:"sampler_tool_content,omitempty"`
}

type toolContentPart struct {
	Type     string     `json:"type"`
	Text     *string    `json:"text,omitempty"`
	ImageURL *toolImage `json:"image_url,omitempty"`
}

type toolImage struct {
	URL string `json:"url"`
}

// Chat Completions requires content for system, user and tool messages, even when empty.
func (m message) MarshalJSON() ([]byte, error) {
	type wire message
	if m.Role == RoleAssistant && len(m.ToolCalls) != 0 && m.Content == "" {
		return json.Marshal(wire(m))
	}
	return json.Marshal(struct {
		wire
		Content string `json:"content"`
	}{wire(m), m.Content})
}

type Context struct {
	messages     []message
	recordOffset int
	tail         protocol.RecordTail[message]
	calls        protocol.CallIndex
	invalid      bool
}

var _ protocol.Context = (*Context)(nil)

func (*Context) API() protocol.APIStyle    { return protocol.APIStyleChatCompletions }
func (*Context) ChangeEffort(string) error { return nil }

func (c *Context) MarshalJSON() ([]byte, error) { return json.Marshal(c.messages) }
func (c *Context) RecordCount() int             { return len(c.messages) }
func (c *Context) SetRecordOffset(offset int) error {
	if c.RecordCount() != 0 || offset < 0 {
		return protocol.ErrInvalid
	}
	c.recordOffset = offset
	return nil
}

func (c *Context) Clone() protocol.Context {
	clone := *c
	return &clone
}
func (c *Context) Records() ([]json.RawMessage, error) { return c.RecordsFrom(0) }

func (c *Context) RecordsFrom(start int) ([]json.RawMessage, error) {
	return c.recordsFrom(start, false, false)
}

func (c *Context) ProjectRecords(start int, toolResultImages bool) ([]json.RawMessage, error) {
	return c.recordsFrom(start, true, toolResultImages)
}

func (c *Context) recordsFrom(start int, project, toolResultImages bool) ([]json.RawMessage, error) {
	if start < 0 || start > len(c.messages) {
		return nil, protocol.ErrInvalid
	}
	records := make([]json.RawMessage, 0, len(c.messages)-start)
	for _, m := range c.messages[start:] {
		var record any = m
		if project {
			parts := m.ToolContent
			m.CompactionGenerated = false
			m.ToolContent = nil
			record = m
			if toolResultImages && len(parts) != 0 {
				type wire message
				record = struct {
					wire
					Content []toolContentPart `json:"content"`
				}{wire(m), parts}
			}
		}
		raw, err := json.Marshal(record)
		if err != nil {
			return nil, err
		}
		records = append(records, raw)
	}
	return records, nil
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
	candidate := make([]message, 0, len(records))
	for _, raw := range records {
		var m message
		if err := json.Unmarshal(raw.Native, &m); err != nil {
			return err
		}
		m.Origin = raw.Origin
		candidate = append(candidate, m)
	}
	if c.invalid {
		return protocol.ErrInvalid
	}
	calls := c.calls
	if err := inspect(&calls, candidate, len(c.messages), c.recordOffset); err != nil {
		return err
	}
	c.calls = calls
	c.messages = c.tail.Append(c.messages, candidate...)
	return nil
}

func (c *Context) AppendUser(parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	return c.appendText(RoleUser, parts, origin)
}

func (c *Context) AppendNotice(parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	return c.appendText(RoleSystem, parts, origin)
}

func (c *Context) AddEnvironment(parts []protocol.ContentPart, _ bool, origin protocol.RecordOrigin) error {
	return c.AppendNotice(parts, origin)
}

func (c *Context) appendText(role Role, parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	text, err := textParts(parts)
	if err != nil {
		return err
	}
	// Plain text insertion has historically deferred the unmatched tool
	// check until the next inspection of the conversation.
	c.invalid = c.invalid || c.calls.HasPending()
	c.messages = c.tail.Append(c.messages, message{Role: role, Content: text, Origin: origin})
	return nil
}

func textParts(parts []protocol.ContentPart) (string, error) {
	text := make([]string, 0, len(parts))
	for _, part := range parts {
		if part.Type != "input_text" {
			return "", fmt.Errorf("Chat Completions does not support %q content: %w", part.Type, protocol.ErrInvalid)
		}
		text = append(text, part.Text)
	}
	return strings.Join(text, "\n"), nil
}

func (c *Context) AppendToolResult(call protocol.ToolInvocation, parts []protocol.ContentPart, _ bool, origin protocol.RecordOrigin) error {
	if c.invalid {
		return protocol.ErrInvalid
	}
	known, answeredAt, ok := c.calls.Lookup(call.CallID)
	if !ok {
		return protocol.ErrMissing
	}
	if !call.MatchesRecord(known) {
		return protocol.ErrInvalid
	}
	if answeredAt != 0 {
		return c.appendAsyncOutput(call.CallID, parts, origin)
	}
	c.calls.Answer(call.CallID, len(c.messages)+1)
	c.messages = c.tail.Append(c.messages, message{
		Origin: origin, Role: RoleTool, ToolID: call.CallID,
		Content: toolResultText(parts), ToolContent: toolResultImages(parts),
	})
	return nil
}

func toolResultImages(parts []protocol.ContentPart) []toolContentPart {
	var image bool
	for _, part := range parts {
		image = image || part.Type == "input_image"
	}
	if !image {
		return nil
	}
	out := make([]toolContentPart, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case "input_text":
			out = append(out, toolContentPart{Type: "text", Text: new(part.Text)})
		case "input_image":
			var source struct {
				URL string `json:"image_url"`
			}
			if json.Unmarshal(part.Raw, &source) != nil || !strings.HasPrefix(source.URL, "data:image/") {
				return nil
			}
			out = append(out, toolContentPart{Type: "image_url", ImageURL: &toolImage{URL: source.URL}})
		default:
			return nil
		}
	}
	return out
}

func (c *Context) AppendArchivedOutput(call protocol.ToolInvocation, parts []protocol.ContentPart) error {
	if c.invalid || call.Encoding != protocol.ExecEncodingJSON || !call.HasValidArchivedReference() {
		return protocol.ErrInvalid
	}
	if _, _, exists := c.calls.Lookup(call.CallID); exists {
		return protocol.ErrInvalid
	}
	return c.appendAsyncOutput(call.CallID, parts, protocol.RecordOrigin{})
}

func (c *Context) appendAsyncOutput(id string, parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	// Chat Completions permits one tool result per call in the preceding assistant message.
	c.invalid = c.calls.HasPending()
	c.messages = c.tail.Append(c.messages, message{Origin: origin, Role: RoleSystem, Content: "Asynchronous output from exec call " + id + ":\n" + toolResultText(parts)})
	return nil
}

func toolResultText(parts []protocol.ContentPart) string {
	text, err := textParts(parts)
	if err != nil {
		return "Tool returned content that this text-only Chat Completions route cannot display."
	}
	return text
}

func (c *Context) FindCall(id string) (protocol.ToolInvocation, error) {
	if c.invalid {
		return protocol.ToolInvocation{}, protocol.ErrInvalid
	}
	return c.calls.Find(id)
}

func (c *Context) CallsAfter(after int) iter.Seq[protocol.ToolInvocation] {
	return c.calls.CallsAfter(after)
}

func (c *Context) PendingCalls() ([]protocol.ToolInvocation, error) {
	if c.invalid {
		return nil, protocol.ErrInvalid
	}
	return c.calls.Pending(), nil
}

func (c *Context) CheckSettled() error {
	calls, err := c.PendingCalls()
	if err != nil {
		return err
	}
	if len(calls) != 0 {
		return &protocol.UnknownEffectError{Reason: "unresolved Chat Completions tool calls"}
	}
	return nil
}

func (c *Context) TurnComplete() bool {
	if len(c.messages) == 0 {
		return false
	}
	last := c.messages[len(c.messages)-1]
	return last.Role == RoleAssistant && len(last.ToolCalls) == 0 && !last.isCompactionHandoff()
}

func inspect(calls *protocol.CallIndex, messages []message, start, offset int) error {
	for i, m := range messages {
		switch m.Role {
		case RoleSystem, RoleUser, RoleAssistant:
			if calls.HasPending() || m.ToolID != "" || len(m.ToolContent) != 0 || m.Role != RoleAssistant && (len(m.ToolCalls) != 0 || m.Reasoning != "") {
				return protocol.ErrInvalid
			}
			for _, tool := range m.ToolCalls {
				call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, CallID: tool.ID, Name: tool.Function.Name, Input: tool.Function.Arguments, SourceRecord: offset + start + i + 1}
				args := bytes.TrimSpace([]byte(call.Input))
				if !call.HasValidShape() || tool.Type != "function" || !bytes.HasPrefix(args, []byte("{")) || !json.Valid(args) {
					return fmt.Errorf("invalid Chat Completions tool call %q: %w", tool.ID, protocol.ErrInvalid)
				}
				if !calls.Add(call) {
					return &protocol.UnknownEffectError{Reason: "duplicate tool call " + call.CallID}
				}
			}
		case RoleTool:
			if len(m.ToolCalls) != 0 || m.Reasoning != "" || !calls.Answer(m.ToolID, start+i+1) {
				return &protocol.UnknownEffectError{Reason: "unmatched Chat Completions tool result " + m.ToolID}
			}
		default:
			return protocol.ErrInvalid
		}
	}
	return nil
}
