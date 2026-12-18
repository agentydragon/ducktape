package anthropic

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

func TestThinkingRequest(t *testing.T) {
	binding := &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")}
	for _, tc := range []struct {
		name   string
		config *samplerconfig.AnthropicThinking
		want   string
	}{
		{
			name: "adaptive",
			config: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{
				Adaptive: &samplerconfig.AnthropicAdaptiveThinking{BlockBinding: binding},
			}},
			want: `{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"error"}}`,
		},
		{
			name:   "disabled",
			config: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Disabled{Disabled: &samplerconfig.AnthropicDisabledThinking{}}},
			want:   `{"type":"disabled"}`,
		},
		{
			name: "enabled",
			config: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Enabled{
				Enabled: &samplerconfig.AnthropicEnabledThinking{BudgetTokens: proto.Int32(2048)},
			}},
			want: `{"type":"enabled","budget_tokens":2048}`,
		},
	} {
		if got := string(wiretest.MustMarshalJSON(t, thinkingRequest(tc.config))); got != tc.want {
			t.Errorf("%s requested %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestBlockBindingBetaFollowsTheModeForm(t *testing.T) {
	config := testConfig()
	config.PerMessageEffort = nil
	config.Thinking = &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{
		Adaptive: &samplerconfig.AnthropicAdaptiveThinking{BlockBinding: &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")}},
	}}
	if got := anthropicBetas(config); got != "thinking-binding-controls-2026-08-01" {
		t.Fatalf("betas %q", got)
	}
}
