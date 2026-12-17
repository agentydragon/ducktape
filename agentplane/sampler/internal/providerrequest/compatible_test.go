package providerrequest

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

func responsesModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("provider"), ProviderModel: proto.String("test-model"), Api: proto.String("responses"),
		Responses: &samplerconfig.Responses{Dialect: proto.String("lite")}, ExecEncoding: proto.String("freeform"),
	}
}

func anthropicModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("anthropic"), ProviderModel: proto.String("claude-test"), Api: proto.String("anthropic_messages"),
		ExecEncoding: proto.String("json"),
		AnthropicMessages: &samplerconfig.AnthropicMessages{
			MaxTokens:  proto.Int32(4096),
			Thinking:   &samplerconfig.AnthropicThinking{Type: proto.String("adaptive")},
			Compaction: &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(12000), KeepRecentTurns: proto.Int32(1)},
		},
	}
}

func chatModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("provider"), ProviderModel: proto.String("qwen"), Api: proto.String("chat_completions"),
		ExecEncoding:   proto.String("json"),
		ChatSampling:   &samplerconfig.ChatSampling{TopK: proto.Int32(20)},
		ChatCompaction: &samplerconfig.ChatCompaction{KeepRecentTokens: proto.Int32(512)},
	}
}

func chatReplacingAsUser() *samplerconfig.Model {
	model := chatModel()
	model.ChatCompaction.Replacement = &samplerconfig.ChatCompactionReplacement{Role: proto.String("user")}
	return model
}

func anthropicKeepingNoTurns() *samplerconfig.Model {
	model := anthropicModel()
	model.AnthropicMessages.Compaction.KeepRecentTurns = nil
	return model
}

func anthropicThinkingOnBudget() *samplerconfig.Model {
	model := anthropicModel()
	model.AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Type: proto.String("enabled"), BudgetTokens: proto.Int32(2048)}
	return model
}

func TestCompatibleTracksContinuationSemantics(t *testing.T) {
	edited := func(base func() *samplerconfig.Model, edit func(*samplerconfig.Model)) *samplerconfig.Model {
		model := base()
		edit(model)
		return model
	}
	for _, tc := range []struct {
		name          string
		current       func() *samplerconfig.Model
		edit          func(*samplerconfig.Model)
		grouped, want bool
	}{
		{"identical Responses", responsesModel, func(*samplerconfig.Model) {}, false, true},
		{"compaction threshold", responsesModel, func(m *samplerconfig.Model) { m.AutoCompactTokens = proto.Int32(100) }, false, true},
		{"Responses dialect", responsesModel, func(m *samplerconfig.Model) { m.Responses.Dialect = proto.String("standard") }, true, false},
		{"connection", responsesModel, func(m *samplerconfig.Model) { m.Connection = proto.String("other") }, true, false},
		{"exec encoding", responsesModel, func(m *samplerconfig.Model) { m.ExecEncoding = proto.String("json") }, true, false},
		{"ungrouped provider model", responsesModel, func(m *samplerconfig.Model) { m.ProviderModel = proto.String("other") }, false, false},
		{"grouped provider model", responsesModel, func(m *samplerconfig.Model) { m.ProviderModel = proto.String("other") }, true, true},
		{"identical Anthropic", anthropicModel, func(*samplerconfig.Model) {}, false, true},
		{"Anthropic thinking", anthropicModel, func(m *samplerconfig.Model) { m.AnthropicMessages.Thinking.Type = proto.String("disabled") }, true, false},
		{"chat compaction", chatModel, func(m *samplerconfig.Model) { m.ChatCompaction.KeepRecentTokens = proto.Int32(1024) }, true, false},
		{"chat sampling", chatModel, func(m *samplerconfig.Model) { m.ChatSampling.TopK = proto.Int32(40) }, false, true},
		{"API", chatModel, func(m *samplerconfig.Model) { m.Api = proto.String("responses") }, true, false},
		{"explicit default bool", anthropicModel, func(m *samplerconfig.Model) { m.AnthropicMessages.PerMessageEffort = proto.Bool(false) }, false, true},
		{"explicit default int", anthropicKeepingNoTurns, func(m *samplerconfig.Model) { m.AnthropicMessages.Compaction.KeepRecentTurns = proto.Int32(0) }, false, true},
		// CLEANUP(added 2026-12-17): drop these once the deprecated string settings are reserved.
		{"exec encoding enum form", responsesModel, func(m *samplerconfig.Model) {
			m.ExecEncoding, m.ExecToolEncoding = nil, samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum()
		}, false, true},
		{"other exec encoding enum", responsesModel, func(m *samplerconfig.Model) {
			m.ExecEncoding, m.ExecToolEncoding = nil, samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
		}, true, false},
		{"Responses dialect enum form", responsesModel, func(m *samplerconfig.Model) {
			m.Responses.Dialect, m.Responses.ApiDialect = nil, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()
		}, false, true},
		{"other Responses dialect enum", responsesModel, func(m *samplerconfig.Model) {
			m.Responses.Dialect, m.Responses.ApiDialect = nil, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
		}, true, false},
		{"replacement role enum form", chatReplacingAsUser, func(m *samplerconfig.Model) {
			m.ChatCompaction.Replacement.Role, m.ChatCompaction.Replacement.MessageRole = nil, samplerconfig.ChatRole_CHAT_ROLE_USER.Enum()
		}, false, true},
		{"other replacement role enum", chatReplacingAsUser, func(m *samplerconfig.Model) {
			m.ChatCompaction.Replacement.Role, m.ChatCompaction.Replacement.MessageRole = nil, samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT.Enum()
		}, true, false},
		// CLEANUP(added 2026-12-17): drop these once AnthropicThinking.type is reserved.
		{"thinking mode form", anthropicModel, func(m *samplerconfig.Model) {
			m.AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{Adaptive: &samplerconfig.AnthropicAdaptiveThinking{}}}
		}, false, true},
		{"other thinking mode", anthropicModel, func(m *samplerconfig.Model) {
			m.AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Disabled{Disabled: &samplerconfig.AnthropicDisabledThinking{}}}
		}, true, false},
		{"thinking budget mode form", anthropicThinkingOnBudget, func(m *samplerconfig.Model) {
			m.AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Enabled{Enabled: &samplerconfig.AnthropicEnabledThinking{BudgetTokens: proto.Int32(2048)}}}
		}, false, true},
		{"other thinking budget in mode form", anthropicThinkingOnBudget, func(m *samplerconfig.Model) {
			m.AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Enabled{Enabled: &samplerconfig.AnthropicEnabledThinking{BudgetTokens: proto.Int32(1024)}}}
		}, true, false},
		{"kept turns", anthropicKeepingNoTurns, func(m *samplerconfig.Model) { m.AnthropicMessages.Compaction.KeepRecentTurns = proto.Int32(1) }, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := edited(tc.current, tc.edit)
			if got := Compatible(tc.current(), target, tc.grouped); got != tc.want {
				t.Fatalf("compatible=%v, want %v", got, tc.want)
			}
			if got := Compatible(target, tc.current(), tc.grouped); got != tc.want {
				t.Fatalf("reverse compatible=%v, want %v", got, tc.want)
			}
		})
	}
}
