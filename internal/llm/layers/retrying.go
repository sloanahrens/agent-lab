package layers

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/sloanahrens/agent-lab/internal/llm"
)

// Retrying retries only transient transport failures (see
// llm.TransportError.Retryable). Each attempt runs under its own CallTimeout;
// the parent context always wins. Refusals (cap, approval, tag, model,
// ledger) and 4xx are returned at once. Because Retrying is the outermost
// layer, every retry passes through the cap check again.
type Retrying struct {
	Next        llm.Provider
	MaxRetries  int
	Base        time.Duration
	MaxDelay    time.Duration
	CallTimeout time.Duration
	Sleep       func(context.Context, time.Duration) error // default: real sleep
	Jitter      func(time.Duration) time.Duration          // default: full jitter
}

func (r Retrying) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	sleep, jitter := r.Sleep, r.Jitter
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	if jitter == nil {
		jitter = func(d time.Duration) time.Duration { return time.Duration(rand.Int64N(int64(d) + 1)) }
	}
	delay := r.Base
	var last error
	for attempt := 0; attempt <= r.MaxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return llm.Response{}, err
		}
		actx, cancel := context.WithTimeout(ctx, r.CallTimeout)
		resp, err := r.Next.Complete(actx, req)
		cancel()
		if err == nil {
			return resp, nil
		}
		last = err
		var te *llm.TransportError
		if !errors.As(err, &te) || !te.Retryable() || ctx.Err() != nil {
			return llm.Response{}, err
		}
		if attempt == r.MaxRetries {
			break
		}
		if err := sleep(ctx, jitter(delay)); err != nil {
			return llm.Response{}, err
		}
		delay *= 2
		if delay > r.MaxDelay {
			delay = r.MaxDelay
		}
	}
	return llm.Response{}, last
}
