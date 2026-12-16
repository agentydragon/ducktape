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

func thinkingRequest(config *samplerconfig.AnthropicThinking) *ThinkingConfig {
	if config == nil {
		return nil
	}
	thinking := &ThinkingConfig{Type: config.GetType()}
	if config.BudgetTokens != nil {
		budget := int(config.GetBudgetTokens())
		thinking.BudgetTokens = &budget
	}
	if binding := config.GetBlockBinding(); binding != nil {
		thinking.BlockBinding = &BlockBindingConfig{PrefixMismatchBehavior: binding.GetPrefixMismatchBehavior()}
	}
	return thinking
}
