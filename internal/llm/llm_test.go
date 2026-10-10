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
