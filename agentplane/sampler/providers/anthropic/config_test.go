package anthropic

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

// CLEANUP(added 2026-12-17): drop the legacy form once AnthropicThinking.type is reserved.
func TestThinkingRequestReadsEitherForm(t *testing.T) {
	binding := &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")}
	for _, tc := range []struct {
		name         string
		legacy, mode *samplerconfig.AnthropicThinking
		want         string
	}{
		{
			name:   "adaptive",
			legacy: &samplerconfig.AnthropicThinking{Type: proto.String("adaptive"), BlockBinding: binding},
			mode: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{
				Adaptive: &samplerconfig.AnthropicAdaptiveThinking{BlockBinding: binding},
			}},
			want: `{"type":"adaptive","block_binding":{"prefix_mismatch_behavior":"error"}}`,
		},
		{
			name:   "disabled",
			legacy: &samplerconfig.AnthropicThinking{Type: proto.String("disabled")},
			mode:   &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Disabled{Disabled: &samplerconfig.AnthropicDisabledThinking{}}},
			want:   `{"type":"disabled"}`,
		},
		{
			name:   "enabled",
			legacy: &samplerconfig.AnthropicThinking{Type: proto.String("enabled"), BudgetTokens: proto.Int32(2048)},
			mode: &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Enabled{
				Enabled: &samplerconfig.AnthropicEnabledThinking{BudgetTokens: proto.Int32(2048)},
			}},
			want: `{"type":"enabled","budget_tokens":2048}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for form, config := range map[string]*samplerconfig.AnthropicThinking{"legacy": tc.legacy, "mode": tc.mode} {
				if got := string(wiretest.MustMarshalJSON(t, thinkingRequest(config))); got != tc.want {
					t.Errorf("%s form requested %s, want %s", form, got, tc.want)
				}
			}
		})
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
