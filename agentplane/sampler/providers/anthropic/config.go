package anthropic

import "github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"

// ThinkingConfig is the request's `thinking` object, copied from the route's settings.
type ThinkingConfig struct {
	Type         string              `json:"type"`
	BudgetTokens *int                `json:"budget_tokens,omitempty"`
	BlockBinding *BlockBindingConfig `json:"block_binding,omitempty"`
}

type BlockBindingConfig struct {
	PrefixMismatchBehavior string `json:"prefix_mismatch_behavior"`
}

// thinkingRequest is nil without thinking settings.
func thinkingRequest(config *samplerconfig.AnthropicThinking) *ThinkingConfig {
	switch mode := config.GetMode().(type) {
	case *samplerconfig.AnthropicThinking_Adaptive:
		return &ThinkingConfig{Type: "adaptive", BlockBinding: blockBinding(mode.Adaptive.GetBlockBinding())}
	case *samplerconfig.AnthropicThinking_Disabled:
		return &ThinkingConfig{Type: "disabled"}
	case *samplerconfig.AnthropicThinking_Enabled:
		budget := int(mode.Enabled.GetBudgetTokens())
		return &ThinkingConfig{Type: "enabled", BudgetTokens: &budget}
	}
	return nil
}

func blockBinding(binding *samplerconfig.AnthropicBlockBinding) *BlockBindingConfig {
	if binding == nil {
		return nil
	}
	return &BlockBindingConfig{PrefixMismatchBehavior: binding.GetPrefixMismatchBehavior()}
}
