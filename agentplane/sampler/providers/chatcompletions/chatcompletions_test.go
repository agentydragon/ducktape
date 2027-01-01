package chatcompletions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

type observationSink struct {
	batches  []int
	events   []*eventpb.Event
	progress []bool
	head     bool
	payloads []protocol.ProviderEvidence
}

func (s *observationSink) RecordBatch(_ context.Context, records []protocol.EvidenceRecord) error {
	s.batches = append(s.batches, len(records))
	for _, r := range records {
		s.events = append(s.events, r.Observations...)
		s.progress = append(s.progress, r.SemanticProgress)
		s.payloads = append(s.payloads, r.Payload)
		switch r.Payload.(type) {
		case protocol.HTTPResponseHead:
			s.head = true
		}
	}
	return nil
}

func TestProviderPersistsParsedEventsWithoutTransportBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"chat_fixture\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"parsed\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	sink := &observationSink{}
	result, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), sink, nil, false, protocol.ProviderHooks{})
	if err != nil || result == nil {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	if !sink.head || len(sink.payloads) != 3 {
		t.Fatalf("expected only the response head, chunk and completion, got %v", sink.payloads)
	}
	for _, payload := range sink.payloads[1:] {
		if _, ok := payload.(frame); !ok {
			t.Fatalf("unexpected evidence %T", payload)
		}
	}
	if len(sink.events) == 0 || !slices.ContainsFunc(sink.events, func(event *eventpb.Event) bool { return event.GetTextDelta().GetText() == "parsed" }) {
		t.Fatalf("parsed observations were lost: %v", sink.events)
	}
}

func TestProviderHTTPErrorDoesNotPersistResponseBody(t *testing.T) {
	const body = "malformed private provider diagnostic"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("x-request-id", "req_chat_fixture")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	sink := &observationSink{}
	_, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), sink, nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureRejected {
		t.Fatalf("HTTP 400 error=%v, want a provider rejection", err)
	}
	if reason := err.Error(); !strings.Contains(reason, "HTTP 400") || !strings.Contains(reason, "req_chat_fixture") || strings.Contains(reason, body) {
		t.Fatalf("failure reason %q, want status and request ID without the non-JSON body", reason)
	}
	if !sink.head || len(sink.payloads) != 1 {
		t.Fatalf("head=%t payloads=%v, want only durable response metadata", sink.head, sink.payloads)
	}
	head, ok := sink.payloads[0].(protocol.HTTPResponseHead)
	if !ok || head.HTTPStatus != http.StatusBadRequest || head.ProviderRequestID != "req_chat_fixture" {
		t.Fatalf("response metadata=%+v (%T), want HTTP 400 and request ID", sink.payloads[0], sink.payloads[0])
	}
}

func TestProviderRetryAfterSurvivesHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, "private rate limit details")
	}))
	defer server.Close()

	_, err := Sample(t.Context(), server.Client(), server.URL, "Bearer fixture", []byte(`{}`), &observationSink{}, nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureRateLimited || failure.RetryAfter != 5*time.Second {
		t.Fatalf("HTTP 429 error=%v, want rate-limited failure with Retry-After 5s", err)
	}
}

const compactionTestPrompt = "Write a handoff."

var compactionTestReplacement = &samplerconfig.ChatCompactionReplacement{
	MessageRole: samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT.Enum(), Template: proto.String("Summary of earlier conversation:\n{{.Summary}}"),
}

func compactionConfig(maxTokens, keepRecentTokens int, prompt string, replacement *samplerconfig.ChatCompactionReplacement) *samplerconfig.ChatCompaction {
	return &samplerconfig.ChatCompaction{
		MaxTokens: proto.Int32(int32(maxTokens)), KeepRecentTokens: proto.Int32(int32(keepRecentTokens)),
		SummaryPromptTemplate: proto.String(prompt), Replacement: replacement,
	}
}

func TestStreamingReasoningObservations(t *testing.T) {
	frames := []string{
		`{"id":"chat","choices":[{"delta":{"role":"assistant"}}]}`,
		`{"id":"chat","choices":[{"delta":{"reasoning_content":"First "}}]}`,
		`{"id":"chat","choices":[{"delta":{"reasoning_content":"thought","content":"An"}}]}`,
		`{"choices":[{"delta":{"content":"swer"}}]}`,
		`{"id":"chat","choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"id":"chat","choices":[],"usage":{"total_tokens":251}}`,
		`[DONE]`,
	}
	for _, compact := range []bool{false, true} {
		sink := &observationSink{}
		callbacks := 0
		hooks := protocol.ProviderHooks{Progress: func() error {
			if !slices.Equal(sink.batches, []int{len(frames)}) {
				t.Fatal("idle callback ran before evidence with semantic progress was recorded")
			}
			callbacks++
			return nil
		}}
		result, err := readStream(t.Context(), sse(frames...), sink, compact, hooks)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(result.Record), `"reasoning_content":"First thought"`) {
			t.Fatalf("reasoning missing from conversation record: %s", result.Record)
		}
		if want := []bool{false, true, true, true, true, false, false}; !slices.Equal(sink.progress, want) || callbacks != 4 {
			t.Fatalf("semantic progress by frame=%v, want %v, idle callbacks=%d", sink.progress, want, callbacks)
		}
		if compact {
			if len(sink.events) != 0 {
				t.Fatalf("compaction published observations: %v", sink.events)
			}
			continue
		}
		if len(sink.events) != 8 {
			t.Fatalf("unexpected observations: %v", sink.events)
		}
		for i, want := range []struct {
			id    string
			kind  eventpb.ItemKind
			parts []string
		}{
			{"chat#reasoning", eventpb.ItemKind_ITEM_KIND_REASONING, []string{"First ", "thought"}},
			{"chat", eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT, []string{"An", "swer"}},
		} {
			events := sink.events[3*i : 3*i+3]
			if start := events[0].GetItemStarted(); start.GetItemId() != want.id || start.GetKind() != want.kind {
				t.Fatalf("start for %s: %v", want.id, start)
			}
			for j, part := range want.parts {
				delta := events[j+1].GetTextDelta()
				if delta.GetItemId() != want.id || delta.GetText() != part {
					t.Fatalf("delta for %s: %v", want.id, delta)
				}
			}
			if completed := sink.events[6+i].GetItemCompleted(); completed.GetItemId() != want.id || completed.GetText() != strings.Join(want.parts, "") {
				t.Fatalf("completion for %s: %v", want.id, completed)
			}
		}
	}
}

func sse(frames ...string) *strings.Reader {
	return strings.NewReader(wiretest.SSEEventStream(frames...))
}

func TestStreamingToolCallsAndReplay(t *testing.T) {
	sink := &observationSink{}
	result, err := readStream(t.Context(), sse(
		`{"id":"chat","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"checking","tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"ex","arguments":"{\"code\":"}}]}}]}`,
		`{"id":"chat","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"b","type":"function","function":{"name":"exec","arguments":"{}"}},{"index":0,"function":{"name":"ec","arguments":"\"return 3\"}"}}]}}]}`,
		`{"id":"chat","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"id":"chat","choices":[],"usage":{"total_tokens":251}}`,
		`[DONE]`,
	), sink, false, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if result.ContextTokens == nil || *result.ContextTokens != 251 {
		t.Fatalf("context tokens: %v", result.ContextTokens)
	}
	c := &Context{}
	if err := c.SetRecordOffset(40); err != nil {
		t.Fatal(err)
	}
	if err := c.AppendRecords([]json.RawMessage{result.Record}); err != nil {
		t.Fatal(err)
	}
	calls, err := c.PendingCalls()
	if err != nil || len(calls) != 2 || calls[0].CallID != "a" || calls[0].Name != "exec" || calls[0].Input != `{"code":"return 3"}` || calls[1].CallID != "b" || calls[1].Input != `{}` {
		t.Fatalf("unexpected pending calls: %+v, %v", calls, err)
	}
	var arguments []*eventpb.ToolArguments
	for _, event := range sink.events {
		if args := event.GetToolArguments(); args != nil {
			arguments = append(arguments, args)
		}
	}
	if len(arguments) != len(calls) {
		t.Fatalf("tool arguments=%v, want one per call", arguments)
	}
	for i, call := range calls {
		if call.SourceRecord != 41 {
			t.Fatalf("call %q source record = %d, want 41", call.CallID, call.SourceRecord)
		}
		if arguments[i].GetItemId() != call.CallID || arguments[i].GetArgumentsJson() != call.Input {
			t.Fatalf("displayed arguments %v disagree with replayed call %+v", arguments[i], call)
		}
	}
	if err := c.AppendToolResult(calls[0], []protocol.ContentPart{{Type: "input_text", Text: "3"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := c.AppendToolResult(calls[1], []protocol.ContentPart{{Type: "input_image"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if all := slices.Collect(c.CallsAfter(0)); !slices.Equal(all, calls) {
		t.Fatalf("saved calls = %+v, want %+v", all, calls)
	}
	later := []protocol.ContentPart{{Type: "input_text", Text: "updated output"}}
	if err := c.AppendToolResult(calls[0], later, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	records, err := c.Records()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 4 || !strings.Contains(string(records[0]), `"reasoning_content":"checking"`) ||
		!strings.Contains(string(records[1]), `"tool_call_id":"a"`) ||
		!strings.Contains(string(records[2]), "cannot display") ||
		!strings.Contains(string(records[3]), `"role":"system"`) {
		t.Fatalf("unexpected native messages: %s", records)
	}
	suffix := &Context{}
	if err := suffix.SetRecordOffset(43); err != nil {
		t.Fatal(err)
	}
	archived := protocol.ToolInvocation{CallID: "a", Encoding: protocol.ExecEncodingJSON, SourceRecord: 41}
	if err := suffix.AppendArchivedOutput(archived, later); err != nil {
		t.Fatal(err)
	}
	archivedRecords, err := suffix.RecordsFrom(0)
	if err != nil || len(archivedRecords) != 1 || !bytes.Equal(archivedRecords[0], records[3]) {
		t.Fatalf("archived output = %s, want %s, err=%v", archivedRecords, records[3], err)
	}
	reloaded := &Context{}
	if err := reloaded.AppendRecords(records); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.CheckSettled(); err != nil || reloaded.TurnComplete() {
		t.Fatalf("restored context should need another sample: %v", err)
	}
}

func TestStreamCompletion(t *testing.T) {
	const tool = `{"id":"chat","choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"exec","arguments":"{}"}}]}}]}`
	const callFinish = `{"id":"chat","choices":[{"delta":{},"finish_reason":"tool_calls"}]}`
	const reasoning = `{"id":"chat","choices":[{"delta":{"reasoning_content":"checking"}}]}`
	const stop = `{"id":"chat","choices":[{"delta":{"content":"Done"},"finish_reason":"stop"}]}`
	for _, tc := range []struct {
		name   string
		frames []string
		// failure is the expected ProviderFailure kind; empty means the stream completes.
		failure protocol.ProviderFailureKind
	}{
		{name: "clean stop", frames: []string{stop, "[DONE]"}},
		{name: "changing response identity", frames: []string{reasoning, strings.Replace(stop, `"id":"chat"`, `"id":"other"`, 1), "[DONE]"}, failure: protocol.ProviderFailureMalformedOutput},
		{name: "changing call identity", frames: []string{tool, strings.Replace(tool, `"id":"a"`, `"id":"b"`, 1), callFinish, "[DONE]"}, failure: protocol.ProviderFailureMalformedOutput},
		{name: "skipped tool index", frames: []string{strings.Replace(tool, `"index":0`, `"index":1`, 1), callFinish, "[DONE]"}, failure: protocol.ProviderFailureMalformedOutput},
		{name: "truncated after tool delta", frames: []string{tool}, failure: protocol.ProviderFailureTruncated},
		{name: "truncated after finish reason", frames: []string{tool, callFinish}, failure: protocol.ProviderFailureTruncated},
		{name: "done without finish reason", frames: []string{reasoning, "[DONE]"}, failure: protocol.ProviderFailureTruncated},
		{name: "tool calls finish without tool deltas", frames: []string{reasoning, callFinish, "[DONE]"}, failure: protocol.ProviderFailureMalformedOutput},
		{name: "contradictory finish reason", frames: []string{tool, stop, "[DONE]"}, failure: protocol.ProviderFailureMalformedOutput},
		{name: "unsupported finish reason", frames: []string{`{"id":"chat","choices":[{"delta":{"content":"partial"},"finish_reason":"vendor_future_stop"}]}`, "[DONE]"}, failure: protocol.ProviderFailureMalformedOutput},
		{name: "output limit", frames: []string{`{"id":"chat","choices":[{"delta":{"content":"Partial"},"finish_reason":"length"}]}`, "[DONE]"}, failure: protocol.ProviderFailureOutputLimit},
		{name: "content filter", frames: []string{`{"id":"chat","choices":[{"delta":{"content":"Partial"},"finish_reason":"content_filter"}]}`, "[DONE]"}, failure: protocol.ProviderFailureContentFilter},
		{name: "refusal", frames: []string{`{"id":"chat","choices":[{"delta":{"role":"assistant","refusal":"I can't help"}}]}`, `{"id":"chat","choices":[{"delta":{"refusal":" with that."},"finish_reason":"stop"}]}`, "[DONE]"}, failure: protocol.ProviderFailureRefusal},
		{name: "unfinished function arguments", frames: []string{strings.Replace(tool, `"arguments":"{}"`, `"arguments":"{"`, 1), callFinish, "[DONE]"}, failure: protocol.ProviderFailureMalformedOutput},
		{name: "provider error without code", frames: []string{`{"error":{"message":"completion aborted"}}`}, failure: protocol.ProviderFailureRejected},
		{name: "provider server error", frames: []string{reasoning, `{"error":{"code":"server_error","message":"upstream failed"}}`}, failure: protocol.ProviderFailureServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := readStream(t.Context(), sse(tc.frames...), nil, false, protocol.ProviderHooks{})
			if tc.failure != "" {
				var failure *protocol.ProviderFailure
				if result != nil || !errors.As(err, &failure) || failure.Kind != tc.failure {
					t.Fatalf("result=%+v error=%v, want failure kind %q", result, err, tc.failure)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c := &Context{}
			if err := c.AppendRecords([]json.RawMessage{result.Record}); err != nil || !c.TurnComplete() {
				t.Fatalf("clean stop should complete the turn: %v", err)
			}
		})
	}
}

// Staging LiteLLM 1.103.0 appended this usage-bearing empty choice after a
// finished TabbyAPI response on 2026-11-20.
func TestTrailingUsageChoice(t *testing.T) {
	const stop = `{"id":"chat","choices":[{"index":0,"delta":{"content":"Done"},"finish_reason":"stop"}]}`
	for _, tc := range []struct {
		name, trailing string
		accept         bool
	}{
		{name: "empty choice with usage", trailing: `{"id":"chat","choices":[{"index":0,"delta":{}}],"usage":{"total_tokens":251}}`, accept: true},
		{name: "empty choice and null finish", trailing: `{"id":"chat","choices":[{"index":0,"delta":{},"finish_reason":null}],"usage":{"total_tokens":251}}`, accept: true},
		{name: "missing usage", trailing: `{"id":"chat","choices":[{"index":0,"delta":{}}]}`},
		{name: "null usage", trailing: `{"id":"chat","choices":[{"index":0,"delta":{}}],"usage":null}`},
		{name: "late content", trailing: `{"id":"chat","choices":[{"index":0,"delta":{"content":"late"}}],"usage":{"total_tokens":251}}`},
		{name: "late tool", trailing: `{"id":"chat","choices":[{"index":0,"delta":{"tool_calls":[{}]}}],"usage":{"total_tokens":251}}`},
		{name: "unknown delta", trailing: `{"id":"chat","choices":[{"index":0,"delta":{"audio":"late"}}],"usage":{"total_tokens":251}}`},
		{name: "unknown choice", trailing: `{"id":"chat","choices":[{"index":0,"delta":{},"logprobs":{}}],"usage":{"total_tokens":251}}`},
		{name: "repeated finish", trailing: `{"id":"chat","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"total_tokens":251}}`},
		{name: "wrong index", trailing: `{"id":"chat","choices":[{"index":1,"delta":{}}],"usage":{"total_tokens":251}}`},
		{name: "null delta", trailing: `{"id":"chat","choices":[{"index":0,"delta":null}],"usage":{"total_tokens":251}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := readStream(t.Context(), sse(stop, tc.trailing, "[DONE]"), nil, false, protocol.ProviderHooks{})
			if !tc.accept {
				if err == nil || result != nil {
					t.Fatalf("accepted invalid trailing choice: %+v", result)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if result.Audit.FinishReason != "stop" || result.ContextTokens == nil || *result.ContextTokens != 251 || !bytes.Contains(result.Audit.Usage, []byte(`"total_tokens":251`)) || !bytes.Contains(result.Record, []byte(`"content":"Done"`)) {
				t.Fatalf("lost result or usage: %+v", result)
			}
		})
	}
	if result, err := readStream(t.Context(), sse(stop, `{"id":"chat","choices":[{"index":0,"delta":{}}],"usage":{"total_tokens":251}}`), nil, false, protocol.ProviderHooks{}); err == nil || result != nil {
		t.Fatalf("accepted stream without DONE: %+v %v", result, err)
	}
}

func TestCompactionKeepsOnlyRecentUsers(t *testing.T) {
	c := &Context{}
	const recent = "recent task to keep"
	if err := c.AppendRecords([]json.RawMessage{
		json.RawMessage(`{"role":"user","content":"` + strings.Repeat("old data ", 100) + `"}`),
		json.RawMessage(`{"role":"assistant","content":"old answer"}`),
		json.RawMessage(`{"role":"user","content":"` + recent + `"}`),
		json.RawMessage(`{"role":"assistant","content":"public progress","reasoning_content":"private reasoning","tool_calls":[{"id":"latest-a","type":"function","function":{"name":"exec","arguments":"{}"}},{"id":"latest-b","type":"function","function":{"name":"exec","arguments":"{}"}}]}`),
		json.RawMessage(`{"role":"tool","content":"recent result","tool_call_id":"latest-a"}`),
		json.RawMessage(`{"role":"tool","content":"other recent result","tool_call_id":"latest-b"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if !c.CanCompact(10_000) {
		t.Fatal("assistant and tool messages are compactable even when all users fit")
	}
	budget := userMessageTokens(recent)
	plan, err := c.PrepareCompaction(compactionConfig(0, budget, "", compactionTestReplacement))
	if err != nil {
		t.Fatal(err)
	}
	initial, err := c.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []struct {
		finish  FinishReason
		content string
	}{
		{finish: "tool_calls", content: "stray call"},
		{finish: "stop", content: "  "},
		{finish: "stop", content: strings.Repeat("expanded summary ", 500)},
	} {
		raw, err := json.Marshal(message{Role: "assistant", Content: bad.content})
		if err != nil {
			t.Fatal(err)
		}
		if replacement, err := plan.Apply([]json.RawMessage{raw}, Audit{FinishReason: bad.finish}, "fixture-compaction"); err == nil || replacement != nil {
			t.Fatalf("invalid summary was accepted with finish reason %q", bad.finish)
		}
	}
	result, err := plan.Apply([]json.RawMessage{json.RawMessage(`{"role":"assistant","reasoning_content":"summary reasoning","content":"useful summary"}`)}, Audit{FinishReason: "stop"}, "fixture-compaction")
	if err != nil {
		t.Fatal(err)
	}
	if err := result.CheckSettled(); err != nil {
		t.Fatal(err)
	}
	if result.CanCompact(budget) || result.TurnComplete() {
		t.Fatal("the generated environment and handoff must not trigger another compaction or finish the turn")
	}
	projected, err := result.ProjectRecords(0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`{"role":"user","content":"recent task to keep"}`,
		`{"role":"assistant","content":"Summary of earlier conversation:\nuseful summary"}`,
	}
	if !slices.EqualFunc(projected, want, func(raw json.RawMessage, expected string) bool { return string(raw) == expected }) {
		t.Fatalf("unexpected replacement: %s", projected)
	}
	after, err := c.MarshalJSON()
	if err != nil || !bytes.Equal(initial, after) {
		t.Fatal("compaction mutated the original conversation")
	}
}

func TestSecondCompactionReplacesPriorHandoff(t *testing.T) {
	state := &Context{}
	if err := state.AppendRecords([]json.RawMessage{
		json.RawMessage(`{"role":"user","content":"` + strings.Repeat("old data ", 100) + `"}`),
		json.RawMessage(`{"role":"user","content":"recent task"}`),
	}); err != nil {
		t.Fatal(err)
	}
	config := compactionConfig(100, 16, "", &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_USER.Enum(), Template: proto.String("Handoff: {{.Summary}}")})
	plan, err := state.PrepareCompaction(config)
	if err != nil {
		t.Fatal(err)
	}
	result, err := plan.Apply([]json.RawMessage{json.RawMessage(`{"role":"assistant","content":"useful summary"}`)}, Audit{FinishReason: "stop"}, "fixture-compaction")
	if err != nil {
		t.Fatal(err)
	}
	records, err := result.Records()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(records[len(records)-1], []byte("sampler_compaction_summary")) {
		t.Fatalf("new stored handoff carries the retired marker: %s", records[len(records)-1])
	}
	restored := &Context{}
	items := protocol.ContextRecords(records, protocol.RecordOrigin{})
	items[len(items)-1].Origin = result.OriginAt(len(items) - 1)
	if err := restored.AppendContextRecords(items); err != nil {
		t.Fatal(err)
	}
	if restored.CanCompact(int(config.GetKeepRecentTokens())) {
		t.Fatal("reloaded user summary triggered compaction by itself")
	}
	if err := restored.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: strings.Repeat("new work ", 100)}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := restored.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "newest request"}}, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	next, err := restored.PrepareCompaction(config)
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := next.Apply([]json.RawMessage{json.RawMessage(`{"role":"assistant","content":"updated summary"}`)}, Audit{FinishReason: "stop"}, "fixture-compaction")
	if err != nil {
		t.Fatal(err)
	}
	projected, err := replacement.ProjectRecords(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(projected) != 2 || string(projected[0]) != `{"role":"user","content":"newest request"}` ||
		string(projected[1]) != `{"role":"user","content":"Handoff: updated summary"}` {
		t.Fatalf("unexpected second replacement: %s", projected)
	}
}

func TestRestoreMarkerOnlyHandoff(t *testing.T) {
	restored := &Context{}
	if err := restored.AppendRecords([]json.RawMessage{
		json.RawMessage(`{"role":"user","content":"Retained handoff","sampler_compaction_summary":true}`),
	}); err != nil {
		t.Fatal(err)
	}
	if restored.CanCompact(0) {
		t.Fatal("a restored marker-only handoff must not trigger another compaction")
	}
}

func TestCompactionPreservesAuthorshipAcrossRestore(t *testing.T) {
	state := &Context{}
	const identical = "<environment_context>\n  <cwd>/fixture</cwd>\n</environment_context>"
	parts := []protocol.ContentPart{{Type: "input_text", Text: identical}}
	if err := state.AppendUser(parts, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := state.AddEnvironment(parts, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := state.AddEnvironment(parts, true, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	records, err := state.Records()
	if err != nil {
		t.Fatal(err)
	}
	restored := &Context{}
	if err := restored.AppendRecords(records); err != nil {
		t.Fatal(err)
	}
	budget := userMessageTokens(identical)
	if restored.CanCompact(budget) {
		t.Fatal("generated environments alone must not trigger compaction")
	}
	projected, err := restored.ProjectRecords(0)
	if err != nil {
		t.Fatal(err)
	}
	for i, raw := range projected {
		var m message
		if err := json.Unmarshal(raw, &m); err != nil || m.Content != identical || m.CompactionGenerated {
			t.Fatalf("unexpected wire message %d: %s (%v)", i, raw, err)
		}
		if (i == 0) != (m.Role == "user") {
			t.Fatalf("unexpected role for message %d: %s", i, raw)
		}
	}
	if err := restored.AppendRecords([]json.RawMessage{json.RawMessage(`{"role":"assistant","content":"` + strings.Repeat("old answer ", 100) + `"}`)}); err != nil {
		t.Fatal(err)
	}
	plan, err := restored.PrepareCompaction(compactionConfig(0, budget, "", compactionTestReplacement))
	if err != nil {
		t.Fatal(err)
	}
	result, err := plan.Apply([]json.RawMessage{json.RawMessage(`{"role":"assistant","content":"updated summary"}`)}, Audit{FinishReason: "stop"}, "fixture-compaction")
	if err != nil {
		t.Fatal(err)
	}
	if err := result.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: "refreshed environment"}}, true, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := plan.CheckReduction(result); err != nil {
		t.Fatal(err)
	}
	if len(result.messages) != 3 ||
		result.messages[2].Content != "refreshed environment" || result.messages[2].Role != "system" ||
		result.messages[0].Content != identical || !result.messages[0].isAuthoredUser() {
		t.Fatal("compaction must retain the authored message and refresh the generated environment")
	}
	if err := result.AddEnvironment([]protocol.ContentPart{{Type: "input_text", Text: strings.Repeat("expanded environment ", 100)}}, true, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	if err := plan.CheckReduction(result); err == nil {
		t.Fatal("expanded environment must count against the whole replacement")
	}
}

func TestCompactionTruncatesOversizeUserWithinBudget(t *testing.T) {
	user := "HEAD " + strings.Repeat("🧪", 100) + " TAIL"
	for _, budget := range []int{9, 13, 32} {
		context := &Context{}
		if err := context.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: user}}, protocol.RecordOrigin{}); err != nil {
			t.Fatal(err)
		}
		config := compactionConfig(64, budget, compactionTestPrompt, compactionTestReplacement)
		if err := ValidateCompaction(config); err != nil {
			t.Fatal(err)
		}
		plan, err := context.PrepareCompaction(config)
		if err != nil {
			t.Fatal(err)
		}
		result, err := plan.Apply([]json.RawMessage{json.RawMessage(`{"role":"assistant","content":"user provided input data"}`)}, Audit{FinishReason: "stop"}, "fixture-compaction")
		if err != nil {
			t.Fatal(err)
		}
		truncated := result.messages[0].Content
		if !utf8.ValidString(truncated) || !strings.Contains(truncated, userTruncationMarker) ||
			userMessageTokens(truncated) > budget || truncated == user {
			t.Fatalf("budget %d produced invalid partial user message %q", budget, truncated)
		}
		if budget == 32 && (!strings.HasPrefix(truncated, "HEAD ") || !strings.HasSuffix(truncated, " TAIL")) {
			t.Fatalf("middle truncation lost text at a retained boundary: %q", truncated)
		}
		if context.messages[0].Content != user || result.RecordCount() != 2 || result.CanCompact(budget) {
			t.Fatal("summary must preserve the original and continue without retriggering compaction")
		}
	}
}

func TestCompactionRejectsInvalidTemplates(t *testing.T) {
	for _, tc := range []struct {
		name      string
		prompt    string
		template  string
		wantError string
	}{
		{"blank prompt", " ", compactionTestReplacement.GetTemplate(), "summary_prompt_template"},
		{"bad prompt field", "{{.Unknown}}", compactionTestReplacement.GetTemplate(), "summary_prompt_template"},
		{"blank replacement template", compactionTestPrompt, " ", "replacement.template"},
		{"bad replacement syntax", compactionTestPrompt, "{{", "replacement.template"},
		{"summary omitted", compactionTestPrompt, "No handoff", "include the summary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replacement := &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_USER.Enum(), Template: proto.String(tc.template)}
			if err := ValidateCompaction(compactionConfig(100, 32, tc.prompt, replacement)); err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("config validation = %v; want %q", err, tc.wantError)
			}
		})
	}
}

func TestCompactionCarriesOriginsWithRetainedMessages(t *testing.T) {
	const legacy = "<environment_context>original user text</environment_context>"
	const newest = "Most recent request."
	userSource := protocol.RecordOrigin{Kind: protocol.RecordOriginUserInput, SourceID: "earlier-command"}
	recentSource := protocol.RecordOrigin{Kind: protocol.RecordOriginUserInput, SourceID: "recent-command"}
	state := &Context{messages: []message{
		{Role: "user", Content: strings.Repeat("🧪", 200), Origin: userSource},
		{Role: "assistant", Content: "old answer"},
		{Role: "user", Content: legacy},
		{Role: "user", Content: legacy, Origin: protocol.RecordOrigin{Kind: protocol.RecordOriginEnvironment, ObjectID: "environment-session"}},
		{Role: "user", Content: "A future kind", Origin: protocol.RecordOrigin{Kind: "future_origin", SourceID: "future-source"}},
		{Role: "user", Content: newest, Origin: recentSource},
	}}
	budget := userMessageTokens(newest) + userMessageTokens(legacy) + 16
	plan, err := state.PrepareCompaction(compactionConfig(0, budget, "", compactionTestReplacement))
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := plan.Apply([]json.RawMessage{json.RawMessage(`{"role":"assistant","content":"summary"}`)}, Audit{FinishReason: "stop"}, "fixture-compaction")
	if err != nil {
		t.Fatal(err)
	}
	if candidate.RecordCount() != 4 || !strings.Contains(candidate.messages[0].Content, userTruncationMarker) ||
		candidate.messages[1].Content != legacy || candidate.messages[2].Content != newest {
		t.Fatalf("unexpected retained records: %+v", candidate.messages)
	}
	truncatedSource := userSource
	truncatedSource.Projection = protocol.RecordProjectionTruncated
	want := []protocol.RecordOrigin{
		truncatedSource, {}, recentSource, {Kind: protocol.RecordOriginCompaction, SourceID: "fixture-compaction"},
	}
	for index, origin := range want {
		if got := candidate.OriginAt(index); got != origin {
			t.Fatalf("record %d origin = %+v, want %+v", index, got, origin)
		}
	}
	if state.OriginAt(0) != userSource || state.messages[0].Content != strings.Repeat("🧪", 200) {
		t.Fatal("compaction changed the original data")
	}
}

func TestStreamErrorChunkReasonIsBoundedProviderError(t *testing.T) {
	long := "provider-diagnostic " + strings.Repeat("x", 2000)
	_, err := readStream(t.Context(), sse(`{"id":"chat","choices":[{"delta":{"content":"private-sentinel"}}]}`,
		`{"error":{"code":"context_length_exceeded","message":"`+long+`"}}`), nil, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureContextOverflow || !strings.Contains(err.Error(), "context_length_exceeded: provider-diagnostic") || len(err.Error()) > 500 || strings.Contains(err.Error(), "private-sentinel") {
		t.Fatalf("stream error chunk failure=%q, want a context overflow failure with a bounded provider error and no stream output", err)
	}
}
