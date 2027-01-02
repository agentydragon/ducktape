package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/journal/responsesummary"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/jsonwire"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

const codexReasoningSummary = "auto"

type RequestParams struct {
	Model        string
	Effort       string
	Instructions *string
	Attribution  protocol.SessionAttribution
	Items        []Item
	Tools        protocol.ToolSurface
	// Store is the route's Responses `store` value.
	Store bool
}

func BuildRequest(params RequestParams, dialect Dialect, encoding protocol.ExecEncoding) (Request, error) {
	if dialect != DialectLite && dialect != DialectStandard {
		return Request{}, fmt.Errorf("unsupported Responses dialect %q: %w", dialect, protocol.ErrInvalid)
	}
	if encoding != protocol.ExecEncodingFreeform && encoding != protocol.ExecEncodingJSON {
		return Request{}, fmt.Errorf("unsupported exec encoding %q: %w", encoding, protocol.ErrInvalid)
	}
	tools, err := toolDefinitions(params.Tools, encoding)
	if err != nil {
		return Request{}, err
	}
	input := make([]RequestInput, 0, len(params.Items)+3)
	if dialect == DialectLite {
		input = append(input, Item{Type: ItemAdditionalTools, Role: RoleDeveloper, Tools: tools})
	}
	if params.Instructions != nil && *params.Instructions != "" {
		item, err := Message(RoleDeveloper, *params.Instructions)
		if err != nil {
			return Request{}, err
		}
		input = append(input, item)
	}
	adapted, err := buildInput(params.Items, dialect, encoding)
	if err != nil {
		return Request{}, err
	}
	input = append(input, adapted...)
	body := Request{
		Model: params.Model, Instructions: protocol.BaseInstructions, Input: input, Stream: true, Store: params.Store,
		PromptCacheKey: params.Attribution.SessionID, ParallelToolCalls: false,
	}
	if dialect == DialectLite {
		body.Reasoning = &ReasoningConfig{Effort: params.Effort, Summary: codexReasoningSummary, Context: "all_turns"}
		body.Include = []string{"reasoning.encrypted_content"}
		body.ClientMetadata = &ClientMetadata{SessionID: params.Attribution.SessionID, ThreadID: params.Attribution.ThreadID, TurnID: params.Attribution.TurnID}
	} else {
		body.Tools = tools
		// TODO: Lite sends reasoning.context "all_turns"; consider whether Standard should set
		//   reasoning.context too (auto, current_turn or all_turns), and which value.
		if params.Effort != "" {
			body.Reasoning = &ReasoningConfig{Effort: params.Effort}
			body.Include = []string{"reasoning.encrypted_content"}
		}
	}
	return body, nil
}

func toolDefinitions(surface protocol.ToolSurface, encoding protocol.ExecEncoding) ([]AdditionalTool, error) {
	if encoding == protocol.ExecEncodingJSON {
		if !json.Valid(surface.Parameters) {
			return nil, fmt.Errorf("invalid exec tool parameters: %w", protocol.ErrInvalid)
		}
		strict := false
		return []AdditionalTool{{
			Type: "function", Name: "exec", Description: surface.Description, Strict: &strict,
			Parameters: slices.Clone(surface.Parameters),
		}}, nil
	}
	if !json.Valid(surface.WaitParameters) {
		return nil, fmt.Errorf("invalid wait tool parameters: %w", protocol.ErrInvalid)
	}
	strict := false
	return []AdditionalTool{
		{Type: "custom", Name: "exec", Description: surface.Description, Format: &ToolFormat{Type: "grammar", Syntax: "lark", Definition: surface.FreeformGrammar}},
		{Type: "function", Name: "wait", Description: surface.WaitDescription, Strict: &strict, Parameters: slices.Clone(surface.WaitParameters)},
	}, nil
}

func BuildCompactionRequest(params RequestParams, dialect Dialect, encoding protocol.ExecEncoding) (Request, error) {
	if dialect != DialectLite {
		reason := "compaction requires a Responses Lite route; standard Responses compaction is not supported"
		return Request{}, &protocol.KnownFailureError{Message: "Responses " + reason + ".", Evidence: &intentrecord.Failure{Reason: reason}}
	}
	body, err := BuildRequest(params, dialect, encoding)
	if err != nil {
		return Request{}, err
	}
	body.Input = append(body.Input, Item{Type: ItemCompactionTrigger})
	return body, nil
}

func buildInput(items []Item, dialect Dialect, encoding protocol.ExecEncoding) ([]RequestInput, error) {
	return buildInputFrom(items, dialect, encoding, map[string]bool{})
}

func buildInputFrom(items []Item, dialect Dialect, encoding protocol.ExecEncoding, answered map[string]bool) ([]RequestInput, error) {
	input := make([]RequestInput, 0, len(items))
	adaptNotifications := dialect == DialectStandard || encoding == protocol.ExecEncodingJSON
	for _, item := range items {
		if adaptNotifications && item.IsToolOutput() {
			if answered[item.CallID] {
				texts := make([]string, 0, len(item.Output))
				for _, part := range item.Output {
					texts = append(texts, part.Text)
				}
				message, err := Message(RoleDeveloper, "Asynchronous output from exec call "+item.CallID+":\n"+strings.Join(texts, "\n"))
				if err != nil {
					return nil, err
				}
				input = append(input, message)
				continue
			}
			answered[item.CallID] = true
		}
		if dialect == DialectStandard && item.Type == ItemFunctionOutput {
			texts := make([]string, 0, len(item.Output))
			for _, part := range item.Output {
				if part.Type != "input_text" {
					break
				}
				texts = append(texts, part.Text)
			}
			if len(texts) == len(item.Output) {
				input = append(input, TextToolOutput{Type: item.Type, ID: item.ID, CallID: item.CallID, Output: strings.Join(texts, "\n")})
				continue
			}
		}
		input = append(input, item)
	}
	return input, nil
}

// Headers returns the exact non-authentication headers sent for this wire request.
func Headers(dialect Dialect, compaction bool) map[string]string {
	headers := map[string]string{"content-type": "application/json"}
	if dialect == DialectLite {
		headers["x-openai-internal-codex-responses-lite"] = "true"
	}
	if compaction {
		headers["x-codex-beta-features"] = "remote_compaction_v2"
	}
	return headers
}

// Sample posts body with the given Authorization value and attribution headers.
func Sample(ctx context.Context, client *http.Client, baseURL, authorization string, encoded []byte, dialect Dialect,
	evidence protocol.EvidenceSink, attribution map[string]string, compaction bool, hooks protocol.ProviderHooks,
) (*Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/responses", bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	for name, value := range Headers(dialect, compaction) {
		if name != "content-type" {
			request.Header.Set(name, value)
		}
	}
	for name, value := range attribution {
		request.Header.Set(name, value)
	}
	response, err := providerio.Do(client, request, "x-request-id", evidence, hooks)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode >= http.StatusBadRequest {
		return nil, providerio.ProviderStatusError(ctx, response, protocol.APIStyleResponses, "x-request-id", protocol.MaxProviderStreamBytes)
	}
	result, err := readStream(ctx, response.Body, evidence, hooks)
	if err != nil {
		return nil, providerio.ProviderContextError(ctx, err)
	}
	return result, nil
}

func readStream(ctx context.Context, reader io.Reader, evidence protocol.EvidenceSink, hooks protocol.ProviderHooks) (*Response, error) {
	stream := newResponseStream(evidence)
	return stream.finish(providerio.ReadSSE(ctx, reader, evidence, hooks, protocol.APIStyleResponses, stream.dispatch))
}

// responseStream assembles one response from its events, whether they arrive as SSE events or socket messages.
type responseStream struct {
	evidence            protocol.EvidenceSink
	result              *Response
	seenItemTransitions map[string]struct{}
	// Canonical JSON of each completed item, by identity. Some upstreams repeat output_item.done.
	doneItems map[string][]byte
	projector observationProjector
}

func newResponseStream(evidence protocol.EvidenceSink) *responseStream {
	return &responseStream{evidence: evidence, result: &Response{}, seenItemTransitions: map[string]struct{}{}, doneItems: map[string][]byte{}}
}

func (s *responseStream) dispatch(data string, batch *providerio.Batch) error {
	event, err := decodeProviderEvent(data)
	if err != nil {
		return malformedStream("event is not a valid Responses event", err)
	}
	var observations []*eventpb.Event
	var payload streamEvent
	if s.evidence != nil {
		observations, err = s.projector.observations(event)
		if err != nil {
			return malformedStream("event has an invalid shape", err)
		}
		payload, err = eventPayload(event)
		if err != nil {
			return malformedStream("event is not a JSON object", err)
		}
	}
	s.result.Events = append(s.result.Events, event)
	semanticProgress := false
	var eventErr error
	switch event.Type {
	case EventOutputTextDelta, EventReasoningSummaryTextDelta, EventReasoningTextDelta,
		EventFunctionCallArgumentsDelta, EventCustomToolCallInputDelta:
		semanticProgress = event.ItemID != "" && event.Delta != nil && *event.Delta != ""
	case EventOutputItemAdded, EventOutputItemDone:
		if event.Item != nil && len(observations) > 0 {
			if identity := providerItemIdentity(*event.Item); identity != "" {
				key := string(event.Type) + "\x00" + identity
				if _, seen := s.seenItemTransitions[key]; !seen {
					s.seenItemTransitions[key] = struct{}{}
					semanticProgress = true
				}
			}
		}
		if event.Type == EventOutputItemDone {
			if event.Item == nil {
				eventErr = malformedStream("output item event has no item object", nil)
				break
			}
			if identity := providerItemIdentity(*event.Item); identity != "" {
				encoded, err := json.Marshal(*event.Item)
				if err == nil {
					encoded, err = jsonwire.Canonical(encoded)
				}
				if err != nil {
					eventErr = malformedStream("output item is not valid JSON", err)
					break
				}
				if previous, seen := s.doneItems[identity]; seen {
					if !bytes.Equal(previous, encoded) {
						eventErr = malformedStream("output item completed twice with different content", nil)
					}
					break
				}
				s.doneItems[identity] = encoded
			}
			s.result.Output = append(s.result.Output, *event.Item)
		}
	case EventCompleted:
		if event.Response == nil {
			eventErr = malformedStream("completion event has no response object", nil)
			break
		}
		if status, present := event.Response.StatusValue(); present && status != "completed" {
			eventErr = responseFailureError(event)
			break
		}
		// Like Codex, consume output_item.done items. Antigravity through LiteLLM can
		// rewrite reasoning and add items only in terminal output.
		s.result.Terminal = event.Response
		semanticProgress = true
		eventErr = providerio.ErrComplete
	case EventFailed, EventIncomplete, EventError:
		eventErr = responseFailureError(event)
	}
	if s.evidence != nil {
		var terminal json.RawMessage
		if event.Type == EventCompleted {
			terminal = event.ResponseRaw
		}
		batch.Add(protocol.EvidenceRecord{Payload: payload, SemanticProgress: semanticProgress, Observations: observations, Usage: responseEventUsage(event.ResponseRaw)}, terminal)
	}
	return eventErr
}

func responseEventUsage(response json.RawMessage) []byte {
	var envelope struct {
		Usage json.RawMessage `json:"usage"`
	}
	if json.Unmarshal(response, &envelope) != nil || string(envelope.Usage) == "null" {
		return nil
	}
	return envelope.Usage
}

// finish is the response once the reader returns err.
func (s *responseStream) finish(err error) (*Response, error) {
	if err == io.EOF {
		return nil, &protocol.ProviderFailure{Kind: protocol.ProviderFailureTruncated, Message: "Responses stream ended without response.completed"}
	}
	if err != nil {
		return nil, err
	}
	return s.result, nil
}

// failureCode is an error code from a Responses failure event. The set is open: OpenAI adds
// codes; providerio.CodeKind maps the ones that name a failure kind.
type failureCode string

const failureInvalidRequest failureCode = "invalid_request_error"

// UnmarshalJSON accepts a string or a number: some upstreams report numeric codes, and one odd
// field must not discard the rest of the diagnostic.
func (code *failureCode) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		*code = failureCode(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(data, &number); err != nil {
		return fmt.Errorf("Responses error code is neither a string nor a number: %w", err)
	}
	*code = failureCode(number)
	return nil
}

// Some capacity failures arrive with a message and no code.
const (
	messageServersOverloaded = "Our servers are currently overloaded. Please try again later."
	messageModelAtCapacity   = "Selected model is at capacity. Please try a different model."
)

type failureDiagnostic struct {
	Code    failureCode `json:"code"`
	Message string      `json:"message"`
}

// failure holds only the diagnostic fields of a terminal event. Other fields can contain the
// request, including its instructions. The journal retains the full event for inspection.
type failure struct {
	eventType EventType
	// detail is the first diagnostic with a code or message. Its code decides the failure kind and
	// it is shown to the user, so both always describe the same error object.
	detail           failureDiagnostic
	incompleteReason string
}

func parseFailure(event Event) failure {
	parsed := failure{eventType: event.Type}
	var wire struct {
		failureDiagnostic
		Error    failureDiagnostic `json:"error"`
		Response struct {
			Error             failureDiagnostic `json:"error"`
			ProviderError     failureDiagnostic `json:"provider_error"`
			IncompleteDetails struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		} `json:"response"`
	}
	if json.Unmarshal(event.Raw, &wire) != nil {
		return parsed
	}
	for _, detail := range []failureDiagnostic{wire.Response.Error, wire.Response.ProviderError, wire.Error, wire.failureDiagnostic} {
		detail = failureDiagnostic{Code: failureCode(strings.TrimSpace(string(detail.Code))), Message: strings.TrimSpace(detail.Message)}
		if parsed.detail == (failureDiagnostic{}) {
			parsed.detail = detail
		}
	}
	parsed.incompleteReason = strings.TrimSpace(wire.Response.IncompleteDetails.Reason)
	return parsed
}

func (f failure) kind() protocol.ProviderFailureKind {
	switch {
	case f.requestBlocked():
		return protocol.ProviderFailureBlocked
	case f.detail.Message == messageServersOverloaded || f.detail.Message == messageModelAtCapacity:
		return protocol.ProviderFailureOverloaded
	}
	if kind := providerio.CodeKind(string(f.detail.Code)); kind != "" {
		return kind
	}
	switch f.incompleteReason {
	case "max_output_tokens":
		return protocol.ProviderFailureOutputLimit
	case "content_filter":
		return protocol.ProviderFailureContentFilter
	}
	return protocol.ProviderFailureRejected
}

// The ChatGPT subscription route can fail a stream with a bare "Request blocked." before any
// output. The block is not tied to the request content. On 2026-12-16 it ended three staging
// Sessions within about 45 minutes on gpt-6.3-astra: 9fd3b9e0-c338-4b76-8f0f-64e440a45106,
// 1f62672c-88a6-4af5-8dc0-3f78a4f416e2 (intent b575f7a6-5bcc-4e8c-a56b-8143cc6b435a, response
// resp_pbjPcNco…) and ff2ea48a-5ae4-4c94-85e6-e4f544d15366. The rebuilt b575f7a6 request,
// resent through LiteLLM with the same key and headers, completed 3 of 3 times, so it is the
// retried blocked kind. Other invalid_request_error failures are rejected.
func (f failure) requestBlocked() bool {
	return f.detail.Code == failureInvalidRequest && f.detail.Message == "Request blocked."
}

func (f failure) message() string {
	code, message := f.detail.Code, f.detail.Message
	switch {
	case message != "" && code != "":
		return fmt.Sprintf("%s (%s)", message, code)
	case message != "":
		return message
	case code != "":
		return fmt.Sprintf("The Responses API reported an error (%s).", code)
	case f.incompleteReason != "":
		return fmt.Sprintf("The Responses API returned an incomplete response (%s).", f.incompleteReason)
	case f.eventType == EventIncomplete:
		return "The Responses API returned an incomplete response."
	}
	return "The Responses API reported a failed response."
}

func responseFailureError(event Event) error {
	parsed := parseFailure(event)
	return &protocol.ProviderFailure{Kind: parsed.kind(), Message: parsed.message()}
}

func malformedStream(reason string, cause error) error {
	return &protocol.ProviderFailure{Kind: protocol.ProviderFailureMalformedOutput, Message: "invalid Responses stream: " + reason, Cause: cause}
}

func providerItemIdentity(item Item) string {
	if item.ID == "" && item.CallID == "" {
		return ""
	}
	return string(item.Type) + "\x00" + item.ID + "\x00" + item.CallID
}

func decodeProviderEvent(data string) (Event, error) {
	var event Event
	if err := json.Unmarshal([]byte(data), &event); err != nil {
		return Event{}, fmt.Errorf("decode provider SSE event: %w", err)
	}
	return event, nil
}

// streamEvent is the evidence of one Responses SSE event, recorded in its canonical JSON form. An event's
// response object is recorded as its summary.
type streamEvent struct{ value any }

func (streamEvent) Kind() eventpb.ExecutionProgress_Kind {
	return eventpb.ExecutionProgress_KIND_PROVIDER
}

func (event streamEvent) MarshalJSON() ([]byte, error) { return json.Marshal(event.value) }

func eventPayload(event Event) (streamEvent, error) {
	data := event.Raw
	if len(data) == 0 {
		var err error
		data, err = json.Marshal(event)
		if err != nil {
			return streamEvent{}, err
		}
	}
	value, err := jsonwire.DecodeJSONValue(data)
	if err != nil {
		return streamEvent{}, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return streamEvent{}, fmt.Errorf("provider event must be an object: %w", protocol.ErrInvalid)
	}
	responsesummary.Event(object)
	return streamEvent{value: object}, nil
}
