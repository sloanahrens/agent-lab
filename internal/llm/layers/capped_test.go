package layers

import (
	"context"
	"errors"
	"testing"
	"time"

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
	if got := EstimateInputTokens(r); got != 3 { // 9 bytes / 3
		t.Fatalf("got %d", got)
	}
	if got := EstimateInputTokens(llm.Request{Messages: []llm.Message{{Text: "ab"}}}); got != 1 { // ceil(2/3)
		t.Fatalf("got %d", got)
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
