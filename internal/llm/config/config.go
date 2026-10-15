// Package config loads the agent-lab provider wrapper's JSON config and reads
// the API key. It is one of only two packages allowed to touch a secret; the
// value it returns never appears in an error string or a log line.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

// Tier maps a capability tier name to a provider config name and model.
// RequiresApproval marks a tier whose use must be on the approved tag list.
type Tier struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	RequiresApproval bool   `json:"requires_approval"`
}

// ProviderCfg is where a provider's API base URL and key live.
type ProviderCfg struct {
	BaseURL string `json:"base_url"`
	KeyFile string `json:"key_file"`
	KeyVar  string `json:"key_var"`
}

// Config is the strict-decoded contents of config/llm.json.
type Config struct {
	CapUSD         float64                `json:"cap_usd"`
	CallTimeoutSec int                    `json:"call_timeout_sec"`
	MaxRetries     int                    `json:"max_retries"`
	LockWaitMs     int                    `json:"lock_wait_ms"`
	OrphanAfterSec int                    `json:"orphan_after_sec"`
	DefaultTier    string                 `json:"default_tier"`
	Tags           []string               `json:"tags"`
	Approved       []string               `json:"approved"`
	Tiers          map[string]Tier        `json:"tiers"`
	Providers      map[string]ProviderCfg `json:"providers"`
	Prices         map[string]llm.Price   `json:"prices"`
	PricedAt       string                 `json:"priced_at"`

	// DefaultMaxTokens is the output budget a request gets when it asks for
	// none. Thinking is on by default, so this must cover thinking plus the
	// answer; a request that sets MaxTokens keeps its own value.
	DefaultMaxTokens int `json:"default_max_tokens"`
}

// Load strictly decodes and validates a config file.
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return c, nil
}

// Validate rejects a config that could not be enforced: a cap or price that is
// negative or non-finite, a non-positive cap, timeout or default_max_tokens, a
// default tier that does not exist, duplicate or empty tags, an approved entry
// that is not a tag, a tier on an unknown provider, or a tier whose model has
// no price. Every one of these fails closed rather than silently degrading.
func (c Config) Validate() error {
	if math.IsNaN(c.CapUSD) || math.IsInf(c.CapUSD, 0) || c.CapUSD <= 0 {
		return fmt.Errorf("cap_usd must be finite and > 0, got %v", c.CapUSD)
	}
	if c.CallTimeoutSec <= 0 || c.LockWaitMs <= 0 || c.OrphanAfterSec <= 0 || c.MaxRetries < 0 {
		return fmt.Errorf("call_timeout_sec, lock_wait_ms, orphan_after_sec must be > 0 and max_retries >= 0")
	}
	if c.DefaultMaxTokens <= 0 {
		return fmt.Errorf("default_max_tokens must be > 0, got %d", c.DefaultMaxTokens)
	}
	if _, ok := c.Tiers[c.DefaultTier]; !ok {
		return fmt.Errorf("default_tier %q is not a tier", c.DefaultTier)
	}
	seen := map[string]bool{}
	for _, t := range c.Tags {
		if t == "" || seen[t] {
			return fmt.Errorf("tags must be non-empty and unique (%q)", t)
		}
		seen[t] = true
	}
	for _, a := range c.Approved {
		if !seen[a] {
			return fmt.Errorf("approved tag %q is not a registered tag", a)
		}
	}
	for model, p := range c.Prices {
		if math.IsNaN(p.InPerM) || math.IsInf(p.InPerM, 0) || p.InPerM < 0 ||
			math.IsNaN(p.OutPerM) || math.IsInf(p.OutPerM, 0) || p.OutPerM < 0 {
			return fmt.Errorf("price for %q must be finite and >= 0, got in_per_m %v out_per_m %v", model, p.InPerM, p.OutPerM)
		}
		for _, r := range []*float64{p.CacheWritePerM, p.CacheReadPerM} {
			if r != nil && (math.IsNaN(*r) || math.IsInf(*r, 0) || *r < 0) {
				return fmt.Errorf("cache price for %q must be finite and >= 0, got %v", model, *r)
			}
		}
	}
	for name, t := range c.Tiers {
		if _, ok := c.Providers[t.Provider]; !ok {
			return fmt.Errorf("tier %q: unknown provider %q", name, t.Provider)
		}
		if _, ok := c.Prices[t.Model]; !ok {
			return fmt.Errorf("tier %q: model %q has no price", name, t.Model)
		}
	}
	return nil
}

// StateDir is $AGENT_LAB_STATE_DIR or ~/.local/state/agent-lab.
func (c Config) StateDir() string {
	if d := os.Getenv("AGENT_LAB_STATE_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "agent-lab")
}

// Tier returns the named tier; the empty name means the default tier.
func (c Config) Tier(name string) (Tier, error) {
	if name == "" {
		name = c.DefaultTier
	}
	t, ok := c.Tiers[name]
	if !ok {
		return Tier{}, fmt.Errorf("unknown tier %q", name)
	}
	return t, nil
}

// TagKnown reports whether tag is a registered capability tag.
func (c Config) TagKnown(tag string) bool {
	for _, t := range c.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

// TagApproved reports whether tag may use a tier that requires approval.
func (c Config) TagApproved(tag string) bool {
	for _, t := range c.Approved {
		if t == tag {
			return true
		}
	}
	return false
}
