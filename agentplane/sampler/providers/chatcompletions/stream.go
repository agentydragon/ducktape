package chatcompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

const Path = "/v1/chat/completions"

func Headers() map[string]string { return map[string]string{"content-type": "application/json"} }

type Result struct {
	Record        json.RawMessage
	Audit         Audit
	ContextTokens *int
}

// FinishReason is a choice's `finish_reason`; empty until the provider sends one.
type FinishReason string

const (
	FinishStop          FinishReason = "stop"
	FinishToolCalls     FinishReason = "tool_calls"
	FinishLength        FinishReason = "length"
	FinishContentFilter FinishReason = "content_filter"
)

type Audit struct {
	ID           string
	FinishReason FinishReason
	Usage        json.RawMessage
}

// Proto is the stored result of a Chat Completions sampling or compaction intent.
func (audit Audit) Proto() *intentrecord.ChatCompletionsResult {
	return &intentrecord.ChatCompletionsResult{Id: audit.ID, FinishReason: string(audit.FinishReason), Usage: audit.Usage}
}

type chunk struct {
	ID      string          `json:"id"`
	Error   json.RawMessage `json:"error"`
	Usage   json.RawMessage `json:"usage"`
	Choices []struct {
		Index        int          `json:"index"`
		FinishReason FinishReason `json:"finish_reason"`
		Delta        struct {
			Role    Role   `json:"role"`
			Content string `json:"content"`
			// TODO: Only plain reasoning_content is kept. Support opaque reasoning that some
			//   Chat Completions-compatible providers return (Gemini thought signatures,
			//   OpenRouter reasoning_details) if a route ever uses such a provider.
			Reasoning string          `json:"reasoning_content"`
			Refusal   string          `json:"refusal"`
			ToolCalls []toolCallDelta `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

type toolCallDelta struct {
	Index *int `json:"index"`
	toolCall
}

type streamedCall struct {
	id, kind        string
	name, arguments strings.Builder
}

type frame struct {
	Data  json.RawMessage `json:"data,omitempty"`
	Done  bool            `json:"done,omitempty"`
	usage json.RawMessage
}

func (frame) Kind() eventpb.ExecutionProgress_Kind { return eventpb.ExecutionProgress_KIND_PROVIDER }

func Sample(ctx context.Context, client *http.Client, baseURL, authorization string, body []byte, evidence protocol.EvidenceSink, attribution map[string]string, compaction bool, hooks protocol.ProviderHooks) (*Result, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+Path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for name, value := range Headers() {
		request.Header.Set(name, value)
	}
	for name, value := range attribution {
		request.Header.Set(name, value)
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := providerio.Do(client, request, "x-request-id", evidence, hooks)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, providerio.ProviderStatusError(ctx, response, protocol.APIStyleChatCompletions, "x-request-id", 1<<20)
	}
	return readStream(ctx, response.Body, evidence, compaction, hooks)
}

type stream struct {
	compaction    bool
	audit         Audit
	text          streamedText
	reasoning     streamedText
	refusal       strings.Builder
	calls         []*streamedCall
	contextTokens *int
}

type streamedText struct {
	id      string
	content strings.Builder
}

func (item *streamedText) appendDelta(events []*eventpb.Event, responseID string, kind eventpb.ItemKind, delta string) []*eventpb.Event {
	if delta == "" {
		return events
	}
	if item.content.Len() == 0 {
		item.id = responseID
		if kind == eventpb.ItemKind_ITEM_KIND_REASONING {
			item.id += "#reasoning"
		}
		events = append(events, startItem(item.id, kind, ""))
	}
	item.content.WriteString(delta)
	return append(events, &eventpb.Event{Observation: &eventpb.Event_TextDelta{
		TextDelta: &eventpb.TextDelta{ItemId: item.id, Text: protocol.DisplayText(delta)},
	}})
}

func (item *streamedText) complete(events []*eventpb.Event) []*eventpb.Event {
	if item.content.Len() == 0 {
		return events
	}
	return append(events, &eventpb.Event{Observation: &eventpb.Event_ItemCompleted{
		ItemCompleted: &eventpb.ItemCompleted{ItemId: item.id, Outcome: &eventpb.ItemCompleted_Text{Text: protocol.DisplayText(item.content.String())}},
	}})
}

func readStream(ctx context.Context, reader io.Reader, evidence protocol.EvidenceSink, compaction bool, hooks protocol.ProviderHooks) (*Result, error) {
	state := stream{compaction: compaction}
	var result *Result
	dispatch := func(data string, batch *providerio.Batch) error {
		if data == "[DONE]" {
			var err error
			result, err = state.finish(ctx, batch)
			if err != nil {
				return err
			}
			return providerio.ErrComplete
		}
		return state.consume([]byte(data), batch)
	}
	err := providerio.ReadSSE(ctx, reader, evidence, hooks, protocol.APIStyleChatCompletions, dispatch)
	if err == io.EOF {
		return nil, &protocol.ProviderFailure{Kind: protocol.ProviderFailureTruncated, Message: "Chat Completions stream ended before [DONE]"}
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *stream) consume(raw json.RawMessage, batch *providerio.Batch) error {
	var c chunk
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) || json.Unmarshal(raw, &c) != nil {
		return malformed("invalid streamed JSON object")
	}
	var observations []*eventpb.Event
	if len(c.Error) > 0 && string(c.Error) != "null" {
		s.record(batch, frame{Data: raw}, false, nil)
		message := "The Chat Completions API reported a stream error"
		if summary := providerio.ErrorSummary(c.Error); summary != "" {
			message += ": " + summary
		}
		kind := providerio.ErrorKind(c.Error)
		if kind == "" {
			kind = protocol.ProviderFailureRejected
		}
		return &protocol.ProviderFailure{Kind: kind, Message: message}
	}
	if !mergeStable(&s.audit.ID, c.ID) {
		return malformed("response ID changed mid-stream")
	}
	if len(c.Usage) > 0 && string(c.Usage) != "null" {
		var usage struct {
			TotalTokens *int `json:"total_tokens"`
		}
		if err := json.Unmarshal(c.Usage, &usage); err != nil {
			return malformed("invalid usage")
		}
		if usage.TotalTokens != nil && *usage.TotalTokens >= 0 {
			s.contextTokens = usage.TotalTokens
		}
		s.audit.Usage = c.Usage
	}
	semanticProgress := false
	if len(c.Choices) > 0 {
		if len(c.Choices) != 1 || c.Choices[0].Index != 0 {
			return malformed("unexpected choice")
		}
		if s.audit.FinishReason != "" {
			if !isTrailingUsageChoice(raw, c.Usage) {
				return malformed("unexpected choice")
			}
			s.record(batch, frame{Data: raw}, false, nil)
			return nil
		}
		choice := c.Choices[0]
		d := choice.Delta
		if s.audit.ID == "" || (d.Role != "" && d.Role != RoleAssistant) {
			return malformed("missing response ID or invalid role")
		}
		observations = s.reasoning.appendDelta(observations, s.audit.ID, eventpb.ItemKind_ITEM_KIND_REASONING, d.Reasoning)
		observations = s.text.appendDelta(observations, s.audit.ID, eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT, d.Content)
		s.refusal.WriteString(d.Refusal)
		for _, fragment := range d.ToolCalls {
			if err := s.appendToolDelta(fragment); err != nil {
				return err
			}
		}
		s.audit.FinishReason = choice.FinishReason
		semanticProgress = d.Content != "" || d.Reasoning != "" || d.Refusal != "" || len(d.ToolCalls) > 0 || choice.FinishReason != ""
	}
	s.record(batch, frame{Data: raw, usage: c.Usage}, semanticProgress, observations)
	return nil
}

// LiteLLM can attach a usage-only chunk to an empty choice after the finish
// marker. Reject any unknown choice or delta fields so that later content is
// never silently discarded.
func isTrailingUsageChoice(raw, usage json.RawMessage) bool {
	if len(usage) == 0 || bytes.Equal(bytes.TrimSpace(usage), []byte("null")) {
		return false
	}
	var body struct {
		Choices []map[string]json.RawMessage `json:"choices"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Choices) != 1 {
		return false
	}
	choice := body.Choices[0]
	if !bytes.Equal(bytes.TrimSpace(choice["index"]), []byte("0")) {
		return false
	}
	for key := range choice {
		if key != "index" && key != "delta" && key != "finish_reason" {
			return false
		}
	}
	if finish, ok := choice["finish_reason"]; ok && !bytes.Equal(bytes.TrimSpace(finish), []byte("null")) {
		return false
	}
	delta := bytes.TrimSpace(choice["delta"])
	if len(delta) == 0 || delta[0] != '{' {
		return false
	}
	var fields map[string]json.RawMessage
	return json.Unmarshal(delta, &fields) == nil && len(fields) == 0
}

func (s *stream) appendToolDelta(fragment toolCallDelta) error {
	if fragment.Index == nil || *fragment.Index < 0 || *fragment.Index > len(s.calls) {
		return malformed("invalid tool call index")
	}
	i := *fragment.Index
	if i == len(s.calls) {
		s.calls = append(s.calls, new(streamedCall))
	}
	call := s.calls[i]
	if !mergeStable(&call.id, fragment.ID) || !mergeStable(&call.kind, fragment.Type) {
		return malformed("tool call identity changed")
	}
	call.name.WriteString(fragment.Function.Name)
	call.arguments.WriteString(fragment.Function.Arguments)
	return nil
}

func mergeStable(dst *string, value string) bool {
	if value == "" {
		return true
	}
	if *dst != "" && *dst != value {
		return false
	}
	*dst = value
	return true
}

func (s *stream) finish(ctx context.Context, batch *providerio.Batch) (*Result, error) {
	// A refusal arrives in its own delta field, usually with finish_reason "stop".
	if refusal := strings.TrimSpace(s.refusal.String()); refusal != "" {
		return nil, &protocol.ProviderFailure{Kind: protocol.ProviderFailureRefusal, Message: "Chat Completions refused the request: " + providerio.BoundedMessage(refusal)}
	}
	switch s.audit.FinishReason {
	case FinishToolCalls:
		if len(s.calls) == 0 {
			// TabbyAPI can report this finish reason even when its tool parser yields no calls.
			slog.WarnContext(ctx, "Chat Completions finished with tool_calls but sent no tool calls", "response_id", s.audit.ID)
			return nil, malformed("tool_calls finish without any tool calls")
		}
	case FinishLength:
		return nil, &protocol.ProviderFailure{Kind: protocol.ProviderFailureOutputLimit, Message: "Chat Completions reached its output token limit before completing the sample"}
	case FinishContentFilter:
		return nil, &protocol.ProviderFailure{Kind: protocol.ProviderFailureContentFilter, Message: "Chat Completions stopped the sample with its content filter"}
	case FinishStop:
		if len(s.calls) > 0 {
			return nil, malformed("finish reason does not match tool calls")
		}
	case "":
		return nil, &protocol.ProviderFailure{Kind: protocol.ProviderFailureTruncated, Message: "Chat Completions stream sent [DONE] without a finish_reason"}
	default:
		return nil, malformed(fmt.Sprintf("unsupported finish_reason %q", s.audit.FinishReason))
	}
	m := message{Role: RoleAssistant, Content: s.text.content.String(), Reasoning: s.reasoning.content.String()}
	m.ToolCalls = make([]toolCall, len(s.calls))
	for i, call := range s.calls {
		m.ToolCalls[i] = toolCall{ID: call.id, Type: call.kind, Function: function{Name: call.name.String(), Arguments: call.arguments.String()}}
	}
	if err := inspect(&protocol.CallIndex{}, []message{m}, 0, 0); err != nil {
		return nil, malformed(err.Error())
	}
	record, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	observations := s.reasoning.complete(nil)
	observations = s.text.complete(observations)
	for _, call := range m.ToolCalls {
		args := call.Function.Arguments
		if len(args) > protocol.DisplayBytes {
			args = `{"notice":"Tool arguments exceed the display limit; see provider evidence."}`
		}
		observations = append(observations, startItem(call.ID, eventpb.ItemKind_ITEM_KIND_TOOL_CALL, call.Function.Name),
			&eventpb.Event{Observation: &eventpb.Event_ToolArguments{
				ToolArguments: &eventpb.ToolArguments{ItemId: call.ID, ArgumentsJson: args},
			}})
	}
	s.record(batch, frame{Done: true}, false, observations)
	return &Result{Record: record, Audit: s.audit, ContextTokens: s.contextTokens}, nil
}

func (s *stream) record(batch *providerio.Batch, frame frame, semanticProgress bool, observations []*eventpb.Event) {
	if s.compaction {
		observations = nil
	}
	if string(frame.usage) == "null" {
		frame.usage = nil
	}
	batch.Add(protocol.EvidenceRecord{Payload: frame, SemanticProgress: semanticProgress, Observations: observations, Usage: frame.usage}, nil)
}

func startItem(id string, kind eventpb.ItemKind, toolName string) *eventpb.Event {
	return &eventpb.Event{Observation: &eventpb.Event_ItemStarted{
		ItemStarted: &eventpb.ItemStarted{ItemId: id, Kind: kind, ToolName: toolName},
	}}
}

func malformed(reason string) error {
	return &protocol.ProviderFailure{Kind: protocol.ProviderFailureMalformedOutput, Message: "invalid Chat Completions stream: " + reason}
}
