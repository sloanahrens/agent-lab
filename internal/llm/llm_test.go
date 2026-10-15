package llm

import (
	"context"
	"errors"
	"testing"
)

func TestPriceCost(t *testing.T) {
	p := Price{InPerM: 0.60, OutPerM: 1.20}
	got := p.Cost(1_000_000, 500_000)
	if got < 1.1999 || got > 1.2001 {
		t.Fatalf("cost = %v, want 1.2", got)
	}
}

func TestTransportErrorRetryable(t *testing.T) {
	for status, want := range map[int]bool{0: true, 429: true, 500: true, 503: true, 400: false, 401: false, 404: false} {
		if got := (&TransportError{Status: status, Err: errors.New("x")}).Retryable(); got != want {
			t.Errorf("status %d: Retryable = %v, want %v", status, got, want)
		}
	}
}

func TestTruncated(t *testing.T) {
	if !(Response{StopReason: "max_tokens"}).Truncated() {
		t.Error("max_tokens must read as truncated")
	}
	// A missing stop reason (a fake, or a provider that did not report one) is
	// not truncation: only the API's own max_tokens is.
	for _, s := range []string{"end_turn", "", "stop_sequence", "tool_use"} {
		if (Response{StopReason: s}).Truncated() {
			t.Errorf("%q must not read as truncated", s)
		}
	}
}

type fixed struct{ text string }

func (f fixed) Complete(context.Context, Request) (Response, error) {
	return Response{Text: f.text}, nil
}

func TestRegistryDispatch(t *testing.T) {
	r := NewRegistry()
	r.Register("a", fixed{"from-a"})
	resp, err := r.Complete(context.Background(), Request{Provider: "a"})
	if err != nil || resp.Text != "from-a" {
		t.Fatalf("got %q, %v", resp.Text, err)
	}
	if _, err := r.Complete(context.Background(), Request{Provider: "nope"}); err == nil {
		t.Fatal("unknown provider must fail")
	}
}

func fp(v float64) *float64 { return &v }

func TestPriceCostOfCountsCacheTokens(t *testing.T) {
	p := Price{InPerM: 3, OutPerM: 15, CacheWritePerM: fp(3.75), CacheReadPerM: fp(0.30)}
	got, err := p.CostOf(Response{InTokens: 1_000_000, OutTokens: 1_000_000, CacheWriteTokens: 2_000_000, CacheReadTokens: 10_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if want := 3.0 + 15.0 + 7.5 + 3.0; got < want-1e-9 || got > want+1e-9 {
		t.Fatalf("cost = %v, want %v", got, want)
	}
}

func TestPriceCostOfFailsClosedWithoutCacheRate(t *testing.T) {
	tests := []struct {
		name string
		p    Price
		r    Response
	}{
		{"cache write, no write rate", Price{InPerM: 1, OutPerM: 2, CacheReadPerM: fp(0.1)}, Response{CacheWriteTokens: 1}},
		{"cache read, no read rate", Price{InPerM: 1, OutPerM: 2, CacheWritePerM: fp(1.25)}, Response{CacheReadTokens: 1}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.p.CostOf(tc.r); !errors.Is(err, ErrUnknownModel) {
				t.Fatalf("err = %v, want ErrUnknownModel", err)
			}
		})
	}
}

func TestPriceCostOfZeroCacheRateIsFreeNotMissing(t *testing.T) {
	p := Price{InPerM: 1, OutPerM: 2, CacheReadPerM: fp(0)}
	got, err := p.CostOf(Response{CacheReadTokens: 5_000_000})
	if err != nil || got != 0 {
		t.Fatalf("cost = %v, err = %v, want a free cache read", got, err)
	}
}

func TestPriceCostOfWithoutCacheTokensNeedsNoCacheRate(t *testing.T) {
	p := Price{InPerM: 1, OutPerM: 2}
	got, err := p.CostOf(Response{InTokens: 1_000_000, OutTokens: 500_000})
	if err != nil || got != 2 {
		t.Fatalf("cost = %v, err = %v, want 2", got, err)
	}
}

func TestPriceMaxInPerM(t *testing.T) {
	if got := (Price{InPerM: 3}).MaxInPerM(); got != 3 {
		t.Errorf("no cache rates: %v", got)
	}
	if got := (Price{InPerM: 3, CacheWritePerM: fp(3.75), CacheReadPerM: fp(0.3)}).MaxInPerM(); got != 3.75 {
		t.Errorf("write rate above input: %v", got)
	}
}
