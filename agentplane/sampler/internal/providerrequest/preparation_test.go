package providerrequest

import (
	"encoding/json"
	"strings"
	"testing"

	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/providertest"
)

func TestPreparationFreezesAuthoredPrefixAcrossRequests(t *testing.T) {
	configs := []samplersettings.ModelConfig{
		{API: protocol.APIStyleChatCompletions, ProviderModel: "fixture-model", ExecEncoding: protocol.ExecEncodingJSON},
		{API: protocol.APIStyleResponses, ProviderModel: "fixture-model", ExecEncoding: protocol.ExecEncodingJSON, Responses: responses.Config{Dialect: responses.DialectLite}},
		{API: protocol.APIStyleResponses, ProviderModel: "fixture-model", ExecEncoding: protocol.ExecEncodingJSON, Responses: responses.Config{Dialect: responses.DialectStandard}},
		{API: protocol.APIStyleAnthropicMessages, ProviderModel: "fixture-model", ExecEncoding: protocol.ExecEncodingJSON, AnthropicMessages: &anthropic.Config{MaxTokens: 1024}},
	}
	for _, config := range configs {
		t.Run(string(config.API)+"/"+string(config.Responses.Dialect), func(t *testing.T) {
			memory := providertest.MemoryContent{}
			firstInstructions := "fixture original authored prefix"
			snapshot := Snapshot{API: config.API, Instructions: &firstInstructions}
			preparation := Preparation{ModelConfig: config}
			first, err := Prepare(memory, snapshot, preparation)
			if err != nil {
				t.Fatal(err)
			}
			if projection, ok := first.History.(Projection); !ok || projection.Key != ProjectionFor(config) {
				t.Fatalf("history = %#v", first.History)
			}
			if config.API == protocol.APIStyleResponses {
				// Emulate a retained profile authored by an earlier template version.
				wire, err := Render(memory, config.API, first.ProfileID, nil)
				if err != nil {
					t.Fatal(err)
				}
				var retained responses.Request
				if err := json.Unmarshal(wire, &retained); err != nil {
					t.Fatal(err)
				}
				retained.Instructions = firstInstructions
				if config.Responses.Dialect == responses.DialectStandard {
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
			wire, err := Render(memory, config.API, next.ProfileID, next.PrefixIDs)
			if err != nil {
				t.Fatal(err)
			}
			if config.API == protocol.APIStyleResponses {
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
	config := samplersettings.ModelConfig{
		API: protocol.APIStyleResponses, ProviderModel: "fixture-model", ExecEncoding: protocol.ExecEncodingJSON,
		Responses: responses.Config{Dialect: responses.DialectLite},
	}
	recipe, err := Prepare(memory, Snapshot{API: config.API, Instructions: &instructions}, Preparation{ModelConfig: config, Compaction: true})
	if err != nil {
		t.Fatal(err)
	}
	history, err := responses.StoreRecord(memory, json.RawMessage(`{"type":"message","role":"user","content":"history"}`))
	if err != nil {
		t.Fatal(err)
	}
	ids := append(recipe.PrefixIDs, history)
	wire, err := Render(memory, config.API, recipe.ProfileID, append(ids, recipe.SuffixIDs...))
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

func TestAnthropicCompactionCarriesCompleteNativeContext(t *testing.T) {
	memory := providertest.MemoryContent{}
	native := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"fixture compacted context"}]}`)
	body := &anthropic.Request{Model: "fixture-model", MaxTokens: 1024, System: "fixture system", Messages: []json.RawMessage{native}}
	previous, _, err := anthropic.StoreRequest(memory, anthropic.Request{
		System: "retained system", Tools: []anthropic.Tool{{Name: "retained_tool"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := Prepare(memory, Snapshot{API: protocol.APIStyleAnthropicMessages, PreviousProfileID: previous}, Preparation{
		ModelConfig: samplersettings.ModelConfig{API: protocol.APIStyleAnthropicMessages}, Compaction: true, AnthropicCompactionRequest: body,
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

func TestChatCompactionUpgradesLegacySamplingProfileForNewRequests(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := samplersettings.ModelConfig{
		API: protocol.APIStyleChatCompletions, ProviderModel: "fixture-model", ExecEncoding: protocol.ExecEncodingJSON,
	}
	preparation := Preparation{ModelConfig: config}
	snapshot := Snapshot{API: config.API}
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
	legacy, err := Render(memory, config.API, legacyID, first.PrefixIDs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacy), "stream_options") {
		t.Fatal("upgrade rewrote a previously committed request")
	}
}

func TestChatEffortUpdatesNewRequestsWithoutChangingRetainedRequests(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := samplersettings.ModelConfig{
		API: protocol.APIStyleChatCompletions, ProviderModel: "fixture-model", ExecEncoding: protocol.ExecEncodingJSON,
		ChatCompaction: &chatcompletions.CompactionConfig{
			MaxTokens: 100, KeepRecentTokens: new(32), SummaryPromptTemplate: "Write a handoff.",
			Replacement: chatcompletions.CompactionReplacement{Role: "assistant", Template: "{{.Summary}}"},
		},
	}
	snapshot := Snapshot{API: config.API}
	preparation := Preparation{ModelConfig: config, SessionEffort: "medium"}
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
			wire, err := Render(memory, config.API, test.recipe.ProfileID, test.recipe.PrefixIDs)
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
	topP, topK := 0.95, 20
	base := samplersettings.ModelConfig{
		API: protocol.APIStyleChatCompletions, ProviderModel: "qwen", ExecEncoding: protocol.ExecEncodingJSON,
	}
	snapshot := Snapshot{API: base.API}
	first, err := Prepare(memory, snapshot, Preparation{ModelConfig: base, SessionEffort: "medium"})
	if err != nil {
		t.Fatal(err)
	}

	configured := base
	configured.ChatSampling = &chatcompletions.SamplingConfig{TopP: &topP, TopK: &topK}
	snapshot.PreviousProfileID, snapshot.PreviousFirstID = first.ProfileID, first.PrefixIDs[0]
	next, err := Prepare(memory, snapshot, Preparation{ModelConfig: configured, SessionEffort: "medium"})
	if err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name    string
		recipe  Recipe
		wantTop bool
	}{{"retained request without sampling", first, false}, {"new request with sampling", next, true}} {
		t.Run(test.name, func(t *testing.T) {
			wire, err := Render(memory, base.API, test.recipe.ProfileID, test.recipe.PrefixIDs)
			if err != nil {
				t.Fatal(err)
			}
			var request map[string]json.RawMessage
			if err := json.Unmarshal(wire, &request); err != nil {
				t.Fatal(err)
			}
			if test.wantTop {
				var gotTopP float64
				var gotTopK int
				if err := json.Unmarshal(request["top_p"], &gotTopP); err != nil || gotTopP != topP {
					t.Fatalf("top_p = %v, error = %v; request %s", gotTopP, err, wire)
				}
				if err := json.Unmarshal(request["top_k"], &gotTopK); err != nil || gotTopK != topK {
					t.Fatalf("top_k = %v, error = %v; request %s", gotTopK, err, wire)
				}
			} else if _, hasTopP := request["top_p"]; hasTopP {
				t.Fatalf("unexpected top_p: %s", wire)
			} else if _, hasTopK := request["top_k"]; hasTopK {
				t.Fatalf("unexpected top_k: %s", wire)
			}
			for _, neutral := range []string{"temperature", "min_p", "presence_penalty", "repetition_penalty"} {
				if _, exists := request[neutral]; exists {
					t.Fatalf("neutral parameter %q should be omitted: %s", neutral, wire)
				}
			}
		})
	}
}

func TestChatModelSwitchUpdatesNewRequestWithoutChangingRetainedRequest(t *testing.T) {
	memory := providertest.MemoryContent{}
	config := samplersettings.ModelConfig{API: protocol.APIStyleChatCompletions, ProviderModel: "old-model", ExecEncoding: protocol.ExecEncodingJSON}
	preparation := Preparation{ModelConfig: config, SessionEffort: "low"}
	snapshot := Snapshot{API: config.API}
	first, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.PreviousProfileID, snapshot.PreviousFirstID = first.ProfileID, first.PrefixIDs[0]
	preparation.ModelConfig.ProviderModel = "new-model"
	next, err := Prepare(memory, snapshot, preparation)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		recipe Recipe
		model  string
	}{{first, "old-model"}, {next, "new-model"}} {
		wire, err := Render(memory, config.API, tc.recipe.ProfileID, tc.recipe.PrefixIDs)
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
