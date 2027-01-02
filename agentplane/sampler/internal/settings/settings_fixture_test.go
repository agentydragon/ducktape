package settings

import (
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// Include a second connection for the Anthropic route cases.
func fixtureConfig() *samplerconfig.Settings {
	config := testsupport.WithCodeModePoolLimits(testsupport.Settings())
	config.Connections["anthropic"] = &samplerconfig.Connection{
		BaseUrl: proto.String("https://anthropic.invalid"),
		Auth:    testsupport.AnthropicAPIKeyAuth("test-anthropic-key"),
	}
	return config
}

func fixtureSettings() Settings {
	return Settings{Settings: fixtureConfig()}
}

func anthropicModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("anthropic"), ProviderModel: proto.String("claude-test"), Api: proto.String("anthropic_messages"),
		ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), ReasoningEfforts: []string{"high"},
		AnthropicMessages: &samplerconfig.AnthropicMessages{
			MaxTokens: proto.Int32(4096),
			Thinking: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{Adaptive: &samplerconfig.AnthropicAdaptiveThinking{
				BlockBinding: &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("drop_block")},
			}}},
			PromptCache: &samplerconfig.AnthropicPromptCache{Ttl: proto.String("1h")},
			Compaction:  &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(12000), KeepRecentTurns: proto.Int32(1)},
		},
	}
}

func chatModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("provider"), ProviderModel: proto.String("qwen"), Api: proto.String("chat_completions"),
		ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), ReasoningEfforts: []string{"medium"},
		ChatSampling: &samplerconfig.ChatSampling{TopP: proto.Float64(0.95), TopK: proto.Int32(20)},
		ChatCompaction: &samplerconfig.ChatCompaction{
			MaxTokens: proto.Int32(2048), KeepRecentTokens: proto.Int32(512),
			SummaryPromptTemplate: proto.String("Summarize all but the last {{.KeepRecentTokens}} tokens."),
			Replacement:           &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_USER.Enum(), Template: proto.String("Summary: {{.Summary}}")},
		},
	}
}
