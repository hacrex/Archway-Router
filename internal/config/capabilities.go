package config

import (
	"fmt"
	"strings"
)

const (
	Supported   = "supported"
	Unsupported = "unsupported"
	Unknown     = "unknown"
)

// ModelCapabilities is operator-supplied, never guessed from a model name.
// Zero token limits mean unknown; limits are distinct from billing ceilings.
type ModelCapabilities struct {
	Features        map[string]string `json:"features,omitempty"`
	MaxInputTokens  int64             `json:"max_input_tokens,omitempty"`
	MaxOutputTokens int64             `json:"max_output_tokens,omitempty"`
	ContextWindow   int64             `json:"context_window,omitempty"`
}

var featureNames = []string{"chat", "messages", "responses", "embeddings", "streaming", "tools", "structured_output", "vision", "audio", "reasoning"}

func Features() []string { return append([]string(nil), featureNames...) }

func (m ModelCapabilities) Validate() error {
	if m.MaxInputTokens < 0 || m.MaxOutputTokens < 0 || m.ContextWindow < 0 {
		return fmt.Errorf("token limits cannot be negative")
	}
	for k, v := range m.Features {
		found := false
		for _, f := range featureNames {
			if f == k {
				found = true
				break
			}
		}
		if !found || (v != Supported && v != Unsupported && v != Unknown) {
			return fmt.Errorf("invalid capability %q=%q", k, v)
		}
	}
	return nil
}

func (c *Config) validateCapabilities(provs map[string]bool) error {
	for k, v := range c.ModelCapabilities {
		p, m, ok := strings.Cut(k, "/")
		if !ok || !provs[p] || m == "" {
			return fmt.Errorf("config: model_capabilities key %q must target an existing provider/model", k)
		}
		if err := v.Validate(); err != nil {
			return fmt.Errorf("config: model_capabilities %q: %w", k, err)
		}
	}
	return nil
}
