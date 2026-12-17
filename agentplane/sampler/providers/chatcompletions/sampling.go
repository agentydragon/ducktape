package chatcompletions

import "github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"

// SamplingConfig carries only explicitly configured, non-neutral Chat Completions options.
// Provider defaults remain omitted from the request.
type SamplingConfig struct {
	TopP      *float64 `json:"top_p,omitempty"`
	TopK      *int     `json:"top_k,omitempty"`
	MaxTokens *int     `json:"max_tokens,omitempty"`
}

// SamplingFromConfig is the request form of a route's chat_sampling; unset means provider defaults.
func SamplingFromConfig(config *samplerconfig.ChatSampling) SamplingConfig {
	var sampling SamplingConfig
	if config == nil {
		return sampling
	}
	if config.TopP != nil {
		sampling.TopP = config.TopP
	}
	if config.TopK != nil {
		topK := int(config.GetTopK())
		sampling.TopK = &topK
	}
	if config.MaxTokens != nil {
		maxTokens := int(config.GetMaxTokens())
		sampling.MaxTokens = &maxTokens
	}
	return sampling
}

func (config SamplingConfig) Equal(other SamplingConfig) bool {
	return pointerEqual(config.TopP, other.TopP) && pointerEqual(config.TopK, other.TopK) &&
		pointerEqual(config.MaxTokens, other.MaxTokens)
}

func pointerEqual[T comparable](left, right *T) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
