package layers

import (
	"context"
	"errors"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

func testCfg() config.Config {
	return config.Config{
		DefaultTier: "cheap",
		Tags:        []string{"eval", "om-judge"},
		Approved:    []string{"om-judge"},
		Tiers: map[string]config.Tier{
			"cheap":  {Provider: "deepseek", Model: "flash"},
			"strong": {Provider: "claude", Model: "sonnet", RequiresApproval: true},
		},
	}
}

func TestTieredUnknownTagFailsWithoutCalling(t *testing.T) {
	s := &stub.Stub{}
	_, err := Tiered{Next: s, Cfg: testCfg()}.Complete(context.Background(), llm.Request{Tag: "ghost"})
	if !errors.Is(err, llm.ErrUnknownTag) || len(s.Calls()) != 0 {
		t.Fatalf("err = %v, calls = %d", err, len(s.Calls()))
	}
}

func TestTieredStampsDefaultAndNamedTier(t *testing.T) {
	s := &stub.Stub{}
	tl := Tiered{Next: s, Cfg: testCfg()}
	tl.Complete(context.Background(), llm.Request{Tag: "eval"})
	tl.Complete(context.Background(), llm.Request{Tag: "eval", Tier: "strong", Model: "caller-set", NeedsApproval: false})
	c := s.Calls()
	if c[0].Model != "flash" || c[0].Provider != "deepseek" || c[0].NeedsApproval {
		t.Fatalf("default: %+v", c[0])
	}
	if c[1].Model != "sonnet" || !c[1].NeedsApproval {
		t.Fatalf("caller-set fields must be overwritten: %+v", c[1])
	}
}

func TestTieredUnknownTierFails(t *testing.T) {
	if _, err := (Tiered{Next: &stub.Stub{}, Cfg: testCfg()}).Complete(context.Background(), llm.Request{Tag: "eval", Tier: "zzz"}); err == nil {
		t.Fatal("want error")
	}
}

func TestApproved(t *testing.T) {
	s := &stub.Stub{}
	a := Approved{Next: s, Cfg: testCfg()}
	if _, err := a.Complete(context.Background(), llm.Request{Tag: "eval", NeedsApproval: true}); !errors.Is(err, llm.ErrNotApproved) {
		t.Fatalf("err = %v", err)
	}
	if _, err := a.Complete(context.Background(), llm.Request{Tag: "om-judge", NeedsApproval: true}); err != nil {
		t.Fatalf("approved tag must pass: %v", err)
	}
	if _, err := a.Complete(context.Background(), llm.Request{Tag: "eval", NeedsApproval: false}); err != nil {
		t.Fatalf("no approval needed must pass: %v", err)
	}
	if len(s.Calls()) != 2 {
		t.Fatalf("refused call must not reach next; calls = %d", len(s.Calls()))
	}
}
