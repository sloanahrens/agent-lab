package layers

import (
	"context"
	"errors"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/ledger"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

var prices = map[string]llm.Price{"flash": {InPerM: 1, OutPerM: 2}}

func req() llm.Request {
	return llm.Request{Tag: "eval", Model: "flash", Messages: []llm.Message{{Role: "user", Text: "hello"}}, MaxTokens: 1000}
}

func TestEstimateInputTokensOverestimates(t *testing.T) {
	r := llm.Request{System: "abcdef", Messages: []llm.Message{{Role: "user", Text: "abc"}}}
	if got := EstimateInputTokens(r); got != 265 { // 6 + 3 bytes + 256
		t.Fatalf("got %d", got)
	}
	if got := EstimateInputTokens(llm.Request{Messages: []llm.Message{{Text: "ab"}}}); got != 258 { // 2 bytes + 256
		t.Fatalf("got %d", got)
	}
}

func TestEstimateInputTokensHardUpperBound(t *testing.T) {
	tests := []struct {
		name string
		req  llm.Request
		want int
	}{
		{"empty request", llm.Request{}, 256},
		{"3 bytes of text", llm.Request{Messages: []llm.Message{{Role: "user", Text: "abc"}}}, 259},
		{"system and message bytes are summed",
			llm.Request{System: "ab", Messages: []llm.Message{{Role: "user", Text: "cde"}, {Role: "assistant", Text: "f"}}}, 262},
		{"multi-byte UTF-8 counts bytes, not runes",
			llm.Request{System: "héllo", Messages: []llm.Message{{Role: "user", Text: "日本"}}}, 268},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := EstimateInputTokens(tc.req); got != tc.want {
				t.Fatalf("EstimateInputTokens = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestEstimateInputTokensCountsBytesNotRunes(t *testing.T) {
	const text = "日本語はバイト" // 7 runes, 21 bytes
	got := EstimateInputTokens(llm.Request{Messages: []llm.Message{{Role: "user", Text: text}}})
	if want := len(text) + 256; got != want {
		t.Fatalf("EstimateInputTokens = %d, want %d (bytes + 256)", got, want)
	}
	if runes := utf8.RuneCountInString(text); got <= runes+256 {
		t.Fatalf("EstimateInputTokens = %d does not exceed the rune-count bound %d", got, runes+256)
	}
}

func TestCappedSettlesActualCostAndSetsResponseCost(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{Reply: func(r llm.Request) (llm.Response, error) {
		return llm.Response{Text: "ok", InTokens: 1_000_000, OutTokens: 500_000, Model: r.Model}, nil
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices}
	resp, err := c.Complete(context.Background(), req())
	if err != nil {
		t.Fatal(err)
	}
	if resp.CostUSD != 2.0 { // 1M*1 + 0.5M*2 per million
		t.Fatalf("cost = %v", resp.CostUSD)
	}
	tot, _ := l.MonthTotal(time.Now())
	if tot.USD != 2.0 || tot.Open != 0 {
		t.Fatalf("ledger = %+v", tot)
	}
}

func TestCappedSettleAboveReserveRecordsActualCost(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	var reserved ledger.Total
	s := &stub.Stub{Reply: func(r llm.Request) (llm.Response, error) {
		// Reserve runs before the call, so the worst-case amount is on the
		// ledger by the time the provider is reached.
		tot, err := l.MonthTotal(time.Now())
		if err != nil {
			t.Fatalf("MonthTotal during the call: %v", err)
		}
		reserved = tot
		// A provider whose real input count runs past the estimate: the
		// ledger must record the actual cost, not the reserve.
		return llm.Response{Text: "ok", InTokens: 1_000_000, Model: r.Model}, nil
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices}
	resp, err := c.Complete(context.Background(), req())
	if err != nil {
		t.Fatal(err)
	}
	if reserved.Open != 1 || reserved.USD <= 0 {
		t.Fatalf("want one open reserve during the call, got %+v", reserved)
	}
	if resp.CostUSD <= reserved.USD {
		t.Fatalf("test needs a settle above the reserve: reserve %v, actual %v", reserved.USD, resp.CostUSD)
	}
	tot, err := l.MonthTotal(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if tot.USD != resp.CostUSD || tot.Open != 0 || tot.Settled != 1 {
		t.Fatalf("MonthTotal = %+v, want the actual cost %v settled", tot, resp.CostUSD)
	}
}

func TestCappedRefusesWithoutCallingNext(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{}
	c := Capped{Next: s, L: l, CapUSD: 0.0001, Prices: prices} // worst case ~ $0.002
	if _, err := c.Complete(context.Background(), req()); !errors.Is(err, llm.ErrCapExceeded) {
		t.Fatalf("err = %v", err)
	}
	if len(s.Calls()) != 0 {
		t.Fatal("cap refusal must not call the provider")
	}
}

func TestCappedUnknownModelFails(t *testing.T) {
	c := Capped{Next: &stub.Stub{}, L: ledger.Open(t.TempDir(), time.Second), CapUSD: 50, Prices: prices}
	r := req()
	r.Model = "mystery"
	if _, err := c.Complete(context.Background(), r); !errors.Is(err, llm.ErrUnknownModel) {
		t.Fatalf("err = %v", err)
	}
}

func TestCappedFailedCallSettlesUnbilledAndReleasesReserve(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		return llm.Response{}, &llm.TransportError{Status: 503, Err: errors.New("down")}
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices}
	if _, err := c.Complete(context.Background(), req()); err == nil {
		t.Fatal("want error")
	}
	tot, _ := l.MonthTotal(time.Now())
	if tot.USD != 0 || tot.Open != 0 || tot.Settled != 1 {
		t.Fatalf("ledger = %+v", tot)
	}
}

func TestCappedTimeoutKeepsReserveOpenAtWorstCase(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		return llm.Response{}, &llm.TransportError{Status: 0, Err: errors.New("timeout")}
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices}
	if _, err := c.Complete(context.Background(), req()); err == nil {
		t.Fatal("want error")
	}
	tot, _ := l.MonthTotal(time.Now())
	if tot.Open != 1 || tot.USD <= 0 {
		t.Fatalf("ledger = %+v", tot)
	}
}

func TestCappedRejectsMaxTokensBelowOne(t *testing.T) {
	for _, n := range []int{0, -1} {
		l := ledger.Open(t.TempDir(), time.Second)
		s := &stub.Stub{}
		c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices}
		r := req()
		r.MaxTokens = n
		if _, err := c.Complete(context.Background(), r); !errors.Is(err, llm.ErrInvalidRequest) {
			t.Fatalf("MaxTokens %d: err = %v, want ErrInvalidRequest", n, err)
		}
		if len(s.Calls()) != 0 {
			t.Fatalf("MaxTokens %d: provider was called", n)
		}
		tot, err := l.MonthTotal(time.Now())
		if err != nil || tot != (ledger.Total{}) {
			t.Fatalf("MaxTokens %d: ledger = %+v, %v", n, tot, err)
		}
	}
}

func fp(v float64) *float64 { return &v }

var cachePrices = map[string]llm.Price{"flash": {InPerM: 1, OutPerM: 2, CacheWritePerM: fp(1.25), CacheReadPerM: fp(0.1)}}

func TestCappedSettlesCacheTokensAtCacheRates(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{Reply: func(r llm.Request) (llm.Response, error) {
		return llm.Response{Text: "ok", InTokens: 1_000_000, OutTokens: 500_000, CacheWriteTokens: 2_000_000, CacheReadTokens: 10_000_000, Model: r.Model}, nil
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: cachePrices}
	resp, err := c.Complete(context.Background(), req())
	if err != nil {
		t.Fatal(err)
	}
	if want := 1.0 + 1.0 + 2.5 + 1.0; resp.CostUSD < want-1e-9 || resp.CostUSD > want+1e-9 {
		t.Fatalf("cost = %v, want %v (in + out + cache write + cache read)", resp.CostUSD, want)
	}
	tot, _ := l.MonthTotal(time.Now())
	if tot.USD != resp.CostUSD || tot.Open != 0 || tot.Settled != 1 {
		t.Fatalf("ledger = %+v, want the cache-inclusive cost settled", tot)
	}
}

func TestCappedUnpriceableCacheTokensFailClosedAtWorstCase(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	s := &stub.Stub{Reply: func(r llm.Request) (llm.Response, error) {
		return llm.Response{Text: "ok", InTokens: 10, OutTokens: 5, CacheReadTokens: 1000, Model: r.Model}, nil
	}}
	c := Capped{Next: s, L: l, CapUSD: 50, Prices: prices} // prices has no cache rates
	resp, err := c.Complete(context.Background(), req())
	if !errors.Is(err, llm.ErrUnknownModel) {
		t.Fatalf("err = %v, want ErrUnknownModel", err)
	}
	if resp.Text != "" {
		t.Fatalf("an unpriceable response must not be returned: %+v", resp)
	}
	tot, _ := l.MonthTotal(time.Now())
	if tot.Open != 0 || tot.Settled != 1 || tot.USD <= 0 {
		t.Fatalf("ledger = %+v, want the call settled at its worst case, not free and not left open", tot)
	}
}

func TestCappedWorstCaseCoversACacheWriteRateAboveInput(t *testing.T) {
	l := ledger.Open(t.TempDir(), time.Second)
	// Cap sits between the worst case at the plain input rate and at the cache
	// write rate; a reserve priced only at InPerM would wrongly pass.
	p := map[string]llm.Price{"flash": {InPerM: 1, OutPerM: 0, CacheWritePerM: fp(1000)}}
	c := Capped{Next: &stub.Stub{}, L: l, CapUSD: 0.01, Prices: p}
	if _, err := c.Complete(context.Background(), req()); !errors.Is(err, llm.ErrCapExceeded) {
		t.Fatalf("err = %v, want ErrCapExceeded", err)
	}
}
