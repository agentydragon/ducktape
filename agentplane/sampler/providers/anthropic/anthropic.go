package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/journal/responsesummary"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"golang.org/x/time/rate"
)

// unknownEventLog bounds warnings about new provider stream event types to one a minute.
var unknownEventLog = rate.Sometimes{First: 1, Interval: time.Minute}

func messageFields(record json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(record, &fields); err != nil {
		return nil
	}
	return fields
}

func endTurn(record json.RawMessage) bool {
	fields := messageFields(record)
	return roleOf(fields) == RoleAssistant && stopReasonOf(fields) == StopEndTurn
}

// PreviousMessageID is the ID of the latest provider response in the context, which cache
// diagnostics compare the next request against. A compaction response counts: it is the previous
// /v1/messages response of the first request after compaction.
func PreviousMessageID(context *Context) string {
	if context == nil {
		return ""
	}
	for i := len(context.messages) - 1; i >= 0; i-- {
		fields := messageFields(context.messages[i].Native)
		if roleOf(fields) == RoleAssistant {
			return rawString(fields, "id")
		}
	}
	return ""
}

// suffixStart keeps whole completed turns, including signed native blocks and any
// associated user tool results.
func suffixStart(records []json.RawMessage, keep int) int {
	if keep == 0 {
		return len(records)
	}
	completed := 0
	for i := len(records) - 1; i >= 0; i-- {
		if endTurn(records[i]) {
			completed++
			if completed > keep {
				return i + 1
			}
		}
	}
	return 0
}

func isEffortControl(record json.RawMessage) bool {
	fields := messageFields(record)
	_, hasOutputConfig := fields["output_config"]
	return roleOf(fields) == RoleSystem && hasOutputConfig
}

func anthropicParts(parts []protocol.ContentPart) ([]inputBlock, error) {
	result := make([]inputBlock, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case "input_text", "output_text", "text":
			result = append(result, newTextBlock(part.Text))
		case "input_image":
			var image map[string]json.RawMessage
			if err := json.Unmarshal(part.Raw, &image); err != nil {
				return nil, err
			}
			var address string
			if err := json.Unmarshal(image["image_url"], &address); err != nil {
				return nil, fmt.Errorf("invalid image URL: %w", err)
			}
			if strings.HasPrefix(address, "data:") {
				meta, data, ok := strings.Cut(strings.TrimPrefix(address, "data:"), ",")
				media, base64 := strings.CutSuffix(meta, ";base64")
				if !ok || !base64 || !slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, media) {
					return nil, errors.New("unsupported Anthropic image data URL")
				}
				result = append(result, newImageBlock(media, data))
			} else {
				return nil, errors.New("Anthropic image input requires a base64 data URL")
			}
		default:
			return nil, fmt.Errorf("unsupported Anthropic input content type %q", part.Type)
		}
	}
	return result, nil
}

type RequestParams struct {
	Context      *Context
	Model        string
	Effort       string
	Instructions *string
	Tools        protocol.ToolSurface
}

func BuildRequest(params RequestParams, config *samplerconfig.AnthropicMessages, previousMessageID string) (Request, error) {
	if params.Model == "" {
		return Request{}, errors.New("Anthropic request model is required")
	}
	if params.Tools.Description == "" {
		return Request{}, errors.New("Anthropic exec tool description is required")
	}
	schema, err := decodeToolInputSchema(params.Tools.Parameters)
	if err != nil {
		return Request{}, err
	}
	context := params.Context
	if context == nil {
		context = &Context{}
	}
	messages, err := context.WireMessages()
	if err != nil {
		return Request{}, err
	}
	system := protocol.BaseInstructions
	if params.Instructions != nil && *params.Instructions != "" {
		system += "\n\n" + *params.Instructions
	}
	// TODO(SAMPLER_STABLE_PROVIDER_PREFIX in plans/task_dag.md): the exec tool is rendered from
	// current code, so a rollout that edits it makes Anthropic reject replayed signed thinking
	// ("The tools list differs from the one this block was created with").
	body := Request{
		Model: params.Model, MaxTokens: int(config.GetMaxTokens()), System: system, Messages: messages, Stream: true, Thinking: thinkingRequest(config.GetThinking()),
		Tools: []Tool{{Name: "exec", Description: params.Tools.Description, InputSchema: schema, Strict: config.GetStrictToolInput(), EagerInputStreaming: config.GetEagerInputStreaming()}},
	}
	if params.Effort != "" {
		body.OutputConfig = &OutputConfig{Effort: params.Effort}
	}
	if cache := config.GetPromptCache(); cache != nil {
		body.CacheControl = &CacheControl{Type: "ephemeral", TTL: cache.GetTtl()}
	}
	// TODO: Nothing surfaces the diagnostics.cache_miss_reason Anthropic returns on message_start;
	//   it is only in retained native evidence. Check what staging Sessions report (e.g. whether
	//   effort controls or environment-context appends break the cache) and consider exposing it.
	if config.GetCacheDiagnostics() {
		var previous *string
		if previousMessageID != "" {
			previous = &previousMessageID
		}
		body.Diagnostics = &Diagnostics{PreviousMessageID: previous}
	}
	return body, nil
}

func anthropicBetas(config *samplerconfig.AnthropicMessages) string {
	var betas []string
	// Include capabilities from the first request, so enabling continuation features never changes
	// a cached prefix's headers halfway through a conversation.
	if config.GetCompaction() != nil {
		betas = append(betas, "compact-2026-09-04")
	}
	if config.GetPerMessageEffort() {
		betas = append(betas, "mid-conversation-output-config-2026-07-01")
	}
	if config.GetPerTurnControlBeta() {
		betas = append(betas, "per-turn-control-2026-07-01")
	}
	if thinking := thinkingRequest(config.GetThinking()); thinking != nil && thinking.BlockBinding != nil {
		betas = append(betas, "thinking-binding-controls-2026-08-01")
	}
	if config.GetMessageThreads() {
		betas = append(betas, "message-threads-2026-08-12")
	}
	return strings.Join(betas, ",")
}

func Headers(config *samplerconfig.AnthropicMessages) map[string]string {
	headers := map[string]string{"content-type": "application/json", "anthropic-version": "2023-06-01"}
	if betas := anthropicBetas(config); betas != "" {
		headers["anthropic-beta"] = betas
	}
	return headers
}

type Response struct {
	Message           json.RawMessage
	Events            []json.RawMessage
	ContextTokens     *int
	HTTPStatus        int
	ProviderRequestID string
}

// ID is the provider's message ID, which a later request on a message thread continues.
func (r Response) ID() string { return rawString(messageFields(r.Message), "id") }

// Audit is the stored result of an Anthropic sampling or compaction intent, with the message's summary.
func (r Response) Audit() (*intentrecord.AnthropicResult, error) {
	summary, err := responsesummary.JSON(r.Message)
	if err != nil {
		return nil, fmt.Errorf("summarize Anthropic message: %w", err)
	}
	audit := &intentrecord.AnthropicResult{Response: summary, HttpStatus: int32(r.HTTPStatus), ProviderRequestId: r.ProviderRequestID}
	if r.ContextTokens != nil {
		audit.ContextTokens = new(int32(*r.ContextTokens))
	}
	return audit, nil
}

func Sample(ctx context.Context, client *http.Client, baseURL string, config *samplerconfig.AnthropicMessages, wire []byte, evidence protocol.EvidenceSink, authHeaders map[string]string, compaction bool, hooks protocol.ProviderHooks) (*Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/messages", bytes.NewReader(wire))
	if err != nil {
		return nil, err
	}
	for name, value := range Headers(config) {
		request.Header.Set(name, value)
	}
	for name, value := range authHeaders {
		request.Header.Set(name, value)
	}
	const requestIDHeader = "request-id"
	response, err := providerio.Do(client, request, requestIDHeader, evidence, hooks)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	requestID := response.Header.Get(requestIDHeader)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, providerio.ProviderStatusError(ctx, response, protocol.APIStyleAnthropicMessages, requestIDHeader, protocol.MaxProviderStreamBytes)
	}
	result, err := ReadStream(ctx, response.Body, evidence, compaction, hooks)
	if err != nil {
		err = providerio.ProviderContextError(ctx, err)
	}
	if result != nil {
		result.HTTPStatus = response.StatusCode
		result.ProviderRequestID = requestID
	}
	return result, err
}

type anthropicBlock struct {
	fields  map[string]json.RawMessage
	input   strings.Builder
	stopped bool
	// incompleteInput marks a tool_use block whose streamed input is not a complete JSON object.
	// The message_delta stop reason decides whether that is an output limit or malformed output.
	incompleteInput bool
}

func rawString(fields map[string]json.RawMessage, key string) string {
	var value string
	_ = json.Unmarshal(fields[key], &value)
	return value
}

func stringField(fields map[string]json.RawMessage, key string) (string, bool) {
	raw, present := fields[key]
	if !present {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func validateAnthropicOutputBlock(fields map[string]json.RawMessage) error {
	switch blockTypeOf(fields) {
	case BlockText:
		if _, ok := stringField(fields, "text"); !ok {
			return errors.New("text block requires a string text field")
		}
		return nil
	case BlockThinking:
		if _, ok := stringField(fields, "thinking"); !ok {
			return errors.New("thinking block requires a string thinking field")
		}
		return nil
	case BlockRedactedThinking, BlockCompaction:
		return nil
	case BlockToolUse:
		if rawString(fields, "id") == "" || rawString(fields, "name") == "" {
			return errors.New("tool_use requires an id and name")
		}
		var input map[string]json.RawMessage
		if err := json.Unmarshal(fields["input"], &input); err != nil || input == nil {
			return errors.New("tool_use requires an input object")
		}
		return nil
	default:
		return fmt.Errorf("unsupported Anthropic output block %q", blockTypeOf(fields))
	}
}

func ReadStream(ctx context.Context, reader io.Reader, evidence protocol.EvidenceSink, compaction bool, hooks protocol.ProviderHooks) (*Response, error) {
	result := &Response{}
	message := map[string]json.RawMessage{}
	var blocks []*anthropicBlock
	started, deltaSeen := false, false
	var usage map[string]json.RawMessage
	fail := func(reason string) error {
		return &protocol.ProviderFailure{Kind: protocol.ProviderFailureMalformedOutput, Message: "invalid Anthropic Messages stream: " + reason}
	}
	dispatch := func(data string, batch *providerio.Batch) (eventErr error) {
		var observations []*eventpb.Event
		semanticProgress := false
		var event struct {
			Type         EventType                  `json:"type"`
			Index        *int                       `json:"index"`
			Message      map[string]json.RawMessage `json:"message"`
			ContentBlock map[string]json.RawMessage `json:"content_block"`
			Delta        map[string]json.RawMessage `json:"delta"`
			Usage        map[string]json.RawMessage `json:"usage"`
			Error        json.RawMessage            `json:"error"`
		}
		// Even malformed/unsupported events are durable before the parser returns to the runtime.
		defer func() {
			if evidence == nil {
				return
			}
			semanticProgress = semanticProgress && (eventErr == nil || errors.Is(eventErr, providerio.ErrComplete))
			var reportedUsage []byte
			if event.Type == EventMessageStart {
				reportedUsage = event.Message["usage"]
			} else if len(event.Usage) != 0 {
				reportedUsage, _ = json.Marshal(event.Usage)
			}
			batch.Add(protocol.EvidenceRecord{Payload: streamEvent{WireEvent: data}, SemanticProgress: semanticProgress, Observations: observations, Usage: reportedUsage}, nil)
		}()
		result.Events = append(result.Events, json.RawMessage(data))
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return &protocol.ProviderFailure{Kind: protocol.ProviderFailureMalformedOutput, Message: "invalid Anthropic Messages stream: event is not valid JSON", Cause: err}
		}
		switch event.Type {
		case EventError:
			message := "The Anthropic Messages API reported a stream error"
			if summary := providerio.ErrorSummary(event.Error); summary != "" {
				message += ": " + summary
			}
			kind := providerio.ErrorKind(event.Error)
			if kind == "" {
				kind = protocol.ProviderFailureRejected
			}
			return &protocol.ProviderFailure{Kind: kind, Message: message}
		case EventPing:
			return nil
		case EventMessageStart:
			if started || event.Message == nil {
				return fail("invalid message_start ordering")
			}
			started = true
			message = event.Message
			if rawString(message, "id") == "" || roleOf(message) != RoleAssistant {
				return fail("invalid Anthropic message identity")
			}
			if err := json.Unmarshal(message["usage"], &usage); err != nil || usage == nil {
				return fail("invalid Anthropic usage")
			}
			var initial []json.RawMessage
			if err := json.Unmarshal(message["content"], &initial); err != nil || initial == nil || len(initial) != 0 {
				return fail("message_start must have empty content")
			}
			semanticProgress = true
		case EventContentBlockStart:
			if !started || deltaSeen || event.Index == nil || *event.Index != len(blocks) || event.ContentBlock == nil {
				return fail("invalid content block ordering")
			}
			if len(blocks) > 0 && !blocks[len(blocks)-1].stopped {
				return fail("overlapping content blocks")
			}
			block := &anthropicBlock{fields: event.ContentBlock}
			if err := validateAnthropicOutputBlock(block.fields); err != nil {
				return fail(err.Error())
			}
			blocks = append(blocks, block)
			if observation := anthropicItemStarted(message, *event.Index, block.fields); observation != nil {
				observations = append(observations, observation)
			}
			semanticProgress = true
		case EventContentBlockDelta:
			if event.Index == nil || *event.Index < 0 || *event.Index >= len(blocks) || blocks[*event.Index].stopped || deltaSeen {
				return fail("invalid content delta ordering")
			}
			block := blocks[*event.Index]
			kind := DeltaType(rawString(event.Delta, "type"))
			field := ""
			delta := ""
			switch kind {
			case DeltaText:
				field = "text"
				var ok bool
				delta, ok = stringField(event.Delta, "text")
				if !ok {
					return fail("text_delta requires a string text field")
				}
			case DeltaThinking:
				field = "thinking"
				var ok bool
				delta, ok = stringField(event.Delta, "thinking")
				if !ok {
					return fail("thinking_delta requires a string thinking field")
				}
			case DeltaSignature:
				field = "signature"
				var ok bool
				delta, ok = stringField(event.Delta, "signature")
				if !ok {
					return fail("signature_delta requires a string signature field")
				}
			case DeltaInputJSON:
				// Input accumulates in block.input, not block.fields, and is validated at content_block_stop.
				var ok bool
				delta, ok = stringField(event.Delta, "partial_json")
				if !ok {
					return fail("input_json_delta requires a string partial_json field")
				}
				block.input.WriteString(delta)
			default:
				return fail("unsupported Anthropic delta " + string(kind))
			}
			expected := map[DeltaType]BlockType{DeltaText: BlockText, DeltaThinking: BlockThinking, DeltaSignature: BlockThinking, DeltaInputJSON: BlockToolUse}
			if blockTypeOf(block.fields) != expected[kind] {
				return fail("delta does not match content block")
			}
			if field != "" {
				encoded, err := json.Marshal(rawString(block.fields, field) + delta)
				if err != nil {
					return err
				}
				block.fields[field] = encoded
			}
			if observation := anthropicBlockDelta(message, *event.Index, block.fields, kind, delta); observation != nil {
				observations = append(observations, observation)
			}
			semanticProgress = delta != ""
		case EventContentBlockStop:
			if event.Index == nil || *event.Index < 0 || *event.Index >= len(blocks) || blocks[*event.Index].stopped || deltaSeen {
				return fail("invalid content stop ordering")
			}
			block := blocks[*event.Index]
			block.stopped = true
			if blockTypeOf(block.fields) == BlockToolUse && block.input.Len() > 0 {
				block.fields["input"] = json.RawMessage(block.input.String())
			}
			if blockTypeOf(block.fields) == BlockToolUse {
				var input map[string]json.RawMessage
				if err := json.Unmarshal(block.fields["input"], &input); err != nil || input == nil {
					block.incompleteInput = true
				} else if observation := anthropicToolArguments(message, *event.Index, block.fields); observation != nil {
					observations = append(observations, observation)
				}
			} else if observation := anthropicBlockCompleted(message, *event.Index, block.fields); observation != nil {
				observations = append(observations, observation)
			}
			semanticProgress = true
		case EventMessageDelta:
			if !started || deltaSeen {
				return fail("invalid message_delta ordering")
			}
			for _, block := range blocks {
				if !block.stopped {
					return fail("message_delta before content stop")
				}
			}
			deltaSeen = true
			maps.Copy(message, event.Delta)
			maps.Copy(usage, event.Usage)
			stop := StopReason(rawString(event.Delta, "stop_reason"))
			if stop == StopMaxTokens {
				return &protocol.ProviderFailure{Kind: protocol.ProviderFailureOutputLimit, Message: "Anthropic response reached its output token limit (stop reason max_tokens)"}
			}
			if slices.ContainsFunc(blocks, func(block *anthropicBlock) bool { return block.incompleteInput }) {
				return fail("tool input is not a complete JSON object")
			}
			switch stop {
			case StopEndTurn, StopToolUse, StopCompaction:
				semanticProgress = true
			case StopRefusal:
				return &protocol.ProviderFailure{Kind: protocol.ProviderFailureRefusal, Message: "Anthropic model refused to respond (stop reason refusal)"}
			case StopModelContextWindowExceeded:
				return &protocol.ProviderFailure{Kind: protocol.ProviderFailureContextOverflow, Message: "Anthropic response reached the model context window (stop reason model_context_window_exceeded)"}
			default:
				return fail(fmt.Sprintf("unsupported stop reason %.64q", stop))
			}
		case EventMessageStop:
			if !started || !deltaSeen {
				return fail("message_stop without message delta")
			}
			stop := stopReasonOf(message)
			tools, compactions := 0, 0
			content := make([]json.RawMessage, 0, len(blocks))
			seen := map[string]bool{}
			for _, block := range blocks {
				if !block.stopped {
					return fail("message_stop before content stop")
				}
				switch blockTypeOf(block.fields) {
				case BlockToolUse:
					tools++
					id := rawString(block.fields, "id")
					if id == "" || seen[id] || rawString(block.fields, "name") == "" {
						return fail("invalid or duplicate tool identity")
					}
					seen[id] = true
				case BlockCompaction:
					compactions++
					if rawString(block.fields, "signature") == "" || rawString(block.fields, "content") == "" {
						return fail("empty or unsigned compaction block")
					}
				case BlockThinking:
					if rawString(block.fields, "signature") == "" {
						return fail("unsigned thinking block")
					}
				}
				encoded, err := json.Marshal(block.fields)
				if err != nil {
					return err
				}
				content = append(content, encoded)
			}
			if compaction {
				if stop != StopCompaction || compactions != 1 || len(blocks) != 1 {
					return fail("compaction must return one signed compaction block")
				}
			} else if !((stop == StopEndTurn && tools == 0 && compactions == 0) || (stop == StopToolUse && tools > 0 && compactions == 0)) {
				return fail("output is inconsistent with stop reason " + string(stop))
			}
			encoded, err := json.Marshal(content)
			if err != nil {
				return err
			}
			message["content"] = encoded
			encoded, err = json.Marshal(usage)
			if err != nil {
				return err
			}
			message["usage"] = encoded
			result.Message, err = json.Marshal(message)
			if err != nil {
				return err
			}
			result.ContextTokens = contextTokens(usage)
			if result.ContextTokens == nil {
				slog.WarnContext(ctx, "Anthropic usage has no valid token counts; auto-compaction cannot use this turn")
			}
			semanticProgress = true
			return providerio.ErrComplete
		default:
			// Anthropic may add stream event types; the deferred record keeps the raw event.
			unknownEventLog.Do(func() {
				// The type is provider-supplied; bound what reaches the log.
				eventType := string(event.Type)
				if len(eventType) > 64 {
					eventType = strings.ToValidUTF8(eventType[:64], "")
				}
				slog.WarnContext(ctx, "ignoring unknown Anthropic stream event", "type", eventType)
			})
			return nil
		}

		return nil
	}
	err := providerio.ReadSSE(ctx, reader, evidence, hooks, protocol.APIStyleAnthropicMessages, dispatch)
	if err == io.EOF {
		return nil, &protocol.ProviderFailure{Kind: protocol.ProviderFailureTruncated, Message: "Anthropic stream ended before message_stop"}
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// contextTokens totals the usage that occupies the context window. It is nil, meaning unknown,
// when input or output tokens are missing or any count is not a non-negative integer: an
// undercount would hold off auto-compaction. Absent or null cache counts mean no cache use.
func contextTokens(usage map[string]json.RawMessage) *int {
	total := 0
	for _, field := range []struct {
		key      string
		required bool
	}{{"input_tokens", true}, {"output_tokens", true}, {"cache_creation_input_tokens", false}, {"cache_read_input_tokens", false}} {
		raw, present := usage[field.key]
		if !present || string(raw) == "null" {
			if field.required {
				return nil
			}
			continue
		}
		var value int
		if json.Unmarshal(raw, &value) != nil || value < 0 {
			return nil
		}
		total += value
	}
	return &total
}
