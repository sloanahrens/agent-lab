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

// ping is the smallest request with an observable answer: the model must echo
// PONG, so a reply whose text is missing or swallowed by a thinking block is a
// failure rather than a pass.
func ping(maxTokens int, disableThinking bool) llm.Request {
	return llm.Request{
		Tag: "eval", System: "Reply with exactly the word PONG and nothing else.",
		Messages: []llm.Message{{Role: "user", Text: "ping"}}, MaxTokens: maxTokens,
		DisableThinking: disableThinking,
	}
}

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

	// Thinking is on by default: the model's thinking block is billed as
	// output, so the budget must be large enough to leave room for the answer.
	t.Run("default thinking", func(t *testing.T) {
		resp, err := p.Complete(context.Background(), ping(1024, false))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.ToUpper(resp.Text), "PONG") {
			t.Errorf("system prompt not honored: %q", resp.Text)
		}
		if resp.InTokens <= 0 || resp.OutTokens <= 0 {
			t.Errorf("usage missing: %+v", resp)
		}
		if resp.CostUSD <= 0 {
			t.Errorf("cost not computed: %+v", resp)
		}
	})

	// Thinking off must free the whole budget for the answer: at 16 tokens a
	// thinking block would consume it all and no text would come back.
	t.Run("thinking disabled", func(t *testing.T) {
		resp, err := p.Complete(context.Background(), ping(16, true))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.ToUpper(resp.Text), "PONG") {
			t.Errorf("system prompt not honored: %q", resp.Text)
		}
		if resp.OutTokens > 16 {
			t.Errorf("max_tokens not honored: out=%d", resp.OutTokens)
		}
	})
}
