package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/providertest"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

func testConfig() *samplerconfig.AnthropicMessages {
	return &samplerconfig.AnthropicMessages{
		MaxTokens: proto.Int32(4096),
		Thinking: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{Adaptive: &samplerconfig.AnthropicAdaptiveThinking{
			BlockBinding: &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")},
		}}},
		PromptCache:         &samplerconfig.AnthropicPromptCache{Ttl: proto.String("1h")},
		CacheDiagnostics:    proto.Bool(true),
		PerMessageEffort:    proto.Bool(true),
		StrictToolInput:     proto.Bool(true),
		EagerInputStreaming: proto.Bool(true),
	}
}

func testToolSurface() protocol.ToolSurface {
	return protocol.ToolSurface{
		Description: "Execute code in the sampler-owned environment.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"},"cell_id":{"type":"string"},"yield_time_ms":{"type":"integer","minimum":0,"maximum":60000}},"additionalProperties":false}`),
	}
}

func testBuildRequest(params RequestParams, config *samplerconfig.AnthropicMessages, previousMessageID string) (Request, error) {
	if params.Model == "" {
		params.Model = "claude-test"
	}
	if params.Tools.Description == "" {
		params.Tools = testToolSurface()
	}
	return BuildRequest(params, config, previousMessageID)
}

func TestAuditKeepsMessageSummaryWithoutTransientEvents(t *testing.T) {
	tokens := 17
	response := Response{
		Message:       json.RawMessage(`{"id":"msg_fixture","type":"message","role":"assistant","model":"fixture-model","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":11,"output_tokens":6,"provider_usage":{"cache":9007199254740993}},"provider_metadata":{"opaque_sequence":3}}`),
		Events:        []json.RawMessage{json.RawMessage(`{"type":"message_start","provider_event_marker":"fixture"}`)},
		ContextTokens: &tokens, HTTPStatus: 200, ProviderRequestID: "req_fixture",
	}
	audit, err := response.Audit()
	if err != nil {
		t.Fatal(err)
	}
	want := &intentrecord.AnthropicResult{
		ContextTokens: new(int32(17)), HttpStatus: 200, ProviderRequestId: "req_fixture",
		Response: []byte(`{"id":"msg_fixture","model":"fixture-model","stop_reason":"end_turn","usage":{"input_tokens":11,"output_tokens":6,"provider_usage":{"cache":9007199254740993}}}`),
	}
	if !proto.Equal(audit, want) {
		t.Fatalf("audit = %v, want %v", audit, want)
	}
	if eventJSON := string(wiretest.MustMarshalJSON(t, response.Events)); !strings.Contains(eventJSON, `"provider_event_marker":"fixture"`) {
		t.Fatalf("transient per-event evidence was lost: %s", eventJSON)
	}
}

func TestCompactionFailureDiagnosticsKeepTransientEvents(t *testing.T) {
	audit := &intentrecord.AnthropicResult{
		Response:      []byte(`{"id":"msg_fixture","provider_terminal_marker":"fixture"}`),
		ContextTokens: new(int32(17)), HttpStatus: 200, ProviderRequestId: "req_fixture",
	}
	events := []json.RawMessage{json.RawMessage(`{"type":"message_start","provider_event_marker":"fixture"}`)}
	plan := &CompactionPlan{original: &Context{}}
	_, err := plan.Apply(nil, audit, events, "fixture-compaction")
	var known *protocol.KnownFailureError
	if !errors.As(err, &known) {
		t.Fatalf("invalid compaction error=%v; want a known rejection", err)
	}
	if got := known.Evidence.GetResult().GetAnthropic(); !proto.Equal(got, audit) ||
		len(known.Evidence.GetEvents()) != 1 || string(known.Evidence.GetEvents()[0]) != string(events[0]) {
		t.Fatalf("compaction failure diagnostics lost the result or its events: %v", known.Evidence)
	}
}

func TestSuccessfulCompactionKeepsRetainedRecordOrigins(t *testing.T) {
	original := &Context{}
	if err := original.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: strings.Repeat("original context ", 40)}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	origin := protocol.RecordOrigin{Kind: protocol.RecordOriginEnvironment, ObjectID: "session-fixture"}
	if err := original.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: "kept environment"}}, false, origin); err != nil {
		t.Fatal(err)
	}
	plan := &CompactionPlan{original: original, cut: 1}
	records := []json.RawMessage{json.RawMessage(`{"id":"msg_compacted","type":"message","role":"assistant","content":[{"type":"compaction","content":"summary","signature":"sig_fixture"}],"stop_reason":"compaction"}`)}
	replacement, err := plan.Apply(records, &intentrecord.AnthropicResult{Response: []byte(`{"id":"msg_compacted"}`)}, nil, "fixture-compaction")
	if err != nil {
		t.Fatal(err)
	}
	if replacement.OriginAt(1) != origin || replacement.OriginAt(0) != (protocol.RecordOrigin{Kind: protocol.RecordOriginCompaction, SourceID: "fixture-compaction"}) {
		t.Fatal("retained environment lost its origin at the replacement ordinal")
	}
}

func TestBuildAnthropicRequestConvertsImagesAndConfiguresCacheAndEffort(t *testing.T) {
	config := testConfig()
	conversation := &Context{}
	if err := conversation.ChangeEffort("low"); err != nil {
		t.Fatal(err)
	}
	image := json.RawMessage(`{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}`)
	if err := conversation.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "inspect this"}, {Type: "input_image", Raw: image}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	restoredEffort := "high"
	conversation.PendingEffort = &restoredEffort
	if err := conversation.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "next turn"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	body, err := testBuildRequest(RequestParams{Context: conversation, Effort: "high"}, config, "msg_previous")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["model"] != "claude-test" || wire["max_tokens"] != float64(4096) || wire["stream"] != true {
		t.Fatalf("request identity/limits are wrong: %s", encoded)
	}
	thinking := wire["thinking"].(map[string]any)
	if thinking["type"] != "adaptive" || thinking["block_binding"].(map[string]any)["prefix_mismatch_behavior"] != "error" {
		t.Fatalf("thinking controls were not encoded: %s", encoded)
	}
	if wire["cache_control"].(map[string]any)["ttl"] != "1h" || wire["diagnostics"].(map[string]any)["previous_message_id"] != "msg_previous" {
		t.Fatalf("cache controls were not encoded: %s", encoded)
	}
	if wire["output_config"].(map[string]any)["effort"] != "high" {
		t.Fatalf("request effort was not encoded: %s", encoded)
	}
	tools := wire["tools"].([]any)
	tool := tools[0].(map[string]any)
	if tool["strict"] != true || tool["eager_input_streaming"] != true {
		t.Fatalf("tool input controls were not encoded: %s", encoded)
	}
	messages := wire["messages"].([]any)
	userMessage := messages[1].(map[string]any)
	content := userMessage["content"].([]any)
	imageBlock := content[1].(map[string]any)
	source := imageBlock["source"].(map[string]any)
	if imageBlock["type"] != "image" || source["type"] != "base64" || source["media_type"] != "image/png" || source["data"] != "aGVsbG8=" {
		t.Fatalf("input image was not converted to Anthropic base64 content: %s", encoded)
	}
	if messages[0].(map[string]any)["output_config"].(map[string]any)["effort"] != "low" || messages[3].(map[string]any)["output_config"].(map[string]any)["effort"] != "high" {
		t.Fatalf("per-message effort controls were not positioned around the user turn: %s", encoded)
	}
	if messages[2].(map[string]any)["role"] != "user" {
		t.Fatalf("the restored effort activated before the new user input: %s", encoded)
	}
}

func TestAnthropicHistoryObservationsUseNativeBlockIdentity(t *testing.T) {
	message := map[string]json.RawMessage{"id": json.RawMessage(`"msg_history"`)}
	decodeBlock := func(raw string) map[string]json.RawMessage {
		t.Helper()
		var block map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &block); err != nil {
			t.Fatal(err)
		}
		return block
	}

	text := decodeBlock(`{"type":"text","text":"hello"}`)
	started := anthropicItemStarted(message, 0, text).GetItemStarted()
	if started == nil || started.GetItemId() != "msg_history#0" || started.GetKind() != eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT {
		t.Fatalf("text block start was not normalized: %+v", started)
	}
	if delta := anthropicBlockDelta(message, 0, text, "text_delta", "hello").GetTextDelta(); delta == nil || delta.GetItemId() != "msg_history#0" || delta.GetText() != "hello" {
		t.Fatalf("text delta was not normalized: %+v", delta)
	}
	if completed := anthropicBlockCompleted(message, 0, text).GetItemCompleted(); completed == nil || completed.GetText() != "hello" {
		t.Fatalf("text block completion was not normalized: %+v", completed)
	}

	thinking := decodeBlock(`{"type":"thinking","thinking":"reasoning","signature":"sig_private"}`)
	started = anthropicItemStarted(message, 1, thinking).GetItemStarted()
	if started == nil || started.GetItemId() != "msg_history#1" || started.GetKind() != eventpb.ItemKind_ITEM_KIND_REASONING {
		t.Fatalf("thinking block start was not normalized: %+v", started)
	}
	if delta := anthropicBlockDelta(message, 1, thinking, "thinking_delta", "reasoning").GetTextDelta(); delta == nil || delta.GetText() != "reasoning" {
		t.Fatalf("thinking delta was not normalized: %+v", delta)
	}
	if anthropicBlockDelta(message, 1, thinking, "signature_delta", "sig_private") != nil {
		t.Fatal("signature delta must remain raw source evidence")
	}
	if anthropicItemStarted(message, 2, decodeBlock(`{"type":"redacted_thinking","data":"opaque"}`)) != nil {
		t.Fatal("redacted thinking must not be projected as plaintext")
	}

	tool := decodeBlock(`{"type":"tool_use","id":"call_native","name":"exec","input":{"code":"text(1)"}}`)
	started = anthropicItemStarted(message, 2, tool).GetItemStarted()
	if started == nil || started.GetItemId() != "call_native" || started.GetKind() != eventpb.ItemKind_ITEM_KIND_TOOL_CALL || started.GetToolName() != "exec" {
		t.Fatalf("tool block start did not use native call identity: %+v", started)
	}
	if delta := anthropicBlockDelta(message, 2, tool, "input_json_delta", `{"code":`).GetToolArgumentsDelta(); delta == nil || delta.GetItemId() != "call_native" || delta.GetPartialJson() != `{"code":` {
		t.Fatalf("tool input delta was not normalized: %+v", delta)
	}
	if args := anthropicToolArguments(message, 2, tool).GetToolArguments(); args == nil || args.GetItemId() != "call_native" || args.GetArgumentsJson() != `{"code":"text(1)"}` {
		t.Fatalf("tool arguments were not normalized: %+v", args)
	}
	if anthropicItemStarted(message, 3, decodeBlock(`{"type":"compaction","content":"opaque","signature":"sig"}`)) != nil {
		t.Fatal("compaction block must remain protocol evidence")
	}
}

func TestBuildAnthropicRequestAcceptsStoredTextMessage(t *testing.T) {
	conversation := &Context{}
	if err := conversation.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "stored conversation text"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	body, err := testBuildRequest(RequestParams{Context: conversation}, testConfig(), "")
	if err != nil {
		t.Fatal(err)
	}
	message := body.Messages[0]
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(message, &fields); err != nil {
		t.Fatal(err)
	}
	var content []map[string]any
	if err := json.Unmarshal(fields["content"], &content); err != nil {
		t.Fatal(err)
	}
	text := content[0]["text"]
	if text != "stored conversation text" {
		t.Fatalf("stored text was not converted to Anthropic input_text: %+v", message)
	}
}

func TestBuildAnthropicRequestReplaysSignedThinkingBlockUnchanged(t *testing.T) {
	content := json.RawMessage(`{"type":"thinking","thinking":"preserve this","signature":"sig_fixture"}`)
	native := json.RawMessage(`{"id":"msg_signed","type":"message","role":"assistant","model":"claude-test","content":[` + string(content) + `],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":7,"provider_usage":{"fixture":true}},"provider_metadata":{"opaque_sequence":9007199254740993}}`)
	conversation := &Context{}
	if err := conversation.AppendRecords([]json.RawMessage{native}); err != nil {
		t.Fatal(err)
	}
	body, err := testBuildRequest(RequestParams{Context: conversation}, testConfig(), "msg_signed")
	if err != nil {
		t.Fatal(err)
	}
	replayedMessage := body.Messages[0]
	var replayFields map[string]json.RawMessage
	if err := json.Unmarshal(replayedMessage, &replayFields); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal([]json.RawMessage{content})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(replayFields["content"], want) {
		t.Fatalf("signed thinking content changed during replay: got %s want %s", replayFields["content"], want)
	}
	if len(replayFields) != 2 || !bytes.Contains(replayedMessage, []byte(`"role":"assistant"`)) {
		t.Fatalf("response envelope metadata leaked onto the request wire: %s", replayedMessage)
	}
	stored, err := conversation.Records()
	if err != nil || len(stored) != 1 || !bytes.Contains(stored[0], []byte(`"provider_metadata":{"opaque_sequence":9007199254740993}`)) ||
		!bytes.Contains(stored[0], []byte(`"provider_usage":{"fixture":true}`)) {
		t.Fatalf("unknown native response metadata was not retained in storage: records=%s err=%v", wiretest.MustMarshalJSON(t, stored), err)
	}
	if body.Diagnostics == nil || body.Diagnostics.PreviousMessageID == nil || *body.Diagnostics.PreviousMessageID != "msg_signed" {
		t.Fatalf("previous message diagnostics were lost: %+v", body.Diagnostics)
	}
}

func TestAnthropicContextUsesNativeRecordsForToolCallsAndResults(t *testing.T) {
	context := &Context{}
	if err := context.SetRecordOffset(30); err != nil {
		t.Fatal(err)
	}
	assistant := json.RawMessage(`{"id":"msg_tools","type":"message","role":"assistant","content":[{"type":"text","text":"running"},{"type":"tool_use","id":"call_1","name":"exec","input":{"code":"text(1)"},"vendor_field":"kept"}],"stop_reason":"tool_use","usage":{"input_tokens":2,"output_tokens":3},"vendor_metadata":{"fixture":true}}`)
	if err := context.AppendRecords([]json.RawMessage{assistant}); err != nil {
		t.Fatal(err)
	}
	calls, err := context.PendingCalls()
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].Encoding != protocol.ExecEncodingJSON || calls[0].CallID != "call_1" || calls[0].Name != "exec" ||
		calls[0].Input != `{"code":"text(1)"}` || calls[0].SourceRecord != 31 {
		t.Fatalf("native tool_use was not the execution source: %+v", calls)
	}
	records, err := context.Records()
	if err != nil || len(records) != 1 {
		t.Fatalf("tool call created a duplicate canonical record: records=%d err=%v", len(records), err)
	}
	var parts []protocol.ContentPart
	if err := json.Unmarshal([]byte(`[{"type":"input_text","text":"fixture output"},{"type":"input_image","image_url":"data:image/png;base64,AQID"}]`), &parts); err != nil {
		t.Fatal(err)
	}
	for _, failed := range []bool{false, true} {
		branch := context.Clone().(*Context)
		if err := branch.AppendToolResult(calls[0], parts, failed, protocol.RecordOrigin{}); err != nil {
			t.Fatal(err)
		}
		projected, err := branch.ProjectRecords(1)
		if err != nil || len(projected) != 1 {
			t.Fatalf("tool result on the wire: %s, err=%v", projected, err)
		}
		var message struct {
			Content []struct {
				Type    BlockType `json:"type"`
				IsError bool      `json:"is_error"`
				Content []struct {
					Type BlockType `json:"type"`
					Text string    `json:"text"`
				} `json:"content"`
			} `json:"content"`
		}
		if err := json.Unmarshal(projected[0], &message); err != nil {
			t.Fatal(err)
		}
		if len(message.Content) != 1 || message.Content[0].Type != BlockToolResult {
			t.Fatalf("expected one tool result: %s", projected[0])
		}
		result := message.Content[0]
		wantSecond := BlockImage
		if failed {
			wantSecond = BlockText
		}
		if result.IsError != failed || len(result.Content) != 2 ||
			result.Content[0].Type != BlockText || result.Content[0].Text != "fixture output" ||
			result.Content[1].Type != wantSecond {
			t.Fatalf("unexpected tool result for failed=%t: %s", failed, projected[0])
		}
	}
	if err := context.AppendToolResult(calls[0], []protocol.ContentPart{{Type: "input_text", Text: "done"}}, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := context.CheckSettled(); err != nil {
		t.Fatalf("tool result did not settle the call: %v", err)
	}
	if all := slices.Collect(context.CallsAfter(0)); !slices.Equal(all, calls) {
		t.Fatalf("saved calls = %+v, want %+v", all, calls)
	}
	later := []protocol.ContentPart{{Type: "input_text", Text: "later"}}
	if err := context.AppendToolResult(calls[0], later, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	suffix := &Context{}
	if err := suffix.SetRecordOffset(32); err != nil {
		t.Fatal(err)
	}
	archived := protocol.ToolInvocation{CallID: "call_1", Encoding: protocol.ExecEncodingJSON, SourceRecord: 31}
	if err := suffix.AppendArchivedOutput(archived, later); err != nil {
		t.Fatal(err)
	}
	records, err = context.Records()
	if err != nil || len(records) != 3 {
		t.Fatalf("native result/notification records=%d err=%v", len(records), err)
	}
	archivedRecords, err := suffix.RecordsFrom(0)
	if err != nil || len(archivedRecords) != 1 || !bytes.Equal(archivedRecords[0], records[2]) {
		t.Fatalf("archived output = %s, want %s, err=%v", archivedRecords, records[2], err)
	}
	var firstResult, repeatedOutput struct {
		Role    string `json:"role"`
		Content []struct {
			Type    string `json:"type"`
			ToolUse string `json:"tool_use_id"`
			Text    string `json:"text"`
			Content any    `json:"content"`
		} `json:"content"`
	}
	if err := json.Unmarshal(records[1], &firstResult); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(records[2], &repeatedOutput); err != nil {
		t.Fatal(err)
	}
	if firstResult.Role != "user" || len(firstResult.Content) != 1 || firstResult.Content[0].Type != "tool_result" || firstResult.Content[0].ToolUse != "call_1" {
		t.Fatalf("first output was not a native tool_result: %+v", firstResult)
	}
	if bytes.Contains(records[1], []byte(`"is_error"`)) || bytes.Contains(records[2], []byte(`"is_error"`)) {
		t.Fatalf("success or notification was marked failed: %s", records[1:])
	}
	if repeatedOutput.Role != "user" || len(repeatedOutput.Content) != 1 || repeatedOutput.Content[0].Type != "text" ||
		!strings.HasPrefix(repeatedOutput.Content[0].Text, "Asynchronous output from exec call call_1:\n") {
		t.Fatalf("repeated output was not native user text: %+v", repeatedOutput)
	}
}

func TestAnthropicPendingEffortRestoresAfterNewUserAndPreservesSignedPrefix(t *testing.T) {
	thinking := json.RawMessage(`{"type":"thinking","thinking":"keep this signed prefix","signature":"sig_fixture","unknown_block_field":{"keep":true}}`)
	message := json.RawMessage(`{"id":"msg_signed","type":"message","role":"assistant","content":[` + string(thinking) + `],"stop_reason":"end_turn","usage":{"input_tokens":4,"output_tokens":5,"unknown_usage":17},"provider_unknown":{"keep":"yes"}}`)
	effort := "high"
	context := &Context{messages: []protocol.ContextRecord{{Native: message}}, PendingEffort: &effort}
	wire, err := json.Marshal(context)
	if err != nil {
		t.Fatal(err)
	}
	var restored Context
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.PendingEffort == nil || *restored.PendingEffort != "high" {
		t.Fatalf("pending effort was not persisted: %s", wire)
	}
	environment := protocol.RecordOrigin{Kind: protocol.RecordOriginEnvironment, ObjectID: "env"}
	if err := restored.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: "workspace changed"}}, true, environment); err != nil {
		t.Fatal(err)
	}
	if err := restored.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: "recovered"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if restored.RecordCount() != 3 || restored.PendingEffort == nil || restored.OriginAt(1) != environment {
		t.Fatalf("environment or notice consumed deferred effort: %+v", restored)
	}
	explicit := restored.Clone().(*Context)
	if err := explicit.ChangeEffort("low"); err != nil {
		t.Fatal(err)
	}
	user := protocol.RecordOrigin{Kind: protocol.RecordOriginUserInput, SourceID: "next"}
	for _, state := range []*Context{explicit, &restored} {
		if err := state.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "new turn"}}, user); err != nil {
			t.Fatal(err)
		}
		if state.PendingEffort != nil || state.RecordCount() != 5 {
			t.Fatalf("expected exactly one effort control: %+v", state)
		}
	}
	if explicit.OriginAt(4) != user || !bytes.Contains(explicit.messages[3].Native, []byte(`"effort":"low"`)) || restored.OriginAt(3) != user {
		t.Fatalf("effort override or input order changed: explicit=%s restored=%s", wiretest.MustMarshalJSON(t, explicit), wiretest.MustMarshalJSON(t, &restored))
	}
	if !bytes.Equal(restored.messages[0].Native, message) {
		t.Fatalf("signed prefix or provider metadata changed: %s", restored.messages[0].Native)
	}
	var control struct {
		Role         string `json:"role"`
		Content      []any  `json:"content"`
		OutputConfig struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
	}
	if err := json.Unmarshal(restored.messages[4].Native, &control); err != nil {
		t.Fatal(err)
	}
	if control.Role != "system" || len(control.Content) != 0 || control.OutputConfig.Effort != "high" {
		t.Fatalf("restored effort control has wrong native shape: %+v", control)
	}
}

func TestAnthropicContextRejectsUnsupportedAndDuplicateNativeCalls(t *testing.T) {
	if err := (&Context{}).AppendRecords([]json.RawMessage{json.RawMessage(`{"role":"developer","content":[]}`)}); err == nil {
		t.Fatal("unsupported native message role was accepted")
	}
	duplicate := json.RawMessage(`{"role":"assistant","content":[{"type":"tool_use","id":"same","name":"exec","input":{}},{"type":"tool_use","id":"same","name":"exec","input":{}}],"stop_reason":"tool_use"}`)
	context := &Context{}
	if err := context.AppendRecords([]json.RawMessage{duplicate}); err != nil {
		t.Fatal(err)
	}
	if _, err := context.PendingCalls(); err == nil {
		t.Fatal("duplicate native tool call IDs were accepted")
	}
	unknown := &Context{}
	if err := unknown.AppendRecords([]json.RawMessage{json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"missing","content":"x"}]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := unknown.PendingCalls(); err == nil {
		t.Fatal("orphan native tool result was accepted")
	}
	// The original two-pass lookup resolved tool uses across all records,
	// including a result that preceded the matching call.
	fork := unknown.Clone()
	if err := fork.AppendRecords([]json.RawMessage{json.RawMessage(`{"role":"assistant","content":[{"type":"tool_use","name":"exec","id":"missing","input":{}}]}`)}); err != nil {
		t.Fatal(err)
	}
	if err := fork.CheckSettled(); err != nil {
		t.Fatalf("deferred result did not resolve: %v", err)
	}
	if _, err := unknown.PendingCalls(); err == nil {
		t.Fatal("resolving fork changed orphan handling on original")
	}
	if err := json.Unmarshal([]byte(`{"messages":[],"unknown_context_field":true}`), &Context{}); err == nil {
		t.Fatal("unknown Anthropic context state was accepted")
	}
}

func TestAnthropicFragmentedEagerToolInputIsNotPublishedBeforeTerminalMessage(t *testing.T) {
	partial := wiretest.SSEEventStream(
		`{"type":"message_start","message":{"id":"msg_partial","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_partial","name":"exec","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"code\":\"text(1)\""}}`,
	)
	response, err := ReadStream(context.Background(), strings.NewReader(partial), nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if response != nil || !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureTruncated {
		t.Fatalf("partial eager input became executable or lost its truncated outcome: response=%+v err=%v", response, err)
	}

	complete := wiretest.SSEEventStream(
		`{"type":"message_start","message":{"id":"msg_complete","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_complete","name":"exec","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"code\":"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"text(1)\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	)
	response, err = ReadStream(context.Background(), strings.NewReader(complete), nil, false, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	context := &Context{}
	if err := context.AppendRecords([]json.RawMessage{response.Message}); err != nil {
		t.Fatal(err)
	}
	calls, err := context.PendingCalls()
	if err != nil || len(calls) != 1 || calls[0].CallID != "call_complete" || calls[0].Input != `{"code":"text(1)"}` {
		t.Fatalf("complete fragmented input was not derived from the native message: calls=%+v err=%v", calls, err)
	}
}

const (
	streamStart  = `{"type":"message_start","message":{"id":"msg_fixture","role":"assistant","content":[],"usage":{"input_tokens":1}}}`
	toolStart    = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_fixture","name":"exec","input":{}}}`
	toolPartial  = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"code\":\"text("}}`
	toolComplete = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"code\":\"text(1)\"}"}}`
	textStart    = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`
	textDelta    = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`
	blockStop    = `{"type":"content_block_stop","index":0}`
	streamStop   = `{"type":"message_stop"}`
)

func TestAnthropicStreamFailureKinds(t *testing.T) {
	stopDelta := func(reason string) string {
		return fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":1}}`, reason)
	}
	errorEvent := func(errorType string) string {
		return fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":"fixture"}}`, errorType)
	}
	for _, test := range []struct {
		name   string
		events []string
		want   protocol.ProviderFailureKind
	}{
		{"overloaded error event", []string{streamStart, errorEvent("overloaded_error")}, protocol.ProviderFailureOverloaded},
		{"api error event", []string{streamStart, errorEvent("api_error")}, protocol.ProviderFailureServerError},
		{"rate limit error event", []string{streamStart, errorEvent("rate_limit_error")}, protocol.ProviderFailureRateLimited},
		{"billing error event", []string{streamStart, errorEvent("billing_error")}, protocol.ProviderFailureQuotaExhausted},
		{"invalid request error event", []string{streamStart, errorEvent("invalid_request_error")}, protocol.ProviderFailureRejected},
		{"unknown error event", []string{streamStart, errorEvent("fixture_unknown_error")}, protocol.ProviderFailureRejected},
		{"stream ends before message_stop", []string{streamStart, textStart, textDelta}, protocol.ProviderFailureTruncated},
		{"max_tokens", []string{streamStart, textStart, textDelta, blockStop, stopDelta("max_tokens"), streamStop}, protocol.ProviderFailureOutputLimit},
		{"refusal", []string{streamStart, textStart, textDelta, blockStop, stopDelta("refusal"), streamStop}, protocol.ProviderFailureRefusal},
		{"model_context_window_exceeded", []string{streamStart, textStart, textDelta, blockStop, stopDelta("model_context_window_exceeded"), streamStop}, protocol.ProviderFailureContextOverflow},
		{"pause_turn", []string{streamStart, textStart, textDelta, blockStop, stopDelta("pause_turn"), streamStop}, protocol.ProviderFailureMalformedOutput},
		{"stop_sequence", []string{streamStart, textStart, textDelta, blockStop, stopDelta("stop_sequence"), streamStop}, protocol.ProviderFailureMalformedOutput},
		{"unknown stop reason", []string{streamStart, textStart, textDelta, blockStop, stopDelta("fixture_unknown_stop"), streamStop}, protocol.ProviderFailureMalformedOutput},
		{"end_turn with tool use", []string{streamStart, toolStart, toolComplete, blockStop, stopDelta("end_turn"), streamStop}, protocol.ProviderFailureMalformedOutput},
		{"incomplete tool input then max_tokens", []string{streamStart, toolStart, toolPartial, blockStop, stopDelta("max_tokens"), streamStop}, protocol.ProviderFailureOutputLimit},
		{"incomplete tool input then tool_use", []string{streamStart, toolStart, toolPartial, blockStop, stopDelta("tool_use"), streamStop}, protocol.ProviderFailureMalformedOutput},
		{"incomplete tool input then end_turn", []string{streamStart, toolStart, toolPartial, blockStop, stopDelta("end_turn"), streamStop}, protocol.ProviderFailureMalformedOutput},
		{"incomplete tool input then stream ends", []string{streamStart, toolStart, toolPartial, blockStop}, protocol.ProviderFailureTruncated},
		{"delta before message_start", []string{textDelta}, protocol.ProviderFailureMalformedOutput},
		{"event is not JSON", []string{streamStart, `{"type":`}, protocol.ProviderFailureMalformedOutput},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := ReadStream(t.Context(), strings.NewReader(wiretest.SSEEventStream(test.events...)), nil, false, protocol.ProviderHooks{})
			var failure *protocol.ProviderFailure
			if response != nil || !errors.As(err, &failure) || failure.Kind != test.want {
				t.Fatalf("response=%+v err=%v; want provider failure kind %s", response, err, test.want)
			}
		})
	}
}

func TestAnthropicContextTokens(t *testing.T) {
	known := func(tokens int) *int { return &tokens }
	for _, test := range []struct {
		name       string
		startUsage string
		endUsage   string
		want       *int
	}{
		{"input, output and cache counts", `{"input_tokens":10,"cache_creation_input_tokens":3,"cache_read_input_tokens":null}`, `{"output_tokens":4,"cache_read_input_tokens":5}`, known(22)},
		{"absent cache counts", `{"input_tokens":10}`, `{"output_tokens":4}`, known(14)},
		{"missing input tokens", `{}`, `{"output_tokens":4}`, nil},
		{"missing output tokens", `{"input_tokens":10}`, `{}`, nil},
		{"non-integer count", `{"input_tokens":10,"cache_read_input_tokens":"5"}`, `{"output_tokens":4}`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := ReadStream(t.Context(), strings.NewReader(wiretest.SSEEventStream(
				`{"type":"message_start","message":{"id":"msg_fixture","role":"assistant","content":[],"usage":`+test.startUsage+`}}`,
				textStart, textDelta, blockStop,
				`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":`+test.endUsage+`}`,
				streamStop,
			)), nil, false, protocol.ProviderHooks{})
			if err != nil {
				t.Fatal(err)
			}
			if (response.ContextTokens == nil) != (test.want == nil) || (test.want != nil && *response.ContextTokens != *test.want) {
				t.Fatalf("ContextTokens = %v, want %v", response.ContextTokens, test.want)
			}
		})
	}
}

func TestAnthropicRetryableHTTPStatusesCarryRetryAfter(t *testing.T) {
	for _, status := range []int{http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "9")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"error":"fixture"}`)
			}))
			defer server.Close()
			_, err := Sample(t.Context(), server.Client(), server.URL, testConfig(), []byte(`{}`), nil, map[string]string{"x-api-key": "fixture-key"}, false, protocol.ProviderHooks{})
			var failure *protocol.ProviderFailure
			if !errors.As(err, &failure) || failure.RetryAfter != 9*time.Second {
				t.Fatalf("HTTP %d error=%v, want provider failure with Retry-After 9s", status, err)
			}
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }))
	defer server.Close()
	_, err := Sample(t.Context(), server.Client(), server.URL, testConfig(), []byte(`{}`), nil, map[string]string{"x-api-key": "fixture-key"}, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureRejected {
		t.Fatalf("HTTP 400 error=%v, want a provider rejection", err)
	}
}

type observedProviderEvidence struct {
	providertest.EvidenceRecorder
	observations []*eventpb.Event
	progress     []bool
}

func (r *observedProviderEvidence) RecordBatch(ctx context.Context, records []protocol.EvidenceRecord) error {
	for _, record := range records {
		r.observations = append(r.observations, record.Observations...)
		r.progress = append(r.progress, record.SemanticProgress)
	}
	return r.EvidenceRecorder.RecordBatch(ctx, records)
}

// streamEventProgress returns the semantic progress of each recorded stream event whose raw wire
// event contains marker.
func (r *observedProviderEvidence) streamEventProgress(marker string) []bool {
	var progress []bool
	for index, payload := range r.Payloads {
		if event, ok := payload.(streamEvent); ok && strings.Contains(event.WireEvent, marker) {
			progress = append(progress, r.progress[index])
		}
	}
	return progress
}

func TestAnthropicToolInputDeltasAreObservedSemanticProgress(t *testing.T) {
	stream := wiretest.SSEEventStream(
		`{"type":"message_start","message":{"id":"msg_args","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_args","name":"exec","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"code\":"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"text(1)\"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	)
	recorder := &observedProviderEvidence{}
	if _, err := ReadStream(t.Context(), strings.NewReader(stream), recorder, false, protocol.ProviderHooks{}); err != nil {
		t.Fatal(err)
	}
	var partials []string
	for _, observation := range recorder.observations {
		if delta := observation.GetToolArgumentsDelta(); delta != nil {
			if delta.GetItemId() != "call_args" {
				t.Fatalf("tool arguments delta item=%q, want call_args", delta.GetItemId())
			}
			partials = append(partials, delta.GetPartialJson())
		}
	}
	if !slices.Equal(partials, []string{`{"code":`, `"text(1)"}`}) {
		t.Fatalf("tool arguments deltas=%q, want each streamed input fragment", partials)
	}
	if progress := recorder.streamEventProgress("input_json_delta"); !slices.Equal(progress, []bool{true, true}) {
		t.Fatalf("input_json_delta semantic progress=%v, want both deltas to reset the idle budget", progress)
	}
}

func TestAnthropicIgnoresUnknownStreamEvents(t *testing.T) {
	stream := wiretest.SSEEventStream(
		`{"type":"message_start","message":{"id":"msg_future","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
		`{"type":"future_stream_event","detail":"fixture"}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"answer"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	)
	recorder := &observedProviderEvidence{}
	response, err := ReadStream(t.Context(), strings.NewReader(stream), recorder, false, protocol.ProviderHooks{})
	if err != nil || response == nil || !strings.Contains(string(response.Message), "answer") {
		t.Fatalf("stream with an unknown event: response=%+v err=%v", response, err)
	}
	if progress := recorder.streamEventProgress("future_stream_event"); !slices.Equal(progress, []bool{false}) {
		t.Fatalf("unknown event evidence progress=%v, want one recorded event without semantic progress", progress)
	}
}

func TestAnthropicPersistsParsedStreamEvidence(t *testing.T) {
	const stream = "data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_capture\",\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":1}}}\n\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"parsed\"}}\n\n" +
		"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
		"data: {\"type\":\"message_stop\"}\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, stream)
	}))
	defer server.Close()

	recorder := &observedProviderEvidence{}
	response, err := Sample(t.Context(), server.Client(), server.URL, testConfig(), []byte(`{}`), recorder, map[string]string{"x-api-key": "fixture-key"}, false, protocol.ProviderHooks{})
	if err != nil || response == nil {
		t.Fatalf("response=%+v error=%v", response, err)
	}
	if !recorder.HeadRecorded || recorder.SemanticProgress == 0 {
		t.Fatalf("head=%t semantic progress=%d", recorder.HeadRecorded, recorder.SemanticProgress)
	}
	if !strings.Contains(string(response.Message), "parsed") || !slices.ContainsFunc(recorder.observations, func(event *eventpb.Event) bool { return event.GetTextDelta().GetText() == "parsed" }) {
		t.Fatalf("native response or observations were lost: response=%s observations=%v", response.Message, recorder.observations)
	}
	if len(recorder.Payloads) != 7 {
		t.Fatalf("expected only the response head and six parsed events, got %v", recorder.Payloads)
	}
	for _, payload := range recorder.Payloads[1:] {
		if _, ok := payload.(streamEvent); !ok {
			t.Fatalf("unexpected evidence %T", payload)
		}
	}
}

func TestAnthropicHTTPErrorDoesNotPersistResponseBody(t *testing.T) {
	const body = "malformed private provider diagnostic"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("request-id", "req_anthropic_fixture")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()

	recorder := &providertest.EvidenceRecorder{}
	_, err := Sample(t.Context(), server.Client(), server.URL, testConfig(), []byte(`{}`), recorder, map[string]string{"x-api-key": "fixture-key"}, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureRejected {
		t.Fatalf("HTTP 400 error=%v, want a provider rejection", err)
	}
	if reason := err.Error(); !strings.Contains(reason, "HTTP 400") || !strings.Contains(reason, "req_anthropic_fixture") || strings.Contains(reason, body) {
		t.Fatalf("failure reason %q, want status and request ID without the non-JSON body", reason)
	}
	if !recorder.HeadRecorded || len(recorder.Payloads) != 1 {
		t.Fatalf("head=%t payloads=%v, want only durable response metadata", recorder.HeadRecorded, recorder.Payloads)
	}
	head, ok := recorder.Payloads[0].(protocol.HTTPResponseHead)
	if !ok || head.HTTPStatus != http.StatusBadRequest || head.ProviderRequestID != "req_anthropic_fixture" {
		t.Fatalf("response metadata=%+v (%T), want HTTP 400 and request ID", recorder.Payloads[0], recorder.Payloads[0])
	}
}

func TestAnthropicSemanticProgressResetsIdleBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sseClient := providertest.SSEClient(func(stream providertest.SSEStream, r *http.Request) {
			stream.Data(`{"type":"message_start","message":{"id":"msg_progress","role":"assistant","content":[],"usage":{"input_tokens":1}}}`)
			stream.Data(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
			for range 5 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(20 * time.Millisecond):
				}
				stream.Data(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"piece"}}`)
			}
			stream.Data(`{"type":"content_block_stop","index":0}`)
			stream.Data(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`)
			stream.Data(`{"type":"message_stop"}`)
		})

		ctx, hooks, progress := providertest.IdleBudget(t, 70*time.Millisecond)
		recorder := &providertest.EvidenceRecorder{}
		response, err := Sample(ctx, providerio.WithProviderResponseHeaderTimeout(sseClient, 250*time.Millisecond), "https://fixture.invalid", testConfig(), []byte(`{}`), recorder, map[string]string{"x-api-key": "fixture-key"}, false, hooks)
		if err != nil {
			t.Fatal(err)
		}
		if response == nil || recorder.SemanticProgress != 10 || progress.Load() != 10 {
			t.Fatalf("response=%v, semantic progress writes=%d, idle callbacks=%d", response, recorder.SemanticProgress, progress.Load())
		}
		if !recorder.HeadRecorded {
			t.Fatal("response head was not persisted before streaming")
		}
	})
}

func TestAnthropicPingsAndEmptyDeltasDoNotResetIdleBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sseClient := providertest.SSEClient(func(stream providertest.SSEStream, r *http.Request) {
			stream.Data(`{"type":"message_start","message":{"id":"msg_idle","role":"assistant","content":[],"usage":{"input_tokens":1}}}`)
			stream.Data(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
			for index := range 20 {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(8 * time.Millisecond):
				}
				if index%2 == 0 {
					stream.Data(`{"type":"ping"}`)
				} else {
					stream.Data(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":""}}`)
				}
			}
		})

		ctx, hooks, progress := providertest.IdleBudget(t, 45*time.Millisecond)
		recorder := &observedProviderEvidence{}
		_, err := Sample(ctx, providerio.WithProviderResponseHeaderTimeout(sseClient, time.Second), "https://fixture.invalid", testConfig(), []byte(`{}`), recorder, map[string]string{"x-api-key": "fixture-key"}, false, hooks)
		var timeout *protocol.ProviderPhaseTimeoutError
		if !errors.As(err, &timeout) || timeout.Phase != protocol.ProviderTimeoutSemanticIdle {
			t.Fatalf("ping-only stream error=%v, want semantic-idle timeout", err)
		}
		if recorder.SemanticProgress != 2 || progress.Load() != 2 {
			t.Fatalf("ping/empty-delta stream reported %d progress writes and %d idle callbacks, want only message and block start", recorder.SemanticProgress, progress.Load())
		}
		if !recorder.HeadRecorded || len(recorder.streamEventProgress(`"type":"ping"`)) == 0 {
			t.Fatalf("timeout lost parsed ping evidence: head=%t payloads=%v", recorder.HeadRecorded, recorder.Payloads)
		}
	})
}

func TestAnthropicCompactionUsesProviderPhaseHooks(t *testing.T) {
	server := providertest.SSEServer(t, func(stream providertest.SSEStream, _ *http.Request) {
		stream.Data(`{"type":"message_start","message":{"id":"msg_compact","role":"assistant","content":[],"usage":{"input_tokens":1}}}`)
		stream.Data(`{"type":"content_block_start","index":0,"content_block":{"type":"compaction","content":"summary","signature":"sig_fixture"}}`)
		stream.Data(`{"type":"content_block_stop","index":0}`)
		stream.Data(`{"type":"message_delta","delta":{"stop_reason":"compaction"},"usage":{"output_tokens":1}}`)
		stream.Data(`{"type":"message_stop"}`)
	})

	ctx, hooks, stop := providerio.WithProviderIdleTimeout(t.Context(), 120*time.Millisecond)
	defer stop()
	recorder := &providertest.EvidenceRecorder{}
	response, err := Sample(ctx, providerio.WithProviderResponseHeaderTimeout(server.Client(), time.Second), server.URL, testConfig(), []byte(`{}`), recorder, map[string]string{"x-api-key": "fixture-key"}, true, hooks)
	if err != nil {
		t.Fatal(err)
	}
	if response == nil || !recorder.HeadRecorded || recorder.SemanticProgress != 5 {
		t.Fatalf("compaction response=%v, durable response head=%t, semantic progress writes=%d", response, recorder.HeadRecorded, recorder.SemanticProgress)
	}
}

func TestAnthropicRejectsUnsupportedOutputBlocks(t *testing.T) {
	stream := wiretest.SSEEventStream(
		`{"type":"message_start","message":{"id":"msg_unknown","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"tool_unknown","name":"private-sentinel"}}`,
	)
	response, err := ReadStream(context.Background(), strings.NewReader(stream), nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if response != nil || !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput || failure.Message == "" {
		t.Fatalf("unsupported output block outcome=%+v err=%v; want malformed output", response, err)
	}
	if strings.Contains(err.Error(), "private-sentinel") {
		t.Fatalf("failure reason %q leaked streamed events", err.Error())
	}
}

func TestAnthropicCompactionRequiresContentAndSignature(t *testing.T) {
	original := &Context{}
	if err := original.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: strings.Repeat("original ", 50)}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	plan := &CompactionPlan{original: original, cut: 1}
	for name, block := range map[string]string{
		"missing content":   `{"type":"compaction","signature":"sig_fixture"}`,
		"missing signature": `{"type":"compaction","content":"summary"}`,
	} {
		t.Run(name, func(t *testing.T) {
			stream := wiretest.SSEEventStream(
				`{"type":"message_start","message":{"id":"msg_compaction","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
				fmt.Sprintf(`{"type":"content_block_start","index":0,"content_block":%s}`, block),
				`{"type":"content_block_stop","index":0}`,
				`{"type":"message_delta","delta":{"stop_reason":"compaction"},"usage":{"output_tokens":1}}`,
				`{"type":"message_stop"}`,
			)
			response, err := ReadStream(context.Background(), strings.NewReader(stream), nil, true, protocol.ProviderHooks{})
			var failure *protocol.ProviderFailure
			if response != nil || !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput {
				t.Fatalf("invalid compaction outcome=%+v err=%v; want malformed output", response, err)
			}
			var known *protocol.KnownFailureError
			record := json.RawMessage(fmt.Sprintf(`{"role":"assistant","content":[%s],"stop_reason":"compaction"}`, block))
			if replacement, err := plan.Apply([]json.RawMessage{record}, nil, nil, "compaction"); replacement != nil || !errors.As(err, &known) {
				t.Fatalf("replayed compaction outcome=%+v err=%v; want known rejection", replacement, err)
			}
		})
	}
}

// TestAnthropicRequestWireBytes pins the exact request and compaction bodies; prompt caching keys
// on the rendered prefix, so a serialization change invalidates cached prefixes.
func TestAnthropicRequestWireBytes(t *testing.T) {
	conversation := &Context{}
	if err := conversation.ChangeEffort("low"); err != nil {
		t.Fatal(err)
	}
	image := json.RawMessage(`{"type":"input_image","image_url":"data:image/png;base64,aGVsbG8="}`)
	if err := conversation.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "inspect this"}, {Type: "input_image", Raw: image}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := conversation.AppendRecords([]json.RawMessage{json.RawMessage(`{"id":"msg_tool","type":"message","role":"assistant","content":[{"type":"tool_use","id":"call_wire","name":"exec","input":{"code":"text(1)"}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`)}); err != nil {
		t.Fatal(err)
	}
	calls, err := conversation.PendingCalls()
	if err != nil {
		t.Fatal(err)
	}
	if err := conversation.AppendToolResult(calls[0], []protocol.ContentPart{{Type: "input_text", Text: "1"}}, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	for index, text := range []string{"first answer", "second answer"} {
		if index > 0 {
			if err := conversation.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "again"}}, protocol.RecordOrigin{}); err != nil {
				t.Fatal(err)
			}
		}
		record := fmt.Sprintf(`{"id":"msg_%d","type":"message","role":"assistant","content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`, index, text)
		if err := conversation.AppendRecords([]json.RawMessage{json.RawMessage(record)}); err != nil {
			t.Fatal(err)
		}
	}
	instructions := "Follow the fixture rules."
	params := RequestParams{Context: conversation, Model: "claude-test", Effort: "high", Instructions: &instructions, Tools: testToolSurface()}
	config := testConfig()
	config.Compaction = &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(2048), KeepRecentTurns: proto.Int32(1)}
	system := string(wiretest.MustMarshalJSON(t, protocol.BaseInstructions+"\n\n"+instructions))
	for _, test := range []struct {
		name string
		body func() (any, error)
		want string
	}{
		{name: "request", body: func() (any, error) { return BuildRequest(params, config, "msg_1") }, want: `{"cache_control":{"ttl":"1h","type":"ephemeral"},"diagnostics":{"previous_message_id":"msg_1"},"max_tokens":4096,"messages":[{"content":[],"output_config":{"effort":"low"},"role":"system"},{"content":[{"text":"inspect this","type":"text"},{"source":{"data":"aGVsbG8=","media_type":"image/png","type":"base64"},"type":"image"}],"role":"user"},{"content":[{"type":"tool_use","id":"call_wire","name":"exec","input":{"code":"text(1)"}}],"role":"assistant"},{"content":[{"content":[{"text":"1","type":"text"}],"tool_use_id":"call_wire","type":"tool_result"}],"role":"user"},{"content":[{"type":"text","text":"first answer"}],"role":"assistant"},{"content":[{"text":"again","type":"text"}],"role":"user"},{"content":[{"type":"text","text":"second answer"}],"role":"assistant"}],"model":"claude-test","output_config":{"effort":"high"},"stream":true,"system":"<system>","thinking":{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"error"}},"tools":[{"description":"Execute code in the sampler-owned environment.","eager_input_streaming":true,"input_schema":{"additionalProperties":false,"properties":{"cell_id":{"type":"string"},"code":{"type":"string"},"yield_time_ms":{"type":"integer"}},"type":"object"},"name":"exec","strict":true}]}`},
		{name: "request without previous message", body: func() (any, error) { return BuildRequest(params, config, "") }, want: `{"cache_control":{"ttl":"1h","type":"ephemeral"},"diagnostics":{"previous_message_id":null},"max_tokens":4096,"messages":[{"content":[],"output_config":{"effort":"low"},"role":"system"},{"content":[{"text":"inspect this","type":"text"},{"source":{"data":"aGVsbG8=","media_type":"image/png","type":"base64"},"type":"image"}],"role":"user"},{"content":[{"type":"tool_use","id":"call_wire","name":"exec","input":{"code":"text(1)"}}],"role":"assistant"},{"content":[{"content":[{"text":"1","type":"text"}],"tool_use_id":"call_wire","type":"tool_result"}],"role":"user"},{"content":[{"type":"text","text":"first answer"}],"role":"assistant"},{"content":[{"text":"again","type":"text"}],"role":"user"},{"content":[{"type":"text","text":"second answer"}],"role":"assistant"}],"model":"claude-test","output_config":{"effort":"high"},"stream":true,"system":"<system>","thinking":{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"error"}},"tools":[{"description":"Execute code in the sampler-owned environment.","eager_input_streaming":true,"input_schema":{"additionalProperties":false,"properties":{"cell_id":{"type":"string"},"code":{"type":"string"},"yield_time_ms":{"type":"integer"}},"type":"object"},"name":"exec","strict":true}]}`},
		{name: "compaction", body: func() (any, error) {
			plan, err := PrepareCompaction(params, config, "msg_1", "high")
			if err != nil {
				return nil, err
			}
			return plan.Body, nil
		}, want: `{"cache_control":{"ttl":"1h","type":"ephemeral"},"compaction":{"type":"summarize"},"diagnostics":{"previous_message_id":"msg_1"},"max_tokens":2048,"messages":[{"content":[],"output_config":{"effort":"low"},"role":"system"},{"content":[{"text":"inspect this","type":"text"},{"source":{"data":"aGVsbG8=","media_type":"image/png","type":"base64"},"type":"image"}],"role":"user"},{"content":[{"type":"tool_use","id":"call_wire","name":"exec","input":{"code":"text(1)"}}],"role":"assistant"},{"content":[{"content":[{"text":"1","type":"text"}],"tool_use_id":"call_wire","type":"tool_result"}],"role":"user"},{"content":[{"type":"text","text":"first answer"}],"role":"assistant"}],"model":"claude-test","output_config":{"effort":"high"},"stream":true,"system":"<system>","thinking":{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"error"}},"tools":[{"description":"Execute code in the sampler-owned environment.","eager_input_streaming":true,"input_schema":{"additionalProperties":false,"properties":{"cell_id":{"type":"string"},"code":{"type":"string"},"yield_time_ms":{"type":"integer"}},"type":"object"},"name":"exec","strict":true}]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			body, err := test.body()
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Replace(string(wiretest.MustMarshalJSON(t, body)), system, `"<system>"`, 1)
			if got != test.want {
				t.Fatalf("wire body changed:\ngot  %s\nwant %s", got, test.want)
			}
		})
	}
}

func TestAnthropicBufferedErrorFlushesEvidence(t *testing.T) {
	sink := &providertest.EvidenceRecorder{}
	input := wiretest.SSEEventStream(`{"type":"ping"}`, `{"type":"ping"}`, `{"type":"error"}`)
	_, err := ReadStream(t.Context(), strings.NewReader(input), sink, false, protocol.ProviderHooks{})
	if !errors.As(err, new(*protocol.ProviderFailure)) || len(sink.Batches) != 1 || sink.Batches[0] != 3 {
		t.Fatalf("batches %v, err %v", sink.Batches, err)
	}
}

func TestAnthropicStreamErrorReasonIsBoundedProviderError(t *testing.T) {
	long := "provider-diagnostic " + strings.Repeat("x", 2000)
	input := wiretest.SSEEventStream(`{"type":"ping","private":"private-sentinel"}`,
		`{"type":"error","error":{"type":"overloaded_error","message":"`+long+`"}}`)
	_, err := ReadStream(t.Context(), strings.NewReader(input), nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || !strings.Contains(err.Error(), "overloaded_error: provider-diagnostic") || len(err.Error()) > 500 || strings.Contains(err.Error(), "private-sentinel") {
		t.Fatalf("stream error event failure=%q, want a provider failure with a bounded provider error and no stream events", err)
	}
}

// Cache diagnostics compare against the immediately previous /v1/messages response. Right after a
// compaction, that is the compaction response, even when no ordinary assistant message survives.
func TestPreviousMessageIDIsTheLatestResponseIncludingCompaction(t *testing.T) {
	conversation := &Context{}
	if err := conversation.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "fixture request"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if got := PreviousMessageID(conversation); got != "" {
		t.Fatalf("previous ID without a response = %q", got)
	}
	if err := conversation.AppendRecords([]json.RawMessage{
		json.RawMessage(`{"id":"msg_fixture_answer","type":"message","role":"assistant","content":[{"type":"text","text":"fixture answer"}],"stop_reason":"end_turn"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if got := PreviousMessageID(conversation); got != "msg_fixture_answer" {
		t.Fatalf("previous ID after a response = %q", got)
	}
	compacted := &Context{}
	if err := compacted.AppendRecords([]json.RawMessage{
		json.RawMessage(`{"id":"msg_fixture_compaction","type":"message","role":"assistant","content":[{"type":"compaction","content":"fixture summary","signature":"sig_fixture"}],"stop_reason":"compaction"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if got := PreviousMessageID(compacted); got != "msg_fixture_compaction" {
		t.Fatalf("previous ID after compaction = %q", got)
	}
}
