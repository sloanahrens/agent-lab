package layers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
	"github.com/sloanahrens/agent-lab/internal/llm/stub"
)

func noSleep(context.Context, time.Duration) error { return nil }
func fullDelay(d time.Duration) time.Duration      { return d }

func flaky(failures int, err error) *stub.Stub {
	n := 0
	return &stub.Stub{Reply: func(llm.Request) (llm.Response, error) {
		n++
		if n <= failures {
			return llm.Response{}, err
		}
		return llm.Response{Text: "ok"}, nil
	}}
}

func TestRetriesTransientThenSucceeds(t *testing.T) {
	s := flaky(2, &llm.TransportError{Status: 429, Err: errors.New("slow down")})
	r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second, Sleep: noSleep, Jitter: fullDelay}
	resp, err := r.Complete(context.Background(), llm.Request{})
	if err != nil || resp.Text != "ok" || len(s.Calls()) != 3 {
		t.Fatalf("resp=%+v err=%v calls=%d", resp, err, len(s.Calls()))
	}
}

func TestGivesUpAfterMaxRetries(t *testing.T) {
	s := flaky(99, &llm.TransportError{Status: 503, Err: errors.New("down")})
	r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second, Sleep: noSleep, Jitter: fullDelay}
	if _, err := r.Complete(context.Background(), llm.Request{}); err == nil {
		t.Fatal("want error")
	}
	if got := len(s.Calls()); got != 4 {
		t.Fatalf("attempts = %d, want 4", got)
	}
}

func TestNeverRetriesRefusalsOr4xx(t *testing.T) {
	for _, e := range []error{
		llm.ErrCapExceeded, llm.ErrNotApproved, llm.ErrUnknownTag, llm.ErrUnknownModel, llm.ErrLedgerBusy,
		&llm.TransportError{Status: 400, Err: errors.New("bad")},
		&llm.TransportError{Status: 401, Err: errors.New("auth")},
	} {
		s := flaky(99, e)
		r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second, Sleep: noSleep, Jitter: fullDelay}
		r.Complete(context.Background(), llm.Request{})
		if got := len(s.Calls()); got != 1 {
			t.Errorf("%v: attempts = %d, want 1", e, got)
		}
	}
}

func TestBackoffDoublesAndCaps(t *testing.T) {
	var slept []time.Duration
	s := flaky(99, &llm.TransportError{Status: 500, Err: errors.New("x")})
	r := Retrying{Next: s, MaxRetries: 4, Base: 500 * time.Millisecond, MaxDelay: 1500 * time.Millisecond, CallTimeout: time.Second,
		Sleep: func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }, Jitter: fullDelay}
	r.Complete(context.Background(), llm.Request{})
	want := []time.Duration{500 * time.Millisecond, time.Second, 1500 * time.Millisecond, 1500 * time.Millisecond}
	for i, w := range want {
		if slept[i] != w {
			t.Fatalf("sleeps = %v, want %v", slept, want)
		}
	}
}

func TestPerCallTimeoutIsRetried(t *testing.T) {
	s := &hangsOnce{}
	r := Retrying{Next: s, MaxRetries: 2, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: 10 * time.Millisecond, Sleep: noSleep, Jitter: fullDelay}
	resp, err := r.Complete(context.Background(), llm.Request{})
	if err != nil || resp.Text != "ok" {
		t.Fatalf("resp=%+v err=%v", resp, err)
	}
}

// hangsOnce blocks its first call until the attempt context ends and surfaces
// that as a status-0 transport error, as the real base provider does. Later
// calls succeed.
type hangsOnce struct{ n int }

func (h *hangsOnce) Complete(ctx context.Context, _ llm.Request) (llm.Response, error) {
	h.n++
	if h.n == 1 {
		<-ctx.Done()
		return llm.Response{}, &llm.TransportError{Status: 0, Err: ctx.Err()}
	}
	return llm.Response{Text: "ok"}, nil
}

func TestParentCancellationStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := flaky(99, &llm.TransportError{Status: 503, Err: errors.New("x")})
	r := Retrying{Next: s, MaxRetries: 3, Base: time.Millisecond, MaxDelay: time.Second, CallTimeout: time.Second}
	if _, err := r.Complete(ctx, llm.Request{}); err == nil {
		t.Fatal("want error")
	}
	if len(s.Calls()) > 1 {
		t.Fatalf("cancelled parent must not keep retrying; calls = %d", len(s.Calls()))
	}
}
