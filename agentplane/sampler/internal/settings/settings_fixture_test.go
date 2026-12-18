package settings

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// fixtureConfig is a valid settings file: one Responses route on a bearer connection, plus an unused Anthropic
// connection that Anthropic route cases can name.
func fixtureConfig() *samplerconfig.Settings {
	return &samplerconfig.Settings{
		EnvironmentNamespace: proto.String("fixture"),
		Models:               map[string]*samplerconfig.Model{"test-model": responsesModel()},
		Connections: map[string]*samplerconfig.Connection{
			"provider": {BaseUrl: proto.String("https://model.invalid"), Auth: testsupport.BearerAuth("test-credential")},
			"anthropic": {
				BaseUrl: proto.String("https://anthropic.invalid"),
				Auth:    testsupport.AnthropicAPIKeyAuth("test-anthropic-key"),
			},
		},
		DatabaseUrl: proto.String("postgresql://fixture.invalid/sampler"),
		ListenTls: &peertlsconfig.ServerTLSListener{
			Listen: proto.String("127.0.0.1:8083"), CertFile: proto.String("/fixture/tls.crt"), KeyFile: proto.String("/fixture/tls.key"),
		},
		PlatformInstructions: proto.String("Fixture Agentplane guidance."),
		CodeModeHost:         proto.String("/fixture/host"), ExecutorCodex: proto.String("/fixture/codex"), Logs: proto.String("/fixture/logs"),
		Executor: &samplerconfig.Settings_InsecureLocaltestDirectExecutor{
			InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String("127.0.0.1:4501")},
		},
		MaxLiveSessions: proto.Int32(2), RpcTimeout: durationpb.New(10 * time.Second), Lease: durationpb.New(time.Minute),
	}
}

// CLEANUP(added 2026-12-18): becomes fixtureConfig's listener once producers write rpc (step 2).
func rpcListener() *listenerconfig.Listener {
	return &listenerconfig.Listener{
		ListenAddress: proto.String("127.0.0.1:8083"),
		Tls:           &listenerconfig.TLS{CertFile: proto.String("/fixture/tls.crt"), KeyFile: proto.String("/fixture/tls.key")},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String("/fixture/ca.crt")},
	}
}

func fixtureSettings() Settings {
	return Settings{fixtureConfig()}
}

func responsesModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("provider"), ProviderModel: proto.String("test-model"), Api: proto.String("responses"),
		Responses: &samplerconfig.Responses{Dialect: proto.String("lite")}, ExecEncoding: proto.String("freeform"),
		ReasoningEfforts: []string{"", "high"},
	}
}

func anthropicModel() *samplerconfig.Model {
	return &samplerconfig.Model{
		Connection: proto.String("anthropic"), ProviderModel: proto.String("claude-test"), Api: proto.String("anthropic_messages"),
		ExecEncoding: proto.String("json"), ReasoningEfforts: []string{"high"},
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
		ExecEncoding: proto.String("json"), ReasoningEfforts: []string{"medium"},
		ChatSampling: &samplerconfig.ChatSampling{TopP: proto.Float64(0.95), TopK: proto.Int32(20)},
		ChatCompaction: &samplerconfig.ChatCompaction{
			MaxTokens: proto.Int32(2048), KeepRecentTokens: proto.Int32(512),
			SummaryPromptTemplate: proto.String("Summarize all but the last {{.KeepRecentTokens}} tokens."),
			Replacement:           &samplerconfig.ChatCompactionReplacement{Role: proto.String("user"), Template: proto.String("Summary: {{.Summary}}")},
		},
	}
}
