package chatcompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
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

type Audit struct {
	ID           string          `json:"id"`
	FinishReason string          `json:"finish_reason"`
	Usage        json.RawMessage `json:"usage,omitempty"`
}

type chunk struct {
	ID      string          `json:"id"`
	Error   json.RawMessage `json:"error"`
	Usage   json.RawMessage `json:"usage"`
	Choices []struct {
		Index        int    `json:"index"`
		FinishReason string `json:"finish_reason"`
		Delta        struct {
			Role      string          `json:"role"`
			Content   string          `json:"content"`
			Reasoning string          `json:"reasoning_content"`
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
	Data json.RawMessage `json:"data,omitempty"`
	Done bool            `json:"done,omitempty"`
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
	response, err := client.Do(request)
	if err != nil {
		return nil, providerio.ProviderTransportError(ctx, err)
	}
	defer response.Body.Close()
	head := protocol.HTTPResponseHead{
		HTTPStatus: response.StatusCode, ProviderRequestID: response.Header.Get("x-request-id"), ContentType: response.Header.Get("content-type"),
	}
	if err := protocol.RecordProviderEvidence(ctx, evidence, head, false); err != nil {
		return nil, err
	}
	if hooks.ResponseHeadRecorded != nil {
		hooks.ResponseHeadRecorded()
	}
	reader := protocol.CaptureReader{Reader: response.Body, Context: ctx, Evidence: evidence}
	if response.StatusCode != http.StatusOK {
		body, err := io.ReadAll(io.LimitReader(reader, 1024*1024))
		if err != nil {
			return nil, providerio.ProviderTransportError(ctx, err)
		}
		return nil, providerio.ProviderStatusError(response, "provider", map[string]any{"http_status": response.StatusCode, "body": string(body)})
	}
	return readStream(ctx, reader, evidence, compaction, hooks)
}

type stream struct {
	compaction    bool
	audit         Audit
	text          strings.Builder
	reasoning     strings.Builder
	calls         []*streamedCall
	contextTokens *int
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
		return nil, providerio.ProviderTransportError(ctx, errors.New("Chat Completions stream ended before [DONE]"))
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
		return &protocol.KnownFailureError{Evidence: map[string]any{"error": c.Error}}
	}
	if c.ID != "" {
		if s.audit.ID != "" && s.audit.ID != c.ID {
			return malformed("response ID changed mid-stream")
		}
		s.audit.ID = c.ID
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
		if s.audit.ID == "" || (d.Role != "" && d.Role != "assistant") {
			return malformed("missing response ID or invalid role")
		}
		if d.Reasoning != "" {
			id := s.audit.ID + "#reasoning"
			if s.reasoning.Len() == 0 {
				observations = append(observations, startItem(id, eventpb.ItemKind_ITEM_KIND_REASONING, ""))
			}
			observations = append(observations, &eventpb.Event{Observation: &eventpb.Event_TextDelta{
				TextDelta: &eventpb.TextDelta{ItemId: id, Text: protocol.DisplayText(d.Reasoning)},
			}})
			s.reasoning.WriteString(d.Reasoning)
		}
		if d.Content != "" {
			if s.text.Len() == 0 {
				observations = append(observations, startItem(s.audit.ID, eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT, ""))
			}
			observations = append(observations, &eventpb.Event{Observation: &eventpb.Event_TextDelta{
				TextDelta: &eventpb.TextDelta{ItemId: s.audit.ID, Text: protocol.DisplayText(d.Content)},
			}})
			s.text.WriteString(d.Content)
		}
		for _, fragment := range d.ToolCalls {
			if err := s.appendToolDelta(fragment); err != nil {
				return err
			}
		}
		s.audit.FinishReason = choice.FinishReason
		semanticProgress = d.Content != "" || d.Reasoning != "" || len(d.ToolCalls) > 0 || choice.FinishReason != ""
	}
	s.record(batch, frame{Data: raw}, semanticProgress, observations)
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
	switch s.audit.FinishReason {
	case "tool_calls":
		if len(s.calls) == 0 {
			// TabbyAPI can report this finish reason even when its tool parser yields no calls.
			slog.WarnContext(ctx, "Chat Completions finished with tool_calls but sent no tool calls", "response_id", s.audit.ID)
			return nil, &protocol.ProviderTransientError{Cause: errors.New("invalid Chat Completions stream: tool_calls finish without any tool calls")}
		}
	case "length":
		return nil, &protocol.ProviderTransientError{Cause: errors.New("Chat Completions reached its output token limit before completing the sample")}
	case "stop":
		if len(s.calls) > 0 {
			return nil, malformed("finish reason does not match tool calls")
		}
	default:
		return nil, &protocol.KnownFailureError{
			Message:  fmt.Sprintf("Chat Completions returned an unsupported finish_reason: %q", s.audit.FinishReason),
			Evidence: map[string]any{"finish_reason": s.audit.FinishReason},
		}
	}
	m := message{Role: "assistant", Content: s.text.String(), Reasoning: s.reasoning.String()}
	m.ToolCalls = make([]toolCall, len(s.calls))
	for i, call := range s.calls {
		m.ToolCalls[i] = toolCall{ID: call.id, Type: call.kind, Function: function{Name: call.name.String(), Arguments: call.arguments.String()}}
	}
	if _, _, err := inspect([]message{m}); err != nil {
		// The model may have reached its limit inside a tool argument even when
		// the provider reports tool_calls. No call from this sample has run.
		if errors.Is(err, protocol.ErrInvalid) {
			return nil, &protocol.ProviderTransientError{Cause: malformed(err.Error())}
		}
		return nil, malformed(err.Error())
	}
	record, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var observations []*eventpb.Event
	if m.Reasoning != "" {
		observations = append(observations, &eventpb.Event{Observation: &eventpb.Event_ItemCompleted{
			ItemCompleted: &eventpb.ItemCompleted{ItemId: s.audit.ID + "#reasoning", Outcome: &eventpb.ItemCompleted_Text{Text: protocol.DisplayText(m.Reasoning)}},
		}})
	}
	if m.Content != "" {
		observations = append(observations, &eventpb.Event{Observation: &eventpb.Event_ItemCompleted{
			ItemCompleted: &eventpb.ItemCompleted{ItemId: s.audit.ID, Outcome: &eventpb.ItemCompleted_Text{Text: protocol.DisplayText(m.Content)}},
		}})
	}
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
	batch.Add(protocol.EvidenceRecord{Payload: frame, SemanticProgress: semanticProgress, Observations: observations}, nil)
}

func startItem(id string, kind eventpb.ItemKind, toolName string) *eventpb.Event {
	return &eventpb.Event{Observation: &eventpb.Event_ItemStarted{
		ItemStarted: &eventpb.ItemStarted{ItemId: id, Kind: kind, ToolName: toolName},
	}}
}

func malformed(reason string) error {
	return &protocol.KnownFailureError{Evidence: map[string]any{"reason": reason}, Message: "invalid Chat Completions stream: " + reason}
}
