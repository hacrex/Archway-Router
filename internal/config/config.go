// Package config loads and validates the router configuration (JSON).
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/example/archway/internal/egress"
	"math"
	"net"
	"net/url"
	"os"
	"path"
	"strings"
)

type Target struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Weight   int    `json:"weight,omitempty"` // share for the "weighted" strategy, default 1
	// Tags is a comma-separated list of labels on a target, e.g. "coding".
	// Target stays comparable (it is used as a map key), so tags are a plain
	// string. The coding strategy and the auto/coding combo read them.
	Tags string `json:"tags,omitempty"`
	// ReasoningEffort is the effort level passed to models that support it
	// (off, low, medium, high). Empty means not set and the provider default
	// applies. Only meaningful for providers that accept a reasoning_effort
	// parameter.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

func (t Target) String() string { return t.Provider + "/" + t.Model }

type Provider struct {
	Name          string   `json:"name"`
	Execution     string   `json:"execution,omitempty"` // operator-declared local, cloud, or unknown
	Type          string   `json:"type"`                // openai, anthropic or gemini
	BaseURL       string   `json:"base_url"`
	KeyEnvs       []string `json:"key_envs"` // env var names, tried in order (key 1, key 2, ...)
	RPM           int      `json:"rpm"`      // 0 = unlimited
	MaxConcurrent int      `json:"max_concurrent"`
	DailyRequests int      `json:"daily_requests"` // 0 = unlimited; resets at 00:00 UTC
	DailyTokens   int64    `json:"daily_tokens"`   // 0 = unlimited; resets at 00:00 UTC

	// StaticKeys are decrypted UI-managed keys. Never read from or written to JSON.
	StaticKeys []string `json:"-"`
}

// Price is USD per million tokens.
type Price struct {
	In              float64 `json:"in"`
	Out             float64 `json:"out"`
	Free            bool    `json:"free,omitempty"`
	MaxInputTokens  int64   `json:"max_input_tokens,omitempty"`
	MaxOutputTokens int64   `json:"max_output_tokens,omitempty"`
}

// PriceState distinguishes explicit free pricing from missing/incomplete entries.
type PriceState string

const (
	PriceUnknown PriceState = "unknown"
	PriceFree    PriceState = "free"
	PricePaid    PriceState = "paid"
)

func (p Price) State(known bool) PriceState {
	if !known {
		return PriceUnknown
	}
	if p.In > 0 || p.Out > 0 {
		return PricePaid
	}
	if p.Free {
		return PriceFree
	}
	return PriceUnknown
}
func (p Price) Cost(in, out int64) float64 { return (float64(in)*p.In + float64(out)*p.Out) / 1e6 }

// Keys resolves the provider keys from the environment. Keys are never stored
// in the config file. A provider with no key_envs gets one empty key (keyless
// local servers such as Ollama).
func (p Provider) Keys() []string {
	if p.StaticKeys != nil {
		return p.StaticKeys
	}
	if len(p.KeyEnvs) == 0 {
		return []string{""}
	}
	var out []string
	for _, e := range p.KeyEnvs {
		if v := os.Getenv(e); v != "" {
			out = append(out, v)
		}
	}
	return out
}

type Combo struct {
	Name     string   `json:"name"`
	Strategy string   `json:"strategy"` // priority, last-good, round-robin, weighted, cost-optimized or headroom
	Targets  []Target `json:"targets"`
	// TrimTokens is the maximum estimated input tokens per request on this
	// combo. 0 means no trimming. When set and the client does not send the
	// bypass header, requests estimated to exceed it have older messages
	// dropped before being sent upstream.
	TrimTokens int `json:"trim_tokens,omitempty"`
}

func validStrategy(s string) bool {
	switch s {
	case "priority", "last-good", "round-robin", "weighted", "cost-optimized", "headroom", "fast", "coding":
		return true
	}
	return false
}

type Budget struct {
	DailyUSD   float64 `json:"daily_usd"`   // per UTC day, 0 = no cap
	MonthlyUSD float64 `json:"monthly_usd"` // per UTC month, 0 = no cap
	// WarningPct shows a warning on the Overview once this share of any cap is
	// spent (default 80, 0 = 80, negative disables).
	WarningPct float64 `json:"warning_pct"`
	// Keys caps spending per client key. The map key is the key id (preferred)
	// or the key name shown in `archway keys list`.
	Keys map[string]Limit `json:"keys"`
	// Combos caps spending per combo, by the name the client sends.
	Combos map[string]Limit `json:"combos"`
}

// Limit is a spending cap in USD.
type Limit struct {
	DailyUSD   float64 `json:"daily_usd"`
	MonthlyUSD float64 `json:"monthly_usd"`
}

type Breaker struct {
	Threshold   int `json:"threshold"`
	CooldownSec int `json:"cooldown_sec"`
}

type Config struct {
	Listen                 string     `json:"listen"`
	DataDir                string     `json:"data_dir"`
	Retries                int        `json:"retries"`
	FirstByteTimeoutSec    int        `json:"first_byte_timeout_sec"`
	ResponseIdleTimeoutSec int        `json:"response_idle_timeout_sec,omitempty"`
	RequestTimeoutSec      int        `json:"request_timeout_sec,omitempty"` // zero preserves unbounded total upstream duration
	Breaker                Breaker    `json:"breaker"`
	Providers              []Provider `json:"providers"`
	Combos                 []Combo    `json:"combos"`
	// Pricing is keyed "provider/model". Missing entries cost 0 (free tier).
	Pricing map[string]Price `json:"pricing"`
	// Budget stops spending once a daily or monthly USD cap is reached. It uses
	// the pricing table, so only priced targets count toward it.
	Budget Budget `json:"budget"`
	// StrictBudget is startup-only and preserves legacy soft caps when false.
	NetworkPolicy            string                       `json:"network_policy,omitempty"` // startup-only, legacy by default
	StrictBudget             bool                         `json:"strict_budget,omitempty"`
	ModelCapabilities        map[string]ModelCapabilities `json:"model_capabilities,omitempty"`
	RequireKnownCapabilities bool                         `json:"require_known_capabilities,omitempty"`
	// Aliases map a model name a client sends to a combo (or provider/model).
	// "*" matches any run of characters: {"claude-opus-*": "smart", "claude-*haiku*": "fast"}.
	Aliases map[string]string `json:"aliases"`
	// By default the router asks for a final usage chunk on streamed requests
	// (stream_options.include_usage) so tokens can be counted. Set this if a
	// provider rejects that option.
	DisableStreamUsage bool `json:"disable_stream_usage"`
	// BodyLogs, when enabled, stores redacted request bodies for a limited time
	// so they can be inspected through the admin API. Off by default because
	// bodies can contain secrets and message content.
	BodyLogs BodyLogConfig `json:"body_logs"`
}

// BodyLogConfig controls opt-in request body logging.
type BodyLogConfig struct {
	Enabled    bool  `json:"enabled"`     // whether to store request bodies
	MaxDays    int   `json:"max_days"`    // how many days to keep bodies (0 = 7 days)
	MaxBytes   int64 `json:"max_bytes"`   // max body size to store (0 = 1 MiB)
	RedactKeys bool  `json:"redact_keys"` // redact values whose keys look like secrets
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c.ApplyDefaults()
	return &c, c.Validate()
}

func (c *Config) ApplyDefaults() {
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8787" // loopback by default
	}
	if c.DataDir == "" {
		c.DataDir = "./data"
	}
	if c.Retries == 0 {
		c.Retries = 1
	}
	if c.FirstByteTimeoutSec == 0 {
		c.FirstByteTimeoutSec = 60
	}
	if c.ResponseIdleTimeoutSec == 0 {
		c.ResponseIdleTimeoutSec = 120
	}
	if c.Breaker.Threshold == 0 {
		c.Breaker.Threshold = 3
	}
	if c.Breaker.CooldownSec == 0 {
		c.Breaker.CooldownSec = 30
	}
	if c.Budget.WarningPct == 0 {
		c.Budget.WarningPct = 80
	}
	if c.BodyLogs.MaxDays == 0 {
		c.BodyLogs.MaxDays = 7
	}
	if c.BodyLogs.MaxBytes == 0 {
		c.BodyLogs.MaxBytes = 1 << 20
	}
	for i := range c.Providers {
		if c.Providers[i].Type == "" {
			c.Providers[i].Type = "openai"
		}
	}
	for i := range c.Combos {
		if c.Combos[i].Strategy == "" {
			c.Combos[i].Strategy = "priority"
		}
	}
}

func (c *Config) Validate() error {
	if !egress.Valid(c.NetworkPolicy) {
		return fmt.Errorf("config: invalid network_policy")
	}
	if egress.Protected(c.NetworkPolicy) && c.BodyLogs.Enabled {
		return fmt.Errorf("config: body logs must be disabled in protected network mode")
	}
	if c.ResponseIdleTimeoutSec < 0 || c.FirstByteTimeoutSec < 0 || c.RequestTimeoutSec < 0 {
		return fmt.Errorf("config: timeout values cannot be negative")
	}
	if int64(c.RequestTimeoutSec) > math.MaxInt64/1_000_000_000 {
		return fmt.Errorf("config: request timeout exceeds duration range")
	}
	provs := map[string]bool{}
	for _, p := range c.Providers {
		if p.Name == "" || strings.Contains(p.Name, "/") {
			return fmt.Errorf("config: provider name %q must be non-empty and contain no '/'", p.Name)
		}
		if provs[p.Name] {
			return fmt.Errorf("config: duplicate provider %q", p.Name)
		}
		provs[p.Name] = true
		if egress.Protected(c.NetworkPolicy) && egress.Allows(c.NetworkPolicy, p.Execution) {
			if err := egress.Endpoint(p.Execution, p.BaseURL); err != nil {
				return fmt.Errorf("config: provider %q: %w", p.Name, err)
			}
		}
		if p.Execution != "" && p.Execution != "local" && p.Execution != "cloud" && p.Execution != "unknown" {
			return fmt.Errorf("config: provider %q: invalid execution classification", p.Name)
		}
		if p.Type != "openai" && p.Type != "anthropic" && p.Type != "gemini" {
			return fmt.Errorf("config: provider %q: unsupported type %q", p.Name, p.Type)
		}
		u, err := url.Parse(p.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
			return fmt.Errorf("config: provider %q: base_url must be an absolute http(s) URL without credentials, query or fragment", p.Name)
		}
	}
	if err := c.validateCapabilities(provs); err != nil {
		return err
	}
	for k, pr := range c.Pricing {
		i := strings.Index(k, "/")
		if i <= 0 || i == len(k)-1 || !provs[k[:i]] || pr.In < 0 || pr.Out < 0 || math.IsNaN(pr.In) || math.IsNaN(pr.Out) || math.IsInf(pr.In, 0) || math.IsInf(pr.Out, 0) || pr.MaxInputTokens < 0 || pr.MaxOutputTokens < 0 || (pr.Free && (pr.In > 0 || pr.Out > 0)) {
			return fmt.Errorf("config: pricing key %q must be an existing provider/model with non-negative prices", k)
		}
	}
	if c.Budget.DailyUSD < 0 || c.Budget.MonthlyUSD < 0 {
		return fmt.Errorf("config: budget caps cannot be negative")
	}
	for id, l := range c.Budget.Keys {
		if id == "" {
			return fmt.Errorf("config: budget.keys needs a key id or name")
		}
		if l.DailyUSD < 0 || l.MonthlyUSD < 0 {
			return fmt.Errorf("config: budget.keys[%q]: caps cannot be negative", id)
		}
	}
	for name, l := range c.Budget.Combos {
		if name == "" {
			return fmt.Errorf("config: budget.combos needs a combo name")
		}
		if l.DailyUSD < 0 || l.MonthlyUSD < 0 {
			return fmt.Errorf("config: budget.combos[%q]: caps cannot be negative", name)
		}
	}
	for pat, target := range c.Aliases {
		if _, err := path.Match(pat, ""); err != nil || pat == "" || target == "" {
			return fmt.Errorf("config: alias %q -> %q is not valid", pat, target)
		}
	}
	combos := map[string]bool{}
	for _, cb := range c.Combos {
		if cb.Name == "" || strings.Contains(cb.Name, "/") {
			return fmt.Errorf("config: combo name %q must be non-empty and contain no '/'", cb.Name)
		}
		if combos[cb.Name] {
			return fmt.Errorf("config: duplicate combo %q", cb.Name)
		}
		combos[cb.Name] = true
		if !validStrategy(cb.Strategy) {
			return fmt.Errorf("config: combo %q: unknown strategy %q", cb.Name, cb.Strategy)
		}
		if len(cb.Targets) == 0 {
			return fmt.Errorf("config: combo %q has no targets", cb.Name)
		}
		if cb.TrimTokens < 0 {
			return fmt.Errorf("config: combo %q: trim_tokens cannot be negative", cb.Name)
		}
		for _, t := range cb.Targets {
			if !provs[t.Provider] || t.Model == "" || t.Weight < 0 {
				return fmt.Errorf("config: combo %q: bad target %s", cb.Name, t)
			}
			if t.ReasoningEffort != "" && t.ReasoningEffort != "off" && t.ReasoningEffort != "low" && t.ReasoningEffort != "medium" && t.ReasoningEffort != "high" {
				return fmt.Errorf("config: combo %q: bad reasoning_effort %q on target %s", cb.Name, t.ReasoningEffort, t)
			}
		}
	}
	return nil
}

// IsLoopback reports whether the listen address only accepts local connections.
func (c *Config) IsLoopback() bool {
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
