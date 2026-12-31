package residentruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

const (
	chatCallArguments = `{"code":"text(42)"}`
	chatReasoning     = "Think through the tool call."
	chatProgress      = "Checking the result."
)

// chatToolCall is a complete streamed exec call with reasoning and public progress, without usage or [DONE].
var chatToolCall = fmt.Sprintf(`{"id":"chat-tool","choices":[{"index":0,"delta":{"role":"assistant","content":%q,"reasoning_content":%q,`+
	`"tool_calls":[{"index":0,"id":"chat-call","type":"function","function":{"name":"exec","arguments":%q}}]},"finish_reason":"tool_calls"}]}`,
	chatProgress, chatReasoning, chatCallArguments)

func chatModel(providerModel string) *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("provider"), ProviderModel: proto.String(providerModel), Api: proto.String("chat_completions"),
		ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), ReasoningEfforts: []string{"", "medium"},
	}
}

func writeChatStream(w http.ResponseWriter, frames ...string) error {
	w.Header().Set("Content-Type", "text/event-stream")
	_, err := io.WriteString(w, wiretest.SSEEventStream(frames...))
	return err
}

// writeChatAnswer streams text as a finished answer, with the usage chunk LiteLLM 1.103.0 sends after the finish choice.
func writeChatAnswer(w http.ResponseWriter, id, text string, tokens int) error {
	return writeChatStream(w,
		fmt.Sprintf(`{"id":%q,"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`, id, text),
		fmt.Sprintf(`{"id":%q,"choices":[{"index":0,"delta":{}}],"usage":{"total_tokens":%d}}`, id, tokens),
		"[DONE]")
}

type chatMessage struct {
	Role             string          `json:"role"`
	Content          string          `json:"content"`
	ReasoningContent string          `json:"reasoning_content"`
	ToolCalls        json.RawMessage `json:"tool_calls"`
	ToolCallID       string          `json:"tool_call_id"`
}

type chatRequest struct {
	Model           string          `json:"model"`
	ReasoningEffort string          `json:"reasoning_effort"`
	ToolChoice      string          `json:"tool_choice"`
	Tools           json.RawMessage `json:"tools"`
	Messages        []json.RawMessage
}

// is reports whether m equals want, tool calls compared as raw JSON.
func (m chatMessage) is(want chatMessage) bool {
	return m.Role == want.Role && m.Content == want.Content && m.ReasoningContent == want.ReasoningContent &&
		bytes.Equal(m.ToolCalls, want.ToolCalls) && m.ToolCallID == want.ToolCallID
}

func (r chatRequest) decoded(t *testing.T) []chatMessage {
	t.Helper()
	messages := make([]chatMessage, len(r.Messages))
	for i, raw := range r.Messages {
		if err := json.Unmarshal(raw, &messages[i]); err != nil {
			t.Fatal(err)
		}
	}
	return messages
}

func openChatSession(t *testing.T, store *sessionstore.Store) *sessionstore.Session {
	t.Helper()
	configuration := testsupport.SessionConfig("")
	configuration.Spec.ReasoningEffort = "medium"
	session, err := storetest.CreateSession(t, store, configuration, peertls.SessionsURI, protocol.APIStyleChatCompletions)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// assertExecRoundTrip checks that messages carry the call as streamed and its result.
func assertExecRoundTrip(t *testing.T, messages []chatMessage) {
	t.Helper()
	call := slices.IndexFunc(messages, func(m chatMessage) bool { return len(m.ToolCalls) > 0 })
	result := slices.IndexFunc(messages, func(m chatMessage) bool { return m.Role == "tool" })
	if call < 0 || result != call+1 {
		t.Fatalf("messages=%+v, want the exec call followed by its result", messages)
	}
	var calls []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	}
	if err := json.Unmarshal(messages[call].ToolCalls, &calls); err != nil {
		t.Fatal(err)
	}
	if messages[call].Content != chatProgress || messages[call].ReasoningContent != chatReasoning || len(calls) != 1 ||
		calls[0].ID != "chat-call" || calls[0].Type != "function" || calls[0].Function.Name != "exec" || calls[0].Function.Arguments != chatCallArguments {
		t.Fatalf("exec call message=%+v", messages[call])
	}
	if messages[result].ToolCallID != "chat-call" || !strings.Contains(messages[result].Content, "42") {
		t.Fatalf("exec result message=%+v", messages[result])
	}
}

// A Chat Completions turn retries a stream cut after a complete-looking call with the same body,
// runs the call once, and replays the native call and result; a switch to another route of the same
// context continues the same messages.
func TestRuntimeChatCompletionsRetriesACutStreamRunsTheCallAndSwitchesRoute(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := openChatSession(t, store)
	const turnID, nextTurnID = "chat-turn", "chat-after-switch"
	f := startTurnFixture(t, store, session, func(settings *samplersettings.Settings) {
		settings.Models["fixture-model"] = chatModel("chat-fixture-model")
		settings.Models["fixture-model-2"] = chatModel("chat-fixture-model-2")
	}, func(_ context.Context, w http.ResponseWriter, number int32) error {
		switch number {
		case 1:
			return writeChatStream(w, chatToolCall)
		case 2:
			return writeChatStream(w, chatToolCall, `{"choices":[],"usage":{"total_tokens":100}}`, "[DONE]")
		default:
			return writeChatAnswer(w, fmt.Sprintf("chat-done-%d", number), "Done.", 120)
		}
	})
	storetest.AdmitInput(t, store, session.ID, turnID, "Use the tool.")
	f.runtime.Wake(session.ID)
	cut := f.next(t)
	setProviderRetryDueNow(t, store, waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, turnID, 1, string(sessionstore.IntentResultAbandoned)))
	f.runtime.Wake(session.ID)
	retried := f.next(t)
	f.finishCell(t, "42")
	continued := decodeProviderRequest[chatRequest](t, f.next(t))
	waitProviderCommandOutcome(t, store, session.ID, turnID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	f.admit(t, changeModel("switch", "fixture-model-2"))
	storetest.AdmitInput(t, store, session.ID, nextTurnID, "Continue.")
	f.runtime.Wake(session.ID)
	switched := decodeProviderRequest[chatRequest](t, f.next(t))
	waitProviderCommandOutcome(t, store, session.ID, nextTurnID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	initial := decodeProviderRequest[chatRequest](t, cut)
	if initial.Model != "chat-fixture-model" || initial.ReasoningEffort != "medium" || initial.ToolChoice != "" || !strings.Contains(string(initial.Tools), `"name":"exec"`) ||
		!slices.ContainsFunc(initial.decoded(t), chatMessage{Role: "user", Content: "Use the tool."}.is) {
		t.Fatalf("first request=%+v", initial)
	}
	if !bytes.Equal(cut.Body, retried.Body) {
		t.Fatalf("retry changed the request\nfirst:  %s\nretry: %s", cut.Body, retried.Body)
	}
	assertExecRoundTrip(t, continued.decoded(t))
	if switched.Model != "chat-fixture-model-2" || len(switched.Messages) != len(continued.Messages)+2 ||
		!slices.EqualFunc(continued.Messages, switched.Messages[:len(continued.Messages)], func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
		t.Fatalf("request after the switch=%+v, want the new model over the retained messages", switched)
	}
	if appended := switched.decoded(t)[len(continued.Messages):]; !slices.EqualFunc(appended, []chatMessage{{Role: "assistant", Content: "Done."}, {Role: "user", Content: "Continue."}}, chatMessage.is) {
		t.Fatalf("request after the switch appended %+v", appended)
	}

	var reasoning []string
	var tools int
	for _, event := range f.events(t) {
		completed := event.GetItemCompleted()
		switch {
		case completed.GetItemId() == "chat-tool#reasoning":
			reasoning = append(reasoning, completed.GetText())
		case completed.GetTool() != nil:
			tools++
			if completed.GetItemId() != "chat-call" || !completed.GetTool().GetSucceeded() {
				t.Fatalf("tool completion=%v", completed)
			}
		}
	}
	if !slices.Equal(reasoning, []string{chatReasoning}) || tools != 1 {
		t.Fatalf("reasoning completions=%q tool completions=%d, want the streamed reasoning and one call", reasoning, tools)
	}
}

func chatCompaction(keepRecentTokens int32, role samplerconfig.ChatRole, template string) *samplerconfig.ChatCompaction {
	return &samplerconfig.ChatCompaction{
		MaxTokens: proto.Int32(1024), KeepRecentTokens: proto.Int32(keepRecentTokens), SummaryPromptTemplate: proto.String("Write a handoff."),
		Replacement: &samplerconfig.ChatCompactionReplacement{MessageRole: role.Enum(), Template: proto.String(template)},
	}
}

// Usage over the route's threshold compacts before the turn's next step: the summary request sees the
// call and its result, and the next step sees only the retained user text and the handoff.
func TestRuntimeChatCompletionsCompactsMidTurnOverTheThreshold(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := openChatSession(t, store)
	const turnID = "chat-compacting-turn"
	userText := strings.Repeat("Use the tool. ", 100)
	f := startTurnFixture(t, store, session, func(settings *samplersettings.Settings) {
		route := chatModel("chat-fixture-model")
		route.AutoCompactTokens = proto.Int32(256)
		route.ChatCompaction = chatCompaction(128, samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT, "Summary of earlier conversation:\n{{.Summary}}")
		settings.Models["fixture-model"] = route
	}, func(_ context.Context, w http.ResponseWriter, number int32) error {
		switch number {
		case 1:
			return writeChatStream(w, chatToolCall, `{"choices":[],"usage":{"total_tokens":500}}`, "[DONE]")
		case 2:
			return writeChatAnswer(w, "chat-handoff", "Use the tool.", 50)
		default:
			return writeChatAnswer(w, "chat-done", "Done.", 120)
		}
	})
	storetest.AdmitInput(t, store, session.ID, turnID, userText)
	f.runtime.Wake(session.ID)
	f.next(t)
	f.finishCell(t, "42")
	summary := decodeProviderRequest[chatRequest](t, f.next(t))
	continued := decodeProviderRequest[chatRequest](t, f.next(t))
	waitProviderCommandOutcome(t, store, session.ID, turnID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	source := summary.decoded(t)
	if summary.ToolChoice != "none" || !slices.ContainsFunc(source, chatMessage{Role: "user", Content: userText}.is) {
		t.Fatalf("summary request=%+v", summary)
	}
	assertExecRoundTrip(t, source)
	var users, assistants []chatMessage
	for _, message := range continued.decoded(t) {
		if message.ReasoningContent != "" || len(message.ToolCalls) > 0 || message.Role == "tool" {
			t.Fatalf("compacted request kept the compacted step: %+v", message)
		}
		switch message.Role {
		case "user":
			users = append(users, message)
		case "assistant":
			assistants = append(assistants, message)
		}
	}
	if continued.ToolChoice != "" || len(users) != 1 || !strings.Contains(users[0].Content, "[truncated]") ||
		!slices.EqualFunc(assistants, []chatMessage{{Role: "assistant", Content: "Summary of earlier conversation:\nUse the tool."}}, chatMessage.is) {
		t.Fatalf("compacted request users=%+v assistants=%+v tool_choice=%q", users, assistants, continued.ToolChoice)
	}
	var authored []string
	for _, event := range f.events(t) {
		if confirmed := event.GetHarnessUserMessageConfirmed(); confirmed != nil {
			authored = append(authored, confirmed.GetText())
		}
	}
	if !slices.Equal(authored, []string{userText}) {
		t.Fatalf("authored input=%q, want the untruncated text", authored)
	}
}

// A requested compaction between turns replaces the history with the handoff in the configured role.
func TestRuntimeChatCompletionsCompactsOnRequestIntoAUserHandoff(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := openChatSession(t, store)
	old, recent := strings.Repeat("old source ", 300), "Keep this request verbatim."
	f := startTurnFixture(t, store, session, func(settings *samplersettings.Settings) {
		route := chatModel("chat-fixture-model")
		route.ChatCompaction = chatCompaction(12, samplerconfig.ChatRole_CHAT_ROLE_USER, "<handoff>{{.Summary}}</handoff>")
		settings.Models["fixture-model"] = route
	}, func(_ context.Context, w http.ResponseWriter, number int32) error {
		text := map[int32]string{1: "old answer", 2: "recent answer", 3: "retained summary"}[number]
		if text == "" {
			text = "done"
		}
		return writeChatAnswer(w, fmt.Sprintf("chat-answer-%d", number), text, 120)
	})
	for _, input := range []struct{ id, text string }{{"old", old}, {"recent", recent}} {
		storetest.AdmitInput(t, store, session.ID, input.id, input.text)
		f.runtime.Wake(session.ID)
		f.next(t)
		waitProviderCommandOutcome(t, store, session.ID, input.id, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	}
	f.admit(t, &commandpb.Command{CommandId: "compact", Operation: &commandpb.Command_Compact{Compact: &commandpb.Compact{}}})
	f.runtime.Wake(session.ID)
	summary := decodeProviderRequest[chatRequest](t, f.next(t))
	waitProviderCommandOutcome(t, store, session.ID, "compact", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	storetest.AdmitInput(t, store, session.ID, "after", "Go on.")
	f.runtime.Wake(session.ID)
	after := decodeProviderRequest[chatRequest](t, f.next(t))
	waitProviderCommandOutcome(t, store, session.ID, "after", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	if summary.ToolChoice != "none" || !slices.ContainsFunc(summary.decoded(t), chatMessage{Role: "assistant", Content: "recent answer"}.is) {
		t.Fatalf("summary request=%+v", summary)
	}
	messages := after.decoded(t)
	for _, want := range []chatMessage{{Role: "user", Content: "<handoff>retained summary</handoff>"}, {Role: "user", Content: recent}, {Role: "user", Content: "Go on."}} {
		if !slices.ContainsFunc(messages, want.is) {
			t.Fatalf("request after compaction=%+v, want %+v", messages, want)
		}
	}
	for _, raw := range after.Messages {
		if bytes.Contains(raw, []byte("sampler_compaction_summary")) {
			t.Fatalf("request after compaction carries the stored compaction marker: %s", raw)
		}
	}
	for _, gone := range []string{old, "old answer", "recent answer"} {
		if slices.ContainsFunc(messages, func(m chatMessage) bool { return m.Content == gone }) {
			t.Fatalf("request after compaction kept %q: %+v", gone, messages)
		}
	}
}
