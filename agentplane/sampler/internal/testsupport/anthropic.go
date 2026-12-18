package testsupport

import (
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// AnthropicTestConfig returns an Anthropic Messages model configuration with prompt caching and adaptive thinking.
func AnthropicTestConfig() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("anthropic"), ProviderModel: proto.String("claude-test"), Api: proto.String("anthropic_messages"),
		ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(), ReasoningEfforts: []string{"low", "high"},
		AnthropicMessages: &samplerconfig.AnthropicMessages{
			MaxTokens: proto.Int32(4096),
			Thinking: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{Adaptive: &samplerconfig.AnthropicAdaptiveThinking{
				BlockBinding: &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")},
			}}},
			PromptCache: &samplerconfig.AnthropicPromptCache{Ttl: proto.String("1h")}, CacheDiagnostics: proto.Bool(true), PerMessageEffort: proto.Bool(true),
			StrictToolInput: proto.Bool(true), EagerInputStreaming: proto.Bool(true),
		},
	}
}
