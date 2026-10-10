//go:build live

package live

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/anthropic"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/stack"
)

func TestSmokeDeepSeekCompat(t *testing.T) {
	cfgPath := os.Getenv("AGENT_LAB_CONFIG")
	if cfgPath == "" {
		cfgPath = "../../../config/llm.json"
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	base, err := anthropic.New(cfg.Providers["deepseek"])
	if err != nil {
		t.Skipf("no key on this machine: %v", err) // never fails the gate; this runs on the host only
	}
	p := stack.New(cfg, map[string]llm.Provider{"deepseek": base})

	// Parameters we depend on: system prompt, max tokens, usage. Each is asserted, not assumed.
	resp, err := p.Complete(context.Background(), llm.Request{
		Tag: "eval", System: "Reply with exactly the word PONG and nothing else.",
		Messages: []llm.Message{{Role: "user", Text: "ping"}}, MaxTokens: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.ToUpper(resp.Text), "PONG") {
		t.Errorf("system prompt not honored: %q", resp.Text)
	}
	if resp.InTokens <= 0 || resp.OutTokens <= 0 {
		t.Errorf("usage missing: %+v", resp)
	}
	if resp.OutTokens > 16 {
		t.Errorf("max_tokens not honored: out=%d", resp.OutTokens)
	}
	if resp.CostUSD <= 0 {
		t.Errorf("cost not computed: %+v", resp)
	}
}
