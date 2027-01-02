package responses

import (
	"bytes"
	"encoding/json"
	"fmt"
	"iter"
	"sort"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Context retains only native Responses records. Request-only items and adapter markers are not
// replayed from this context.
type Context struct {
	items        []Item
	recordOffset int
	tail         protocol.RecordTail[Item]
	calls        protocol.CallIndex
}

func (*Context) API() protocol.APIStyle { return protocol.APIStyleResponses }

func (state *Context) UnmarshalJSON(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return fmt.Errorf("Responses context must be an object: %w", protocol.ErrInvalid)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	for name := range fields {
		if name != "items" {
			return fmt.Errorf("unknown Responses context field %q: %w", name, protocol.ErrInvalid)
		}
	}
	rawItems, present := fields["items"]
	if !present {
		return fmt.Errorf("Responses context has no items field: %w", protocol.ErrInvalid)
	}
	var records []json.RawMessage
	if err := json.Unmarshal(rawItems, &records); err != nil {
		return fmt.Errorf("Responses context items: %w", err)
	}
	var decoded Context
	if err := decoded.AppendRecords(records); err != nil {
		return err
	}
	*state = decoded
	return nil
}

func (state Context) MarshalJSON() ([]byte, error) {
	if _, err := state.PendingCalls(); err != nil {
		return nil, err
	}
	type wire struct {
		Items []Item `json:"items"`
	}
	return json.Marshal(wire{Items: state.items})
}

func (state *Context) RecordCount() int { return len(state.items) }

func (state *Context) SetRecordOffset(offset int) error {
	if state.RecordCount() != 0 || offset < 0 {
		return protocol.ErrInvalid
	}
	state.recordOffset = offset
	return nil
}

func (state *Context) Clone() protocol.Context {
	clone := *state
	return &clone
}

func (state *Context) Records() ([]json.RawMessage, error) {
	return state.RecordsFrom(0)
}

func (state *Context) RecordsFrom(start int) ([]json.RawMessage, error) {
	if start < 0 || start > len(state.items) {
		return nil, protocol.ErrInvalid
	}
	records := make([]json.RawMessage, 0, len(state.items)-start)
	for _, item := range state.items[start:] {
		encoded, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		records = append(records, encoded)
	}
	return records, nil
}

func (state *Context) OriginAt(i int) protocol.RecordOrigin {
	if i < 0 || i >= len(state.items) {
		return protocol.RecordOrigin{}
	}
	return state.items[i].origin
}

func (state *Context) AppendRecords(records []json.RawMessage) error {
	return state.AppendContextRecords(protocol.ContextRecords(records, protocol.RecordOrigin{}))
}

func (state *Context) AppendContextRecords(records []protocol.ContextRecord) error {
	appended := make([]Item, 0, len(records))
	for index, sourced := range records {
		record := sourced.Native
		if len(bytes.TrimSpace(record)) == 0 || !bytes.HasPrefix(bytes.TrimSpace(record), []byte("{")) {
			return fmt.Errorf("Responses record %d must be an object: %w", index+1, protocol.ErrInvalid)
		}
		var item Item
		if err := json.Unmarshal(record, &item); err != nil {
			return fmt.Errorf("decode Responses record %d: %w", index+1, err)
		}
		if err := validateItem(item); err != nil {
			return fmt.Errorf("Responses record %d: %w", index+1, err)
		}
		item.origin = sourced.Origin
		appended = append(appended, item)
	}
	calls := state.calls
	if err := indexItems(&calls, appended, len(state.items), state.recordOffset); err != nil {
		return err
	}
	state.items = state.tail.Append(state.items, appended...)
	state.calls = calls
	return nil
}

func (state *Context) AppendUser(parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	return state.appendMessage(RoleUser, parts, origin)
}

func (state *Context) AppendNotice(parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	return state.appendMessage(RoleDeveloper, parts, origin)
}

func (state *Context) AddEnvironment(parts []protocol.ContentPart, afterCompaction bool, origin protocol.RecordOrigin) error {
	if !afterCompaction {
		return state.AppendUser(parts, origin)
	}
	// Codex rust-v0.162.1 core/src/compact.rs places canonical context before
	// the opaque item when the replacement contains no retained user message.
	prefix := &Context{recordOffset: state.recordOffset}
	if err := prefix.AppendUser(parts, origin); err != nil {
		return err
	}
	// Prepending changes source ordinals. Rebuild the index for the new context.
	if err := indexItems(&prefix.calls, state.items, len(prefix.items), prefix.recordOffset); err != nil {
		return err
	}
	prefix.items = prefix.tail.Append(prefix.items, state.items...)
	*state = *prefix
	return nil
}

func (state *Context) appendMessage(role Role, parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	item, err := messageFromParts(role, parts)
	if err != nil {
		return err
	}
	// Locally authored messages own their encoded content and cannot change tool-call links.
	item.origin = origin
	state.items = state.tail.Append(state.items, item)
	return nil
}

func messageFromParts(role Role, parts []protocol.ContentPart) (Item, error) {
	if len(parts) == 1 && parts[0].Type == "input_text" && len(parts[0].Raw) == 0 {
		return Message(role, parts[0].Text)
	}
	if parts == nil {
		parts = []protocol.ContentPart{}
	}
	content, err := json.Marshal(parts)
	if err != nil {
		return Item{}, err
	}
	return Item{Type: ItemMessage, Role: role, Content: content}, nil
}

func (*Context) ChangeEffort(string) error { return nil }

func (state *Context) AppendToolResult(call protocol.ToolInvocation, parts []protocol.ContentPart, _ bool, origin protocol.RecordOrigin) error {
	if !call.HasValidShape() {
		return fmt.Errorf("invalid tool invocation: %w", protocol.ErrInvalid)
	}
	known, err := state.FindCall(call.CallID)
	if err != nil {
		return err
	}
	if !call.MatchesRecord(known) {
		return fmt.Errorf("tool invocation provenance changed for %q: %w", call.CallID, protocol.ErrInvalid)
	}
	return state.appendOutput(call, parts, origin)
}

// SeedAnsweredCall admits repeated outputs whose already-answered call precedes
// the retained transcript. The caller verifies that provenance in storage.
func (state *Context) SeedAnsweredCall(call protocol.ToolInvocation) error {
	if !call.HasValidArchivedReference() {
		return protocol.ErrInvalid
	}
	reference := protocol.ToolInvocation{CallID: call.CallID, Encoding: call.Encoding, SourceRecord: call.SourceRecord}
	if !state.calls.SeedAnswered(reference) {
		return &protocol.UnknownEffectError{Reason: "duplicate tool call " + call.CallID}
	}
	return nil
}

func (state *Context) AppendArchivedOutput(call protocol.ToolInvocation, parts []protocol.ContentPart) error {
	candidate := *state
	known, answeredAt, exists := candidate.calls.Lookup(call.CallID)
	if !exists {
		if err := candidate.SeedAnsweredCall(call); err != nil {
			return err
		}
	} else if answeredAt >= 0 || known.Encoding != call.Encoding || known.SourceRecord != call.SourceRecord {
		return protocol.ErrInvalid
	}
	if err := candidate.appendOutput(call, parts, protocol.RecordOrigin{}); err != nil {
		return err
	}
	*state = candidate
	return nil
}

func toolOutputType(encoding protocol.ExecEncoding) ItemType {
	if encoding == protocol.ExecEncodingFreeform {
		return ItemCustomToolOutput
	}
	return ItemFunctionOutput
}

func (state *Context) appendOutput(call protocol.ToolInvocation, parts []protocol.ContentPart, origin protocol.RecordOrigin) error {
	item := Item{Type: toolOutputType(call.Encoding), CallID: call.CallID, Output: append([]protocol.ContentPart{}, parts...)}
	encoded, err := json.Marshal(item)
	if err != nil {
		return err
	}
	return state.AppendContextRecords([]protocol.ContextRecord{{Native: encoded, Origin: origin}})
}

// FindCall returns a call by ID even after its first output. Responses allows asynchronous
// notifications to append further output records for the same call.
func (state *Context) FindCall(callID string) (protocol.ToolInvocation, error) {
	return state.calls.Find(callID)
}

func (state *Context) CallsAfter(after int) iter.Seq[protocol.ToolInvocation] {
	return state.calls.CallsAfter(after)
}

func (state *Context) PendingCalls() ([]protocol.ToolInvocation, error) {
	return state.calls.Pending(), nil
}

func (state *Context) CheckSettled() error {
	pending, err := state.PendingCalls()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return nil
	}
	ids := make([]string, len(pending))
	for index, call := range pending {
		ids[index] = call.CallID
	}
	sort.Strings(ids)
	return &protocol.UnknownEffectError{Reason: fmt.Sprintf("unresolved tool calls %v", ids)}
}

func (state *Context) TurnComplete() bool {
	if len(state.items) == 0 || state.CheckSettled() != nil {
		return false
	}
	last := state.items[len(state.items)-1]
	return last.Type == ItemMessage && last.Role == RoleAssistant
}

func validateItem(item Item) error {
	switch item.Type {
	case ItemMessage, ItemReasoning, ItemCustomToolCall, ItemCustomToolOutput, ItemFunctionCall,
		ItemFunctionOutput, ItemCompaction:
	default:
		return fmt.Errorf("unsupported native Responses item type %q: %w", item.Type, protocol.ErrInvalid)
	}
	if _, isCall := item.ToolCall(); isCall && !item.HasValidToolCallShape() {
		return fmt.Errorf("malformed tool call: %w", protocol.ErrInvalid)
	}
	return nil
}

// Repeated outputs are allowed for asynchronous notifications. Keep the
// position of the first output so suffix projection can distinguish the two.
func indexItems(calls *protocol.CallIndex, items []Item, start, offset int) error {
	for i, item := range items {
		record := start + i + 1
		if call, ok := item.ToolCall(); ok {
			call.SourceRecord = offset + record
			if !calls.Add(call) {
				return &protocol.UnknownEffectError{Reason: "duplicate tool call " + call.CallID}
			}
			continue
		}
		if !item.IsToolOutput() {
			continue
		}
		call, _, exists := calls.Lookup(item.CallID)
		if !exists {
			return &protocol.UnknownEffectError{Reason: "orphan tool output " + item.CallID}
		}
		if item.Type != toolOutputType(call.Encoding) {
			return &protocol.UnknownEffectError{Reason: fmt.Sprintf("tool output %s does not match %s call %s", item.Type, call.Encoding, item.CallID)}
		}
		calls.Answer(item.CallID, record)
	}
	return nil
}

var _ protocol.Context = (*Context)(nil)
