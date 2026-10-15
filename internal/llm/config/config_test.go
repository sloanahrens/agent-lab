package config

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

const good = `{
 "cap_usd": 50, "call_timeout_sec": 120, "max_retries": 3,
 "lock_wait_ms": 3000, "orphan_after_sec": 180,
 "default_max_tokens": 2048,
 "default_tier": "cheap",
 "tags": ["om-judge", "eval"],
 "approved": ["om-judge"],
 "tiers": {
  "cheap":    {"provider": "deepseek", "model": "deepseek-v4-flash"},
  "standard": {"provider": "claude", "model": "claude-sonnet-5-5"},
  "judge":    {"provider": "deepseek", "model": "deepseek-v4-pro", "requires_approval": true}
 },
 "providers": {
  "deepseek": {"base_url": "https://api.deepseek.com/anthropic", "key_file": "~/.config/gt/deepseek.env", "key_var": "DEEPSEEK_API_KEY"},
  "claude": {"base_url": "", "key_file": "", "key_var": ""}
 },
 "prices": {
  "deepseek-v4-flash": {"in_per_m": 0.30, "out_per_m": 1.20},
  "deepseek-v4-pro": {"in_per_m": 1.32, "out_per_m": 3.96},
  "claude-sonnet-5-5": {"in_per_m": 3.0, "out_per_m": 15.0}
 },
 "priced_at": "2026-10-10"
}`

func write(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "llm.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadGood(t *testing.T) {
	c, err := Load(write(t, good))
	if err != nil {
		t.Fatal(err)
	}
	if c.CapUSD != 50 || !c.TagKnown("eval") || c.TagKnown("nope") || !c.TagApproved("om-judge") || c.TagApproved("eval") {
		t.Fatalf("bad config: %+v", c)
	}
	tier, err := c.Tier("")
	if err != nil || tier.Model != "deepseek-v4-flash" {
		t.Fatalf("default tier = %+v, %v", tier, err)
	}
	if _, err := c.Tier("bogus"); err == nil {
		t.Fatal("unknown tier must fail")
	}
}

func TestLoadRejects(t *testing.T) {
	cases := map[string]string{
		"unknown field":      strings.Replace(good, `"cap_usd": 50,`, `"cap_usd": 50, "surprise": 1,`, 1),
		"zero cap":           strings.Replace(good, `"cap_usd": 50`, `"cap_usd": 0`, 1),
		"no price for model": strings.Replace(good, `"deepseek-v4-pro": {"in_per_m": 1.32, "out_per_m": 3.96},`, ``, 1),
		"approved not a tag": strings.Replace(good, `"approved": ["om-judge"]`, `"approved": ["ghost"]`, 1),
		"default tier gone":  strings.Replace(good, `"default_tier": "cheap"`, `"default_tier": "zzz"`, 1),
		"tier bad provider":  strings.Replace(good, `"provider": "claude"`, `"provider": "ghost"`, 1),
		// default_max_tokens is required: strict decode leaves a missing
		// field at zero, and zero must not validate.
		"missing default max tokens":  strings.Replace(good, `"default_max_tokens": 2048,`, ``, 1),
		"zero default max tokens":     strings.Replace(good, `"default_max_tokens": 2048`, `"default_max_tokens": 0`, 1),
		"negative default max tokens": strings.Replace(good, `"default_max_tokens": 2048`, `"default_max_tokens": -1`, 1),
	}
	for name, s := range cases {
		if _, err := Load(write(t, s)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestStateDirEnvOverride(t *testing.T) {
	t.Setenv("AGENT_LAB_STATE_DIR", "/x/y")
	if got := (Config{}).StateDir(); got != "/x/y" {
		t.Fatalf("got %q", got)
	}
}

// TestRepoConfigLoads is the acceptance check for the shipped config file: it
// must strict-decode and validate as-is.
func TestRepoConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "..", "config", "llm.json"))
	if err != nil {
		t.Fatal(err)
	}
	if c.DefaultTier != "cheap" {
		t.Fatalf("default tier = %q, want cheap", c.DefaultTier)
	}
	if c.DefaultMaxTokens != 2048 {
		t.Fatalf("default_max_tokens = %d, want 2048", c.DefaultMaxTokens)
	}
	// The 10-10 model policy: flash and Sonnet are the two ordinary models,
	// anything above them needs approval, and the strong tier is gone.
	if len(c.Tiers) != 3 {
		t.Fatalf("tiers = %v, want exactly cheap, standard, judge", c.Tiers)
	}
	standard, err := c.Tier("standard")
	if err != nil || standard.Provider != "claude" || standard.Model != "claude-sonnet-5-5" || standard.RequiresApproval {
		t.Fatalf("standard tier = %+v, %v", standard, err)
	}
	judge, err := c.Tier("judge")
	if err != nil || judge.Provider != "deepseek" || judge.Model != "deepseek-v4-pro" || !judge.RequiresApproval {
		t.Fatalf("judge tier = %+v, %v", judge, err)
	}
	if len(c.Approved) != 0 {
		t.Fatalf("approved = %v, want empty", c.Approved)
	}
	for _, tag := range []string{"eval", "om-judge", "debate", "router", "memory"} {
		if !c.TagKnown(tag) {
			t.Errorf("tag %q not registered", tag)
		}
	}
}

func TestValidateRejectsBadNumbers(t *testing.T) {
	load := func(t *testing.T) Config {
		c, err := Load(write(t, good))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	cases := map[string]func(*Config){
		"negative cap":                func(c *Config) { c.CapUSD = -1 },
		"NaN cap":                     func(c *Config) { c.CapUSD = math.NaN() },
		"infinite cap":                func(c *Config) { c.CapUSD = math.Inf(1) },
		"zero default max tokens":     func(c *Config) { c.DefaultMaxTokens = 0 },
		"negative default max tokens": func(c *Config) { c.DefaultMaxTokens = -1 },
		"negative in price": func(c *Config) {
			c.Prices["deepseek-v4-flash"] = llm.Price{InPerM: -0.30, OutPerM: 1.20}
		},
		"negative out price": func(c *Config) {
			c.Prices["deepseek-v4-pro"] = llm.Price{InPerM: 1.32, OutPerM: -3.96}
		},
		"NaN out price": func(c *Config) {
			c.Prices["claude-sonnet-5-5"] = llm.Price{InPerM: 3.0, OutPerM: math.NaN()}
		},
		"infinite in price": func(c *Config) {
			c.Prices["deepseek-v4-flash"] = llm.Price{InPerM: math.Inf(1), OutPerM: 1.20}
		},
	}
	for name, mutate := range cases {
		c := load(t)
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestValidateAllowsZeroPrice(t *testing.T) {
	c, err := Load(write(t, good))
	if err != nil {
		t.Fatal(err)
	}
	c.Prices["deepseek-v4-flash"] = llm.Price{}
	if err := c.Validate(); err != nil {
		t.Fatalf("a zero price is finite and >= 0, so it must validate: %v", err)
	}
}

func TestValidateRejectsBadCachePrice(t *testing.T) {
	for name, bad := range map[string]float64{"negative": -1, "NaN": math.NaN(), "infinite": math.Inf(1)} {
		c, err := Load(write(t, good))
		if err != nil {
			t.Fatal(err)
		}
		c.Prices["deepseek-v4-flash"] = llm.Price{InPerM: 0.30, OutPerM: 1.20, CacheReadPerM: &bad}
		if err := c.Validate(); err == nil {
			t.Errorf("%s cache read price: want error", name)
		}
		c.Prices["deepseek-v4-flash"] = llm.Price{InPerM: 0.30, OutPerM: 1.20, CacheWritePerM: &bad}
		if err := c.Validate(); err == nil {
			t.Errorf("%s cache write price: want error", name)
		}
	}
}
