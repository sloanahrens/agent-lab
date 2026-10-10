// Package layers holds the Provider decorators that enforce tag, tier,
// approval and cap before a call reaches a base provider. See docs/design.md.
package layers

import (
	"context"
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
)

// Tiered rejects unregistered tags and stamps the provider, model and
// approval requirement of the requested tier (default when empty). Anything
// a caller put in those fields is overwritten.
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
	return t.Next.Complete(ctx, req)
}
