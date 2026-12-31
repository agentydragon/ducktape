package acceptance

// Real Anthropic Messages turns. Run them explicitly; live_anthropic_test carries the ANTHROPIC_API_KEY secret:
//
//	bbr test //agentplane/sampler/internal/acceptance:live_anthropic_test --config=live-openai --test_tag_filters=live_openai_api
//
// ANTHROPIC_MODEL names the model (default claude-haiku-5-5).

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/protobuf/proto"
)

const (
	anthropicRoute = "anthropic-live"
	// A live turn samples the model several times and may run a nested command.
	anthropicTurnBound = 180 * time.Second
)

// newAnthropicHarness serves anthropicRoute from the real Messages API. Every route here uses adaptive thinking that
// refuses a changed block prefix, strict and eagerly streamed tool input; messages sets the rest.
func newAnthropicHarness(t *testing.T, messages *samplerconfig.AnthropicMessages, autoCompactTokens *int32) *harness {
	t.Helper()
	key := requiredEnv(t, "ANTHROPIC_API_KEY")
	model := cmp.Or(os.Getenv("ANTHROPIC_MODEL"), "claude-haiku-5-5")
	messages.Thinking = &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{Adaptive: &samplerconfig.AnthropicAdaptiveThinking{
		BlockBinding: &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")},
	}}}
	messages.StrictToolInput = proto.Bool(true)
	messages.EagerInputStreaming = proto.Bool(true)
	return newHarness(t, func(config *samplerconfig.Settings) {
		config.Connections["anthropic"] = &samplerconfig.Connection{
			BaseUrl: proto.String("https://api.anthropic.com"), Auth: testsupport.AnthropicAPIKeyAuth(key),
		}
		config.Models[anthropicRoute] = &samplerconfig.Model{
			Connection: proto.String("anthropic"), ProviderModel: proto.String(model), Api: proto.String("anthropic_messages"),
			ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), ReasoningEfforts: []string{"high", "low"},
			AnthropicMessages: messages, AutoCompactTokens: autoCompactTokens,
		}
	})
}

func (h *harness) changeEffort(t *testing.T, sessionID, commandID, effort string) {
	t.Helper()
	if _, err := h.replica.host.ChangeReasoningEffort(h.caller, &harnesshostpb.ChangeReasoningEffortRequest{
		SessionId: sessionID, CommandId: commandID, Effort: effort,
	}); err != nil {
		t.Fatal(err)
	}
	h.waitApplied(t, sessionID, commandID)
}

// waitApplied waits for commandID to apply, failing at once if it settles any other way.
func (h *harness) waitApplied(t *testing.T, sessionID, commandID string) {
	t.Helper()
	eventually.Within(t, anthropicTurnBound, func() (bool, string) {
		command, err := h.store.GetCommand(t.Context(), sessionID, commandID)
		if err != nil {
			t.Fatal(err)
		}
		switch command.Outcome {
		case samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED:
			return true, ""
		case samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED, samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN:
			t.Fatalf("command %s ended %v: %s", commandID, command.Outcome, command.FailureReason)
		}
		return false, fmt.Sprintf("command %s is %v", commandID, command.Outcome)
	})
}

// anthropicIntent is a provider intent with its stored Messages request decoded.
type anthropicIntent struct {
	providerIntent
	request map[string]any
}

func anthropicIntents(t *testing.T, intents []providerIntent) []anthropicIntent {
	t.Helper()
	var decoded []anthropicIntent
	for _, intent := range intents {
		request := anthropicIntent{providerIntent: intent}
		decode(t, intent.body, &request.request)
		decoded = append(decoded, request)
	}
	return decoded
}

func (intent anthropicIntent) messages() []any { return list(intent.request["messages"]) }

// response is the intent's Messages response, which the provider must have answered 200 with a request ID.
func (intent anthropicIntent) response(t *testing.T) map[string]any {
	t.Helper()
	result := intent.result.GetAnthropic()
	if result == nil || result.GetHttpStatus() != 200 || result.GetProviderRequestId() == "" {
		t.Fatalf("provider intent %s retained no answered Messages response: %v", intent.id, intent.result)
	}
	var response map[string]any
	decode(t, result.GetResponse(), &response)
	return response
}

func sampled(intents []anthropicIntent) []anthropicIntent {
	return slices.DeleteFunc(slices.Clone(intents), func(intent anthropicIntent) bool {
		return intent.kind != eventpb.ExecutionProgress_KIND_SAMPLING
	})
}

func compacted(intents []anthropicIntent) []anthropicIntent {
	return slices.DeleteFunc(slices.Clone(intents), func(intent anthropicIntent) bool {
		return intent.kind != eventpb.ExecutionProgress_KIND_COMPACTION
	})
}

// requestForUserMarker is the shortest sampling request whose last user message contains marker: the one that
// first sent it.
func requestForUserMarker(t *testing.T, intents []anthropicIntent, marker string) anthropicIntent {
	t.Helper()
	found := -1
	for index, intent := range intents {
		if intent.kind != eventpb.ExecutionProgress_KIND_SAMPLING || !lastUserContentContains(t, intent.messages(), marker) {
			continue
		}
		if found < 0 || len(intent.messages()) < len(intents[found].messages()) {
			found = index
		}
	}
	if found < 0 {
		t.Fatalf("no stored sampling request contains the user marker %s", marker)
	}
	return intents[found]
}

func lastUserContentContains(t *testing.T, messages []any, marker string) bool {
	t.Helper()
	for _, message := range slices.Backward(messages) {
		if object(message)["role"] == "user" {
			return strings.Contains(jsonText(t, object(message)["content"]), marker)
		}
	}
	return false
}

// streamEvents are the Messages SSE events of a provider intent, as its journal evidence retains them.
func streamEvents(t *testing.T, entries []*eventlogpb.EventEntry, intentID string) []map[string]any {
	t.Helper()
	_, payloads := boundaryPayloads(t, entries, "provider_anthropic", "received")
	if len(payloads[intentID]) == 0 {
		t.Fatalf("provider intent %s retained no stream events", intentID)
	}
	var events []map[string]any
	for _, payload := range payloads[intentID] {
		var evidence struct {
			WireEvent string `json:"wire_event"`
		}
		decode(t, payload, &evidence)
		var event map[string]any
		decode(t, []byte(evidence.WireEvent), &event)
		events = append(events, event)
	}
	return events
}

func object(value any) map[string]any {
	fields, _ := value.(map[string]any)
	return fields
}

func list(value any) []any {
	items, _ := value.([]any)
	return items
}

// effort is the effort of a request's or message's output_config.
func effort(fields map[string]any) any { return object(fields["output_config"])["effort"] }

func previousMessageID(request map[string]any) any {
	return object(request["diagnostics"])["previous_message_id"]
}

func signed(block map[string]any) bool {
	signature, _ := block["signature"].(string)
	return signature != ""
}

func blocks(message any) []map[string]any {
	var found []map[string]any
	for _, block := range list(object(message)["content"]) {
		if fields := object(block); fields != nil {
			found = append(found, fields)
		}
	}
	return found
}

func blocksOfType(response map[string]any, kind string) []map[string]any {
	return slices.DeleteFunc(blocks(response), func(block map[string]any) bool { return block["type"] != kind })
}

// effortControls are the indexes of the system messages that carry only an effort.
func effortControls(messages []any, level string) []int {
	var indexes []int
	for index, message := range messages {
		fields := object(message)
		if fields["role"] == "system" && reflect.DeepEqual(fields["content"], []any{}) && effort(fields) == level {
			indexes = append(indexes, index)
		}
	}
	return indexes
}

// compactionMessage is the assistant message that opens a request after compaction to block.
func compactionMessage(block map[string]any) map[string]any {
	return map[string]any{"role": "assistant", "content": []any{block}}
}

// requireCompaction checks a compaction response holds exactly one signed compaction block, and returns it.
func requireCompaction(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	found := blocksOfType(response, "compaction")
	if len(found) != 1 || !signed(found[0]) || !reflect.DeepEqual(response["content"], []any{found[0]}) ||
		response["stop_reason"] != "compaction" {
		t.Fatalf("compaction response %v, want one signed compaction block", response)
	}
	return found[0]
}

func requireCacheTokens(t *testing.T, intent anthropicIntent, field string) {
	t.Helper()
	if count, _ := object(intent.response(t)["usage"])[field].(float64); count <= 0 {
		t.Fatalf("intent %s usage %v reports no %s: a cache miss, or no cache diagnostics", intent.id, intent.response(t)["usage"], field)
	}
}

func jsonText(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestLiveAnthropicExecCompactionRestartAndSignedThinkingReplay(t *testing.T) {
	h := newAnthropicHarness(t, &samplerconfig.AnthropicMessages{
		MaxTokens:        proto.Int32(4096),
		Compaction:       &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(2048), KeepRecentTurns: proto.Int32(1)},
		PerMessageEffort: proto.Bool(true), CacheDiagnostics: proto.Bool(true),
	}, nil)
	sessionID := h.liveSession(t, anthropicRoute, "low")
	token := "sampler-anthropic-" + randomHex()
	factToken := randomHex()
	firstMarker, secondMarker := "ANTHROPIC_FIRST_"+randomHex(), "ANTHROPIC_SECOND_"+randomHex()
	thirdMarker, resumedMarker := "ANTHROPIC_THIRD_"+randomHex(), "ANTHROPIC_RESUMED_"+randomHex()

	first := h.submitTurn(t, sessionID, "anthropic-first", firstMarker+": use the exec tool exactly once to call exec_command "+
		"with a shell command that prints "+token+"; then report the exact printed token.", anthropicTurnBound)
	requireSaid(t, first, token)
	h.changeEffort(t, sessionID, "anthropic-effort-change", "high")
	second := h.submitTurn(t, sessionID, "anthropic-second", secondMarker+": remember this explicit fact for the next turn: "+
		"the vault word is "+factToken+". Reply with the exact fact.", anthropicTurnBound)
	requireSaid(t, second, factToken)
	third := h.submitTurn(t, sessionID, "anthropic-third", thirdMarker+": Testing starts March 3, 2026 (count that date as day 1), "+
		"takes 10 weekdays, and pauses on March 9 and March 16. What date does it end? Return the ISO date and the exact vault word.",
		anthropicTurnBound)
	requireSaid(t, third, factToken)

	precompact := anthropicIntents(t, h.providerIntents(t, sessionID))
	firstRequest := requestForUserMarker(t, precompact, firstMarker)
	if firstRequest.request["stream"] != true {
		t.Fatalf("first request does not stream: %v", firstRequest.request["stream"])
	}
	execTools := slices.DeleteFunc(slices.Clone(list(firstRequest.request["tools"])), func(tool any) bool { return object(tool)["name"] != "exec" })
	if len(execTools) != 1 || object(execTools[0])["strict"] != true || object(object(execTools[0])["input_schema"])["type"] != "object" {
		t.Fatalf("exec tools %v, want one strict JSON object tool", execTools)
	}

	firstResponse := firstRequest.response(t)
	calls := slices.DeleteFunc(blocksOfType(firstResponse, "tool_use"), func(block map[string]any) bool { return block["name"] != "exec" })
	if len(calls) == 0 {
		t.Fatal("the model did not call the configured JSON exec tool")
	}
	input := object(calls[0]["input"])
	if _, ok := input["code"].(string); !ok {
		t.Fatalf("exec call input %v has no code", calls[0]["input"])
	}
	var partials []string
	var lastPartial, lastBlockStop, lastMessageStop int
	for index, event := range streamEvents(t, h.entries(t, sessionID), firstRequest.id) {
		switch delta := object(event["delta"]); {
		case event["type"] == "content_block_delta" && delta["type"] == "input_json_delta":
			partial, _ := delta["partial_json"].(string)
			partials = append(partials, partial)
			lastPartial = index
		case event["type"] == "content_block_stop":
			lastBlockStop = index
		case event["type"] == "message_stop":
			lastMessageStop = index
		}
	}
	if len(partials) == 0 {
		t.Fatal("the provider stream evidence retained no streamed JSON argument deltas")
	}
	var streamed any
	decode(t, []byte(strings.Join(partials, "")), &streamed)
	if !reflect.DeepEqual(streamed, input) {
		t.Fatalf("streamed arguments %v, response input %v", streamed, input)
	}
	if !(lastPartial < lastBlockStop && lastBlockStop < lastMessageStop) {
		t.Fatalf("last argument delta %d, block stop %d, message stop %d are out of order", lastPartial, lastBlockStop, lastMessageStop)
	}
	if firstResponse["stop_reason"] != "tool_use" {
		t.Fatalf("first response stop_reason = %v", firstResponse["stop_reason"])
	}

	if !slices.ContainsFunc(sampled(precompact), func(intent anthropicIntent) bool {
		return intent.id != firstRequest.id && slices.ContainsFunc(intent.messages(), func(message any) bool {
			return slices.ContainsFunc(blocks(message), func(block map[string]any) bool {
				return block["type"] == "tool_result" && strings.Contains(jsonText(t, block), token)
			})
		})
	}) {
		t.Fatal("the full tool result was not in a following provider request")
	}

	secondRequest := requestForUserMarker(t, precompact, secondMarker)
	thirdRequest := requestForUserMarker(t, precompact, thirdMarker)
	if effort(secondRequest.request) != "low" || effort(thirdRequest.request) != "low" {
		t.Fatalf("top-level efforts %v and %v, want the launch effort low", effort(secondRequest.request), effort(thirdRequest.request))
	}
	if previous := previousMessageID(firstRequest.request); previous != nil {
		t.Fatalf("first request names previous message %v", previous)
	}
	thirdResponse := thirdRequest.response(t)
	thinking := slices.DeleteFunc(blocksOfType(thirdResponse, "thinking"), func(block map[string]any) bool { return !signed(block) })
	if len(thinking) == 0 {
		t.Fatal("adaptive thinking did not produce a signed thinking block in the kept turn")
	}
	retainedThinking := thinking[len(thinking)-1]

	h.compact(t, sessionID, "anthropic-compact")
	h.waitApplied(t, sessionID, "anthropic-compact")
	compactions := compacted(anthropicIntents(t, h.providerIntents(t, sessionID)))
	if len(compactions) == 0 {
		t.Fatal("manual compaction retained no provider request")
	}
	compaction := compactions[len(compactions)-1]
	if effort(compaction.request) != "low" {
		t.Fatalf("compaction effort %v, want low", effort(compaction.request))
	}
	if !slices.ContainsFunc(compaction.messages(), func(message any) bool { return effort(object(message)) == "high" }) {
		t.Fatal("compaction dropped the effort change inside the summarized prefix")
	}
	if summarized := jsonText(t, compaction.messages()); !strings.Contains(summarized, secondMarker) || strings.Contains(summarized, thirdMarker) {
		t.Fatal("compaction did not summarize through the second turn and keep the third")
	}
	compactionBlock := requireCompaction(t, compaction.response(t))

	h.restart(t)
	resumed := h.submitTurn(t, sessionID, "anthropic-resume", resumedMarker+": what was the exact vault word I asked you to retain? "+
		"Then use exec exactly once to run exec_command and print "+token+" again.", anthropicTurnBound)
	requireSaid(t, resumed, factToken)
	requireSaid(t, resumed, token)
	resumedRequests := slices.DeleteFunc(sampled(anthropicIntents(t, h.providerIntents(t, sessionID))), func(intent anthropicIntent) bool {
		return !strings.Contains(jsonText(t, intent.messages()), resumedMarker)
	})
	if len(resumedRequests) == 0 {
		t.Fatal("the resumed turn sent no provider request")
	}
	slices.SortStableFunc(resumedRequests, func(a, b anthropicIntent) int { return len(a.messages()) - len(b.messages()) })
	if !slices.ContainsFunc(resumedRequests, func(intent anthropicIntent) bool {
		return slices.ContainsFunc(intent.messages(), func(message any) bool {
			return slices.ContainsFunc(blocks(message), func(block map[string]any) bool { return reflect.DeepEqual(block, retainedThinking) })
		})
	}) {
		t.Fatal("compaction or restart changed the retained signed thinking block")
	}
	previous := thirdResponse["id"]
	for _, intent := range resumedRequests {
		messages := intent.messages()
		if len(messages) < 2 || !reflect.DeepEqual(messages[0], compactionMessage(compactionBlock)) {
			t.Fatalf("intent %s does not open with the compaction: %v", intent.id, messages)
		}
		if object(messages[1])["role"] != "user" || !strings.Contains(jsonText(t, object(messages[1])["content"]), thirdMarker) {
			t.Fatalf("intent %s: a control message split the compaction from the kept turn: %v", intent.id, messages[1])
		}
		if effort(intent.request) != "low" {
			t.Fatalf("intent %s effort %v, want low", intent.id, effort(intent.request))
		}
		if got := previousMessageID(intent.request); got != previous {
			t.Fatalf("intent %s names previous message %v, want %v", intent.id, got, previous)
		}
		response := intent.response(t)
		if !reflect.DeepEqual(response["input_transformations"], []any{}) {
			t.Fatalf("intent %s: the provider transformed the input, dropping a preserved thinking block: %v", intent.id, response["input_transformations"])
		}
		previous = response["id"]
		resumedUser := slices.IndexFunc(messages, func(message any) bool {
			return object(message)["role"] == "user" && strings.Contains(jsonText(t, object(message)["content"]), resumedMarker)
		})
		restores := effortControls(messages, "high")
		if resumedUser < 0 || len(restores) == 0 || slices.Min(restores) <= resumedUser {
			t.Fatalf("intent %s restores compaction's effort at %v, want after the first new user message at %d", intent.id, restores, resumedUser)
		}
	}
	h.requireCommandPrinted(t, sessionID, token)
}

func TestLiveAnthropicPromptCacheSurvivesEffortChange(t *testing.T) {
	h := newAnthropicHarness(t, &samplerconfig.AnthropicMessages{
		MaxTokens: proto.Int32(2048), PromptCache: &samplerconfig.AnthropicPromptCache{Ttl: proto.String("5m")},
		CacheDiagnostics: proto.Bool(true), PerMessageEffort: proto.Bool(true),
	}, nil)
	sessionID := h.liveSession(t, anthropicRoute, "low")
	markers := []string{"ANTHROPIC_CACHE_TURN_1_" + randomHex(), "ANTHROPIC_CACHE_TURN_2_" + randomHex(), "ANTHROPIC_CACHE_TURN_3_" + randomHex()}
	h.submitTurn(t, sessionID, "cache-first", markers[0]+": reply READY.", anthropicTurnBound)
	h.submitTurn(t, sessionID, "cache-second", markers[1]+": reply READY again.", anthropicTurnBound)
	h.changeEffort(t, sessionID, "cache-effort-change", "high")
	h.submitTurn(t, sessionID, "cache-third", markers[2]+": reply READY once more.", anthropicTurnBound)

	intents := anthropicIntents(t, h.providerIntents(t, sessionID))
	var requests []anthropicIntent
	for _, marker := range markers {
		requests = append(requests, requestForUserMarker(t, intents, marker))
	}
	if system, _ := requests[0].request["system"].(string); system == "" {
		t.Fatal("the first request omitted the sampler's instructions")
	}
	for index, request := range requests {
		if !reflect.DeepEqual(request.request["system"], requests[0].request["system"]) || !reflect.DeepEqual(request.request["tools"], requests[0].request["tools"]) {
			t.Fatalf("request %d changed the system instructions or tools", index)
		}
		if effort(request.request) != "low" {
			t.Fatalf("request %d changed the top-level launch effort to %v", index, effort(request.request))
		}
		if index == 0 {
			if previous := previousMessageID(request.request); previous != nil {
				t.Fatalf("first request names previous message %v", previous)
			}
			continue
		}
		earlier := requests[index-1]
		if prefix := earlier.messages(); len(request.messages()) < len(prefix) || !reflect.DeepEqual(request.messages()[:len(prefix)], prefix) {
			t.Fatalf("request %d does not extend request %d's messages", index, index-1)
		}
		if got, want := previousMessageID(request.request), earlier.response(t)["id"]; got != want {
			t.Fatalf("request %d names previous message %v, want %v", index, got, want)
		}
	}
	requireCacheTokens(t, requests[0], "cache_creation_input_tokens")
	requireCacheTokens(t, requests[1], "cache_read_input_tokens")
	requireCacheTokens(t, requests[2], "cache_read_input_tokens")
	messages := requests[2].messages()
	controls := effortControls(messages, "high")
	latestUser := -1
	for index, message := range messages {
		if object(message)["role"] == "user" {
			latestUser = index
		}
	}
	if len(controls) != 1 || controls[0] >= latestUser {
		t.Fatalf("effort controls at %v, want one appended after the cached prefix, before the latest user message at %d", controls, latestUser)
	}
}

func TestLiveAnthropicAutomaticCompactionResumesSampling(t *testing.T) {
	h := newAnthropicHarness(t, &samplerconfig.AnthropicMessages{
		MaxTokens:  proto.Int32(1200),
		Compaction: &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(1200), KeepRecentTurns: proto.Int32(0)},
	}, proto.Int32(1))
	sessionID := h.liveSession(t, anthropicRoute, "low")
	code := randomHex()
	initialMarker, recallMarker := "ANTHROPIC_AUTO_COMPACT_FIRST_"+randomHex(), "ANTHROPIC_AUTO_COMPACT_RECALL_"+randomHex()
	h.submitTurn(t, sessionID, "automatic-compact-first", initialMarker+": remember this exact fact: the automatic-compaction code is "+
		code+". Reply SAVED. Reference text: "+strings.Repeat("stable maple reference ", 2048), anthropicTurnBound)
	recall := h.submitTurn(t, sessionID, "automatic-compact-recall", recallMarker+": what exact code did I ask you to remember? "+
		"Reply with only the code.", anthropicTurnBound)

	intents := anthropicIntents(t, h.providerIntents(t, sessionID))
	firstRequest := requestForUserMarker(t, intents, initialMarker)
	compactions := compacted(intents)
	if len(compactions) == 0 {
		t.Fatal("the low token threshold did not trigger automatic compaction")
	}
	compaction := compactions[len(compactions)-1]
	if !reflect.DeepEqual(compaction.request["compaction"], map[string]any{"type": "summarize"}) || compaction.request["max_tokens"] != float64(1200) {
		t.Fatalf("compaction request directive %v, max_tokens %v", compaction.request["compaction"], compaction.request["max_tokens"])
	}
	if summarized := jsonText(t, compaction.messages()); !strings.Contains(summarized, initialMarker) || !strings.Contains(summarized, recallMarker) {
		t.Fatal("automatic compaction did not summarize both turns")
	}
	opening := compactionMessage(requireCompaction(t, compaction.response(t)))
	sampling := sampled(intents)
	resumed := slices.IndexFunc(sampling, func(intent anthropicIntent) bool {
		messages := intent.messages()
		return intent.id != firstRequest.id && len(messages) > 0 && reflect.DeepEqual(messages[0], opening)
	})
	if resumed < 0 {
		t.Fatal("automatic compaction did not resume provider sampling")
	}
	if followup := sampling[resumed]; len(jsonText(t, followup.messages())) >= len(jsonText(t, compaction.messages())) {
		t.Fatal("automatic compaction did not shrink the serialized model context")
	}
	requireSaid(t, recall, code)
}

func TestLiveAnthropicThreadSendsOnlyNewMessages(t *testing.T) {
	h := newAnthropicHarness(t, &samplerconfig.AnthropicMessages{
		MaxTokens: proto.Int32(2048), PromptCache: &samplerconfig.AnthropicPromptCache{Ttl: proto.String("5m")},
		CacheDiagnostics: proto.Bool(true), PerMessageEffort: proto.Bool(true), MessageThreads: proto.Bool(true),
	}, nil)
	sessionID := h.liveSession(t, anthropicRoute, "low")
	token := "sampler-thread-" + randomHex()
	recallMarker := "ANTHROPIC_THREAD_RECALL_" + randomHex()
	first := h.submitTurn(t, sessionID, "thread-first", "Use the exec tool exactly once to call exec_command with a shell command "+
		"that prints "+token+"; then report the exact printed token.", anthropicTurnBound)
	h.changeEffort(t, sessionID, "thread-effort-change", "high")
	second := h.submitTurn(t, sessionID, "thread-recall", recallMarker+": what exact token did the command print? "+
		"Answer with only the token.", anthropicTurnBound)
	requireSaid(t, first, token)
	requireSaid(t, second, token)

	providers := h.providerIntents(t, sessionID)
	intents := anthropicIntents(t, providers)
	calls := h.samplingCalls(t, sessionID, providers)
	responseIDs := map[string]string{}
	for _, intent := range sampled(intents) {
		responseIDs[intent.id], _ = intent.response(t)["id"].(string)
	}
	var chain []string
	for _, call := range calls {
		chain = append(chain, responseIDs[call.intentID])
	}
	requireChain(t, calls, chain)

	// The effort change reached the provider among the new messages of a continued request.
	recalled := requestForUserMarker(t, intents, recallMarker)
	index := slices.IndexFunc(calls, func(call providerCall) bool { return call.intentID == recalled.id })
	if index < 0 || len(calls[index].continuations) != 1 || calls[index].continuations[0].OmittedInputItems > len(recalled.messages()) {
		t.Fatalf("recall request %s was not one continuation of its thread", recalled.id)
	}
	sent := recalled.messages()[calls[index].continuations[0].OmittedInputItems:]
	if !slices.ContainsFunc(sent, func(message any) bool {
		return object(message)["role"] == "system" && effort(object(message)) == "high"
	}) {
		t.Fatalf("the continued request sent %v, without the effort change", sent)
	}
}
