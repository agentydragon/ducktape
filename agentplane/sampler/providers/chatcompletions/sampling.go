package chatcompletions

import (
	"fmt"
	"math"
)

// SamplingConfig carries only explicitly configured, non-neutral Chat Completions options.
// Provider defaults remain omitted from the request.
type SamplingConfig struct {
	TopP *float64 `json:"top_p,omitempty"`
	TopK *int     `json:"top_k,omitempty"`
}

func (config SamplingConfig) Validate() error {
	if config.TopP == nil && config.TopK == nil {
		return fmt.Errorf("at least one sampling parameter is required")
	}
	if config.TopP != nil && (math.IsNaN(*config.TopP) || math.IsInf(*config.TopP, 0) || *config.TopP < 0 || *config.TopP > 1) {
		return fmt.Errorf("top_p must be between 0 and 1")
	}
	if config.TopK != nil && *config.TopK <= 0 {
		return fmt.Errorf("top_k must be positive")
	}
	return nil
}

func (config SamplingConfig) Equal(other SamplingConfig) bool {
	return pointerEqual(config.TopP, other.TopP) && pointerEqual(config.TopK, other.TopK)
}

func pointerEqual[T comparable](left, right *T) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}
