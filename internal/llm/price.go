package llm

import "fmt"

// Price is USD per million tokens. v1 stores one rate per model (the peak
// rate), which overestimates and so errs on the safe side. The cache rates are
// pointers so a model with no configured cache price (nil) is not mistaken for
// one that is free (zero).
type Price struct {
	InPerM         float64  `json:"in_per_m"`
	OutPerM        float64  `json:"out_per_m"`
	CacheWritePerM *float64 `json:"cache_write_per_m,omitempty"`
	CacheReadPerM  *float64 `json:"cache_read_per_m,omitempty"`
}

func (p Price) Cost(in, out int) float64 {
	return (float64(in)*p.InPerM + float64(out)*p.OutPerM) / 1e6
}

// MaxInPerM is the highest rate any input token can be billed at, which bounds
// the worst-case cost of a call whose input may be cached.
func (p Price) MaxInPerM() float64 {
	m := p.InPerM
	for _, r := range []*float64{p.CacheWritePerM, p.CacheReadPerM} {
		if r != nil && *r > m {
			m = *r
		}
	}
	return m
}

// CostOf prices a response's usage, cache tokens included. Cache tokens with
// no configured cache rate fail closed with ErrUnknownModel rather than being
// billed at zero.
func (p Price) CostOf(r Response) (float64, error) {
	cost := p.Cost(r.InTokens, r.OutTokens)
	if r.CacheWriteTokens > 0 {
		if p.CacheWritePerM == nil {
			return 0, fmt.Errorf("%w: %d cache-write tokens but no cache_write_per_m", ErrUnknownModel, r.CacheWriteTokens)
		}
		cost += float64(r.CacheWriteTokens) * *p.CacheWritePerM / 1e6
	}
	if r.CacheReadTokens > 0 {
		if p.CacheReadPerM == nil {
			return 0, fmt.Errorf("%w: %d cache-read tokens but no cache_read_per_m", ErrUnknownModel, r.CacheReadTokens)
		}
		cost += float64(r.CacheReadTokens) * *p.CacheReadPerM / 1e6
	}
	return cost, nil
}
