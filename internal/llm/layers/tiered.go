// Package layers holds the Provider decorators that enforce tag, tier,
// approval and cap before a call reaches a base provider. See docs/design.md.
package layers

import (
	"context"
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
)

// Tiered rejects unregistered tags, stamps the provider, model and approval
// requirement of the requested tier (default when empty), and fills a zero
// MaxTokens from the config's default. Anything a caller put in the stamped
// fields is overwritten; a negative MaxTokens is left alone for the cap layer
// to reject.
type Tiered struct {
	Next llm.Provider
	Cfg  config.Config
}

func (t Tiered) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if !t.Cfg.TagKnown(req.Tag) {
		return llm.Response{}, fmt.Errorf("%w: %q", llm.ErrUnknownTag, req.Tag)
	}
	tier, err := t.Cfg.Tier(req.Tier)
	if err != nil {
		return llm.Response{}, err
	}
	req.Provider, req.Model, req.NeedsApproval = tier.Provider, tier.Model, tier.RequiresApproval
	if req.MaxTokens == 0 {
		req.MaxTokens = t.Cfg.DefaultMaxTokens
	}
	return t.Next.Complete(ctx, req)
}
