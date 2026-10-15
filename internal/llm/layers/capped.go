package layers

import (
	"context"
	"errors"
	"fmt"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/ledger"
)

// Capped enforces the monthly cap. Before the call it reserves the worst-case
// cost (estimated input tokens plus MaxTokens of output); after the call it
// settles the actual cost. A call that returns an error settles as unbilled,
// unless the error is a *llm.TransportError with Status 0: that is a timeout
// or a dropped connection, the request may have been billed upstream, so its
// reserve is left open and counts at worst case until the ledger reclaims it
// after its orphan age. A response whose cache tokens have no configured price
// is settled at the worst case and refused.
type Capped struct {
	Next   llm.Provider
	L      *ledger.Ledger
	CapUSD float64
	Prices map[string]llm.Price
}

// EstimateInputTokens is a hard upper bound on the input tokens a call will be
// billed for: every token is at least one byte, so the request's total UTF-8
// bytes bound its token count. The 256 covers the role markers and template
// overhead the provider adds, which a short or non-English prompt would
// otherwise push past a bytes/3 estimate. Input cost at this bound is
// negligible against the cap (10 KB of prompt is about $0.003), and output at
// MaxTokens still dominates, so erring this far high costs nothing.
func EstimateInputTokens(req llm.Request) int {
	n := len(req.System)
	for _, m := range req.Messages {
		n += len(m.Text)
	}
	return n + 256
}

func (c Capped) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if req.MaxTokens < 1 {
		// Nothing to reserve for a call that cannot ask for output; a
		// negative MaxTokens would even make the worst case negative and
		// lower the month total.
		return llm.Response{}, fmt.Errorf("%w: max_tokens %d", llm.ErrInvalidRequest, req.MaxTokens)
	}
	price, ok := c.Prices[req.Model]
	if !ok {
		return llm.Response{}, fmt.Errorf("%w: %q", llm.ErrUnknownModel, req.Model)
	}
	// Input is bounded at the highest rate any input token can bill at, so a
	// cache-write rate above the plain input rate cannot push the actual cost
	// past the reserve.
	worst := llm.Price{InPerM: price.MaxInPerM(), OutPerM: price.OutPerM}.Cost(EstimateInputTokens(req), req.MaxTokens)
	r, err := c.L.Reserve(req.Tag, req.Model, worst, c.CapUSD)
	if err != nil {
		return llm.Response{}, err
	}
	resp, callErr := c.Next.Complete(ctx, req)
	if callErr != nil {
		var te *llm.TransportError
		if errors.As(callErr, &te) && te.Status == 0 {
			// No response reached us, so we cannot know whether the provider
			// billed it. Leave the reserve open; it stays at worst case.
			return llm.Response{}, callErr
		}
		if serr := c.L.Settle(r, 0, 0, 0, true); serr != nil {
			return llm.Response{}, fmt.Errorf("%w (and settle failed: %v)", callErr, serr)
		}
		return llm.Response{}, callErr
	}
	cost, perr := price.CostOf(resp)
	if perr != nil {
		// The call was billed but cannot be priced. Settle it at the worst
		// case so it neither stays open to be reclaimed as an orphan nor
		// counts as free, and refuse the response.
		if serr := c.L.SettleCache(r, resp.InTokens, resp.OutTokens, resp.CacheWriteTokens, resp.CacheReadTokens, worst, false); serr != nil {
			return llm.Response{}, fmt.Errorf("%w (and settle failed: %v)", perr, serr)
		}
		return llm.Response{}, perr
	}
	resp.CostUSD = cost
	if resp.Model == "" {
		resp.Model = req.Model
	}
	if err := c.L.SettleCache(r, resp.InTokens, resp.OutTokens, resp.CacheWriteTokens, resp.CacheReadTokens, resp.CostUSD, false); err != nil {
		return llm.Response{}, fmt.Errorf("llm: call succeeded but settle failed (reserve stays at worst case): %w", err)
	}
	return resp, nil
}
