package stack

import (
	"context"
	"errors"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

func cfg() config.Config {
	return config.Config{
		CapUSD: 50, CallTimeoutSec: 5, MaxRetries: 1, LockWaitMs: 1000, OrphanAfterSec: 180,
		DefaultTier: "cheap", Tags: []string{"eval", "om-judge"}, Approved: []string{"om-judge"},
		Tiers: map[string]config.Tier{
			"cheap":  {Provider: "deepseek", Model: "flash"},
			"strong": {Provider: "claude", Model: "sonnet", RequiresApproval: true},
		},
		Providers: map[string]config.ProviderCfg{"deepseek": {}, "claude": {}},
		Prices:    map[string]llm.Price{"flash": {InPerM: 1, OutPerM: 2}, "sonnet": {InPerM: 3, OutPerM: 15}},
	}
}

func TestEndToEndLayers(t *testing.T) {
	t.Setenv("AGENT_LAB_STATE_DIR", t.TempDir())
	ds, cl := &stub.Stub{}, &stub.Stub{}
	p := New(cfg(), map[string]llm.Provider{"deepseek": ds, "claude": cl})
	ctx := context.Background()
	r := llm.Request{Tag: "eval", Messages: []llm.Message{{Role: "user", Text: "hi"}}, MaxTokens: 100}

	resp, err := p.Complete(ctx, r)
	if err != nil || resp.Model != "flash" || resp.CostUSD <= 0 || len(ds.Calls()) != 1 {
		t.Fatalf("default path: %+v %v", resp, err)
	}
	r.Tier = "strong"
	if _, err := p.Complete(ctx, r); !errors.Is(err, llm.ErrNotApproved) || len(cl.Calls()) != 0 {
		t.Fatalf("unapproved tag must be refused: %v", err)
	}
	r.Tag = "om-judge"
	if _, err := p.Complete(ctx, r); err != nil || len(cl.Calls()) != 1 {
		t.Fatalf("approved tag: %v", err)
	}
	r.Tag = "ghost"
	if _, err := p.Complete(ctx, r); !errors.Is(err, llm.ErrUnknownTag) {
		t.Fatalf("unknown tag: %v", err)
	}
}
