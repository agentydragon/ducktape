package providerrequest

import (
	"encoding/json"
	"strings"
	"testing"

	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/providertest"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

func TestChatToolResultImagesUseRouteProjectionAfterReload(t *testing.T) {
	textRoute := &samplerconfig.Model{Api: proto.String("chat_completions")}
	imageRoute := proto.CloneOf(textRoute)
	imageRoute.ChatToolResultImages = proto.Bool(true)
	if ProjectionFor(textRoute) == ProjectionFor(imageRoute) {
		t.Fatal("image and text routes would share cached projected history")
	}
	native, err := For(protocol.APIStyleChatCompletions)
	if err != nil {
		t.Fatal(err)
	}
	c := native.NewContext()
	assistant := json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"fixture-image-call","type":"function","function":{"name":"exec","arguments":"{}"}}]}`)
	if err := c.AppendRecords([]json.RawMessage{assistant}); err != nil {
		t.Fatal(err)
	}
	call, err := c.FindCall("fixture-image-call")
	if err != nil {
		t.Fatal(err)
	}
	var parts []protocol.ContentPart
	if err := json.Unmarshal([]byte(`[{"type":"input_text","text":"fixture output"},{"type":"input_image","image_url":"data:image/png;base64,AQID"}]`), &parts); err != nil {
		t.Fatal(err)
	}
	if err := c.AppendToolResult(call, parts, false, protocol.RecordOrigin{}); err != nil {
		t.Fatal(err)
	}
	records, err := c.Records()
	if err != nil {
		t.Fatal(err)
	}
	reloaded := native.NewContext()
	if err := reloaded.AppendRecords(records); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		model *samplerconfig.Model
		want  string
	}{
		{textRoute, `"Tool returned content that this text-only Chat Completions route cannot display."`},
		{imageRoute, `[{"type":"text","text":"fixture output"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AQID"}}]`},
	} {
		projected, err := native.ProjectRecords(reloaded, tc.model, 1)
		if err != nil || len(projected) != 1 {
			t.Fatalf("projected records=%s, err=%v", projected, err)
		}
		var wire map[string]json.RawMessage
		if err := json.Unmarshal(projected[0], &wire); err != nil {
			t.Fatal(err)
		}
		if string(wire["role"]) != `"tool"` || string(wire["tool_call_id"]) != `"fixture-image-call"` ||
			string(wire["content"]) != tc.want || wire["sampler_tool_content"] != nil {
			t.Fatalf("unexpected tool result: %s", projected[0])
		}
	}
}

func TestPreparationFreezesAuthoredPrefixAcrossRequests(t *testing.T) {
	configs := []*samplerconfig.Model{
		{Api: proto.String("chat_completions"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()},
		{Api: proto.String("responses"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}},
		{Api: proto.String("responses"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()}},
		{Api: proto.String("anthropic_messages"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), AnthropicMessages: &samplerconfig.AnthropicMessages{MaxTokens: proto.Int32(1024)}},
	}
	for _, config := range configs {
		t.Run(string(samplersettings.API(config))+"/"+string(samplersettings.Dialect(config)), func(t *testing.T) {
			memory := providertest.MemoryContent{}
			firstInstructions := "fixture original authored prefix"
			snapshot := Snapshot{API: samplersettings.API(config), Instructions: &firstInstructions}
			preparation := Preparation{Model: config}
			first, err := Prepare(memory, snapshot, preparation)
			if err != nil {
				t.Fatal(err)
			}
			if projection, ok := first.History.(Projection); !ok || projection.Key != ProjectionFor(config) {
				t.Fatalf("history = %#v", first.History)
			}
			if samplersettings.API(config) == protocol.APIStyleResponses {
				// Emulate a retained profile authored by an earlier template version.
				wire, err := Render(memory, samplersettings.API(config), first.ProfileID, nil)
				if err != nil {
					t.Fatal(err)
				}
				var retained responses.Request
				if err := json.Unmarshal(wire, &retained); err != nil {
					t.Fatal(err)
				}
				retained.Instructions = firstInstructions
				if samplersettings.Dialect(config) == responses.DialectStandard {
					retained.Tools[0].Description = "original tool description"
					retained.Tools[0].Parameters = json.RawMessage(`{"type":"object","properties":{"legacy":{"type":"string"}}}`)
				}
				first.ProfileID, _, err = responses.StoreRequest(memory, retained)
				if err != nil {
					t.Fatal(err)
				}
			}
			changed := "fixture changed authored prefix"
			snapshot.Instructions, snapshot.PreviousProfileID = &changed, first.ProfileID
			if len(first.PrefixIDs) > 0 {
				snapshot.PreviousFirstID = first.PrefixIDs[0]
			}
			next, err := Prepare(memory, snapshot, preparation)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := Render(memory, samplersettings.API(config), next.ProfileID, next.PrefixIDs)
			if err != nil {
				t.Fatal(err)
			}
			if samplersettings.API(config) == protocol.APIStyleResponses {
				var restored struct {
					Instructions string `json:"instructions"`
				}
				if err := json.Unmarshal(wire, &restored); err != nil {
					t.Fatal(err)
				}
				if restored.Instructions != firstInstructions {
					t.Fatal("retained template instructions changed")
				}
				// Session instructions remain a per-request developer message.
				if !strings.Contains(string(wire), changed) {
					t.Fatal("current Session instructions missing from input")
				}
			} else if !strings.Contains(string(wire), firstInstructions) || strings.Contains(string(wire), changed) {
				t.Fatal("retained system instructions changed")
			}
			if first.ProfileID != next.ProfileID {
				t.Fatal("unchanged profile received another content hash")
			}
		})
	}
}

func TestResponsesCompactionFollowsProjectedHistory(t *testing.T) {
	memory := providertest.MemoryContent{}
	instructions := "current instructions"
	config := &samplerconfig.Model{
		Api: proto.String("responses"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
		Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()},
	}
	recipe, err := Prepare(memory, Snapshot{API: samplersettings.API(config), Instructions: &instructions}, Preparation{Model: config, Compaction: true})
	if err != nil {
		t.Fatal(err)
	}
	history, err := responses.StoreRecord(memory, json.RawMessage(`{"type":"message","role":"user","content":"history"}`))
	if err != nil {
		t.Fatal(err)
	}
	ids := append(recipe.PrefixIDs, history)
	wire, err := Render(memory, samplersettings.API(config), recipe.ProfileID, append(ids, recipe.SuffixIDs...))
	if err != nil {
		t.Fatal(err)
	}
	var restored struct {
		Input []responses.Item `json:"input"`
	}
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	input := restored.Input
	if len(input) != 4 || input[0].Type != responses.ItemAdditionalTools || input[1].Role != "developer" ||
		input[2].Role != "user" || input[3].Type != responses.ItemCompactionTrigger {
		t.Fatalf("unexpected compaction order: %s", wire)
	}
}

func TestResponsesRouteStoreReachesSamplingAndCompactionRequests(t *testing.T) {
	for _, test := range []struct {
		dialect    string
		compaction bool
	}{{"lite", false}, {"lite", true}, {"standard", false}} {
		t.Run(test.dialect+"/"+map[bool]string{false: "sampling", true: "compaction"}[test.compaction], func(t *testing.T) {
			memory := providertest.MemoryContent{}
			config := &samplerconfig.Model{
				Api: proto.String("responses"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
				Responses: &samplerconfig.Responses{ApiDialect: map[string]*samplerconfig.ResponsesDialect{"lite": samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum(), "standard": samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()}[test.dialect], Store: proto.Bool(true)},
			}
			recipe, err := Prepare(memory, Snapshot{API: samplersettings.API(config)}, Preparation{Model: config, Compaction: test.compaction})
			if err != nil {
				t.Fatal(err)
			}
			wire, err := Render(memory, samplersettings.API(config), recipe.ProfileID, append(recipe.PrefixIDs, recipe.SuffixIDs...))
			if err != nil {
				t.Fatal(err)
			}
			var request struct {
				Store bool `json:"store"`
			}
			if err := json.Unmarshal(wire, &request); err != nil {
				t.Fatal(err)
			}
			if !request.Store {
				t.Fatalf("route store did not reach the request: %s", wire)
			}
		})
	}
}

func TestAnthropicCompactionCarriesCompleteNativeContext(t *testing.T) {
	memory := providertest.MemoryContent{}
	native := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"fixture compacted context"}]}`)
	body := anthropic.Request{Model: "fixture-model", MaxTokens: 1024, System: "fixture system", Messages: []json.RawMessage{native}}
	previous, _, err := anthropic.StoreRequest(memory, anthropic.Request{
		System: "retained system", Tools: []anthropic.Tool{{Name: "retained_tool"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := Prepare(memory, Snapshot{API: protocol.APIStyleAnthropicMessages, PreviousProfileID: previous}, Preparation{
		Model: &samplerconfig.Model{Api: proto.String("anthropic_messages")}, Compaction: true, PreparedCompaction: AnthropicCompaction(body),
	})
	if err != nil {
		t.Fatal(err)
	}
	complete, ok := recipe.History.(Complete)
	if !ok || len(complete.IDs) != 1 {
		t.Fatalf("history = %#v", recipe.History)
	}
	wire, err := Render(memory, protocol.APIStyleAnthropicMessages, recipe.ProfileID, complete.IDs)
	if err != nil {
		t.Fatal(err)
	}
	var restored anthropic.Request
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	if len(restored.Messages) != 1 || !strings.Contains(string(restored.Messages[0]), "fixture compacted context") {
		t.Fatalf("lost complete context: %s", wire)
	}
	if restored.System != "retained system" || len(restored.Tools) != 1 || restored.Tools[0].Name != "retained_tool" {
		t.Fatalf("lost previous prefix: %s", wire)
	}
	if body.System != "fixture system" || len(body.Tools) != 0 || len(body.Messages) != 1 || string(body.Messages[0]) != string(native) {
		t.Fatal("preparation mutated the compaction input")
	}
}

// The runtime prepares the compaction body before the Store's lock; the cache-diagnostics previous
// message ID is read under it.
func TestAnthropicCompactionTakesPreviousMessageUnderTheLock(t *testing.T) {
	memory := providertest.MemoryContent{}
	native := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"fixture compacted context"}]}`)
	body := anthropic.Request{Model: "fixture-model", MaxTokens: 1024, Messages: []json.RawMessage{native}, Diagnostics: &anthropic.Diagnostics{}}
	snapshot := Snapshot{API: protocol.APIStyleAnthropicMessages, Continuation: anthropicContinuation{previousID: "msg_fixture_locked"}}
	recipe, err := Prepare(memory, snapshot, Preparation{
		Model: &samplerconfig.Model{Api: proto.String("anthropic_messages")}, Compaction: true, PreparedCompaction: AnthropicCompaction(body),
	})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := Render(memory, protocol.APIStyleAnthropicMessages, recipe.ProfileID, recipe.History.(Complete).IDs)
	if err != nil {
		t.Fatal(err)
	}
	var restored anthropic.Request
	if err := json.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Diagnostics == nil || restored.Diagnostics.PreviousMessageID == nil || *restored.Diagnostics.PreviousMessageID != "msg_fixture_locked" {
		t.Fatalf("diagnostics = %s", wire)
	}
	if body.Diagnostics.PreviousMessageID != nil {
		t.Fatal("preparation mutated the compaction input")
	}
}

func TestChatCompactionUpgradesLegacySamplingProfileForNewRequests(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := &samplerconfig.Model{
		Api: proto.String("chat_completions"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
	}
	preparation := Preparation{Model: config}
	snapshot := Snapshot{API: samplersettings.API(config)}
	first, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := memory.GetContent(first.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(profile.Payload, &settings); err != nil {
		t.Fatal(err)
	}
	delete(settings, "stream_options")
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	legacyID, err := memory.PutContent(profile.Kind, raw)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.PreviousProfileID = legacyID
	snapshot.PreviousFirstID = first.PrefixIDs[0]
	upgraded, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	if upgraded.ProfileID != first.ProfileID || upgraded.PrefixIDs[0] != first.PrefixIDs[0] {
		t.Fatal("upgrade did not preserve the original instructions and tools")
	}
	legacy, err := Render(memory, samplersettings.API(config), legacyID, first.PrefixIDs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacy), "stream_options") {
		t.Fatal("upgrade rewrote a previously committed request")
	}
}

func TestChatEffortUpdatesNewRequestsWithoutChangingRetainedRequests(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := &samplerconfig.Model{
		Api: proto.String("chat_completions"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
		ChatCompaction: &samplerconfig.ChatCompaction{
			MaxTokens: proto.Int32(100), KeepRecentTokens: proto.Int32(32), SummaryPromptTemplate: proto.String("Write a handoff."),
			Replacement: &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT.Enum(), Template: proto.String("{{.Summary}}")},
		},
	}
	snapshot := Snapshot{API: samplersettings.API(config)}
	preparation := Preparation{Model: config, SessionEffort: "medium"}
	first, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.PreviousProfileID, snapshot.PreviousFirstID = first.ProfileID, first.PrefixIDs[0]
	preparation.SessionEffort = "low"
	next, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	preparation.Compaction = true
	compact, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	preparation.Compaction = false
	preparation.SessionEffort = ""
	reset, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		recipe Recipe
		want   string
	}{{"retained", first, "medium"}, {"next", next, "low"}, {"compaction", compact, "low"}, {"default", reset, ""}} {
		t.Run(test.name, func(t *testing.T) {
			wire, err := Render(memory, samplersettings.API(config), test.recipe.ProfileID, test.recipe.PrefixIDs)
			if err != nil {
				t.Fatal(err)
			}
			var request map[string]json.RawMessage
			if err := json.Unmarshal(wire, &request); err != nil {
				t.Fatal(err)
			}
			if test.want == "" {
				if _, ok := request["reasoning_effort"]; ok {
					t.Fatalf("unexpected effort: %s", wire)
				}
				return
			}
			var got string
			if err := json.Unmarshal(request["reasoning_effort"], &got); err != nil || got != test.want {
				t.Fatalf("effort = %q, error = %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestChatSamplingIsPerModelAndOmitsNeutralDefaults(t *testing.T) {
	memory := providertest.MemoryContent{}
	topP, topK, maxTokens := 0.95, 20, 4096
	base := &samplerconfig.Model{
		Api: proto.String("chat_completions"), ProviderModel: proto.String("qwen"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
	}
	snapshot := Snapshot{API: samplersettings.API(base)}
	first, err := Prepare(memory, snapshot, Preparation{Model: base, SessionEffort: "medium"})
	if err != nil {
		t.Fatal(err)
	}

	configured := proto.Clone(base).(*samplerconfig.Model)
	configured.ChatSampling = &samplerconfig.ChatSampling{TopP: proto.Float64(topP), TopK: proto.Int32(int32(topK)), MaxTokens: proto.Int32(int32(maxTokens))}
	snapshot.PreviousProfileID, snapshot.PreviousFirstID = first.ProfileID, first.PrefixIDs[0]
	next, err := Prepare(memory, snapshot, Preparation{Model: configured, SessionEffort: "medium"})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name    string
		recipe  Recipe
		wantTop bool
	}{{"retained request without sampling", first, false}, {"new request with sampling", next, true}} {
		t.Run(test.name, func(t *testing.T) {
			wire, err := Render(memory, samplersettings.API(base), test.recipe.ProfileID, test.recipe.PrefixIDs)
			if err != nil {
				t.Fatal(err)
			}
			var request map[string]json.RawMessage
			if err := json.Unmarshal(wire, &request); err != nil {
				t.Fatal(err)
			}
			if test.wantTop {
				var gotTopP float64
				var gotTopK, gotMaxTokens int
				if err := json.Unmarshal(request["top_p"], &gotTopP); err != nil || gotTopP != topP {
					t.Fatalf("top_p = %v, error = %v; request %s", gotTopP, err, wire)
				}
				if err := json.Unmarshal(request["top_k"], &gotTopK); err != nil || gotTopK != topK {
					t.Fatalf("top_k = %v, error = %v; request %s", gotTopK, err, wire)
				}
				if err := json.Unmarshal(request["max_tokens"], &gotMaxTokens); err != nil || gotMaxTokens != maxTokens {
					t.Fatalf("max_tokens = %v, error = %v; request %s", gotMaxTokens, err, wire)
				}
			} else if _, hasTopP := request["top_p"]; hasTopP {
				t.Fatalf("unexpected top_p: %s", wire)
			} else if _, hasTopK := request["top_k"]; hasTopK {
				t.Fatalf("unexpected top_k: %s", wire)
			} else if _, hasMaxTokens := request["max_tokens"]; hasMaxTokens {
				t.Fatalf("unexpected max_tokens: %s", wire)
			}
			for _, neutral := range []string{"temperature", "min_p", "presence_penalty", "repetition_penalty"} {
				if _, exists := request[neutral]; exists {
					t.Fatalf("neutral parameter %q should be omitted: %s", neutral, wire)
				}
			}
		})
	}
}

func TestChatCompactionBudgetReplacesSamplingMaxTokens(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := &samplerconfig.Model{
		Api: proto.String("chat_completions"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
		ChatSampling: &samplerconfig.ChatSampling{MaxTokens: proto.Int32(4096)},
		ChatCompaction: &samplerconfig.ChatCompaction{
			MaxTokens: proto.Int32(100), KeepRecentTokens: proto.Int32(32), SummaryPromptTemplate: proto.String("Write a handoff."),
			Replacement: &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT.Enum(), Template: proto.String("{{.Summary}}")},
		},
	}
	compact, err := Prepare(memory, Snapshot{API: samplersettings.API(config)}, Preparation{Model: config, Compaction: true})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := Render(memory, samplersettings.API(config), compact.ProfileID, compact.PrefixIDs)
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(wire, &request); err != nil || request.MaxTokens != 100 {
		t.Fatalf("max_tokens = %d, error = %v; request %s", request.MaxTokens, err, wire)
	}
}

func TestChatModelSwitchUpdatesNewRequestWithoutChangingRetainedRequest(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := &samplerconfig.Model{Api: proto.String("chat_completions"), ProviderModel: proto.String("old-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()}
	preparation := Preparation{Model: config, SessionEffort: "low"}
	snapshot := Snapshot{API: samplersettings.API(config)}
	first, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.PreviousProfileID, snapshot.PreviousFirstID = first.ProfileID, first.PrefixIDs[0]
	preparation.Model.ProviderModel = proto.String("new-model")
	next, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		recipe Recipe
		model  string
	}{{first, "old-model"}, {next, "new-model"}} {
		wire, err := Render(memory, samplersettings.API(config), tc.recipe.ProfileID, tc.recipe.PrefixIDs)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal(wire, &body); err != nil || body.Model != tc.model {
			t.Fatalf("request=%s err=%v, want model %s", wire, err, tc.model)
		}
	}
}

// A compaction request offers the sampling tools so the history that calls them stays valid, selects
// none of them, and asks for the summary last.
func TestChatCompactionRequestKeepsToolsSelectsNoneAndAsksLast(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := &samplerconfig.Model{
		Api: proto.String("chat_completions"), ProviderModel: proto.String("fixture-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
		ChatCompaction: &samplerconfig.ChatCompaction{
			MaxTokens: proto.Int32(100), KeepRecentTokens: proto.Int32(12), SummaryPromptTemplate: proto.String("Write a handoff within {{.KeepRecentTokens}} tokens."),
			Replacement: &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT.Enum(), Template: proto.String("{{.Summary}}")},
		},
	}
	preparation := Preparation{Model: config, SessionEffort: "low"}
	snapshot := Snapshot{API: samplersettings.API(config)}
	sampling, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.PreviousProfileID, snapshot.PreviousFirstID = sampling.ProfileID, sampling.PrefixIDs[0]
	preparation.Compaction = true
	compaction, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	type chatRequest struct {
		Tools         json.RawMessage   `json:"tools"`
		ToolChoice    *string           `json:"tool_choice"`
		StreamOptions json.RawMessage   `json:"stream_options"`
		Messages      []json.RawMessage `json:"messages"`
	}
	render := func(recipe Recipe) chatRequest {
		t.Helper()
		wire, err := Render(memory, samplersettings.API(config), recipe.ProfileID, append(recipe.PrefixIDs, recipe.SuffixIDs...))
		if err != nil {
			t.Fatal(err)
		}
		var request chatRequest
		if err := json.Unmarshal(wire, &request); err != nil {
			t.Fatal(err)
		}
		return request
	}
	sample, compact := render(sampling), render(compaction)
	if sample.ToolChoice != nil || string(sample.StreamOptions) != `{"include_usage":true}` || !strings.Contains(string(sample.Tools), `"name":"exec"`) {
		t.Fatalf("sampling request tool_choice=%v stream_options=%s tools=%s", sample.ToolChoice, sample.StreamOptions, sample.Tools)
	}
	if compact.ToolChoice == nil || *compact.ToolChoice != "none" || string(compact.Tools) != string(sample.Tools) {
		t.Fatalf("compaction request tool_choice=%v tools=%s, want none and the sampling tools", compact.ToolChoice, compact.Tools)
	}
	var last struct{ Role, Content string }
	if err := json.Unmarshal(compact.Messages[len(compact.Messages)-1], &last); err != nil || last.Role != "user" || last.Content != "Write a handoff within 12 tokens." {
		t.Fatalf("compaction request ends with %+v (err=%v), want the summary prompt", last, err)
	}
}

// A route switch keeps the retained system prompt and tools, which the retained history was sampled with.
func TestAnthropicModelSwitchKeepsRetainedSystemAndTools(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := &samplerconfig.Model{
		Api: proto.String("anthropic_messages"), ProviderModel: proto.String("old-model"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
		AnthropicMessages: &samplerconfig.AnthropicMessages{MaxTokens: proto.Int32(1024)},
	}
	retainedInstructions, changedInstructions := "retained fixture instructions", "changed fixture instructions"
	first, err := Prepare(memory, Snapshot{API: samplersettings.API(config), Instructions: &retainedInstructions}, Preparation{Model: config})
	if err != nil {
		t.Fatal(err)
	}
	replacement := proto.CloneOf(config)
	replacement.ProviderModel = proto.String("new-model")
	replacement.ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum()
	next, err := Prepare(memory, Snapshot{API: samplersettings.API(config), Instructions: &changedInstructions, PreviousProfileID: first.ProfileID}, Preparation{Model: replacement})
	if err != nil {
		t.Fatal(err)
	}
	render := func(recipe Recipe) anthropic.Request {
		t.Helper()
		wire, err := Render(memory, protocol.APIStyleAnthropicMessages, recipe.ProfileID, nil)
		if err != nil {
			t.Fatal(err)
		}
		var request anthropic.Request
		if err := json.Unmarshal(wire, &request); err != nil {
			t.Fatal(err)
		}
		return request
	}
	before, after := render(first), render(next)
	if after.Model != "new-model" || !strings.Contains(after.System, retainedInstructions) ||
		string(wiretest.MustMarshalJSON(t, after.Tools)) != string(wiretest.MustMarshalJSON(t, before.Tools)) {
		t.Fatalf("switched request model=%q system=%q tools=%s, want the new model with the retained system and tools %s",
			after.Model, after.System, wiretest.MustMarshalJSON(t, after.Tools), wiretest.MustMarshalJSON(t, before.Tools))
	}
}
