package layers

import (
	"context"
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/config"
)

// Approved blocks tiers that require approval unless the request's tag (the
// role) is on the config's approved list.
type Approved struct {
	Next llm.Provider
	Cfg  config.Config
}

func (a Approved) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if req.NeedsApproval && !a.Cfg.TagApproved(req.Tag) {
		return llm.Response{}, fmt.Errorf("%w: tag %q on model %q", llm.ErrNotApproved, req.Tag, req.Model)
	}
	return a.Next.Complete(ctx, req)
}
