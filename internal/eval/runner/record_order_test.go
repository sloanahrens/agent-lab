package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
)

// A case's harness failure must be recorded before its checkout is cleaned
// up: cleanup is what frees the slot dispatch waits on, so a failure recorded
// after it lets dispatch start another case first.
func TestFailureIsRecordedBeforeCleanup(t *testing.T) {
	t.Parallel()
	f := newFake()
	f.failReview = "c00"
	r := &run{failed: make(chan struct{})}
	o := f.opts(t, 1)
	materialize := o.Materialize
	o.Materialize = func(ctx context.Context, c corpus.Case) (string, func() error, error) {
		dir, cleanup, err := materialize(ctx, c)
		if err != nil {
			return dir, cleanup, err
		}
		return dir, func() error {
			select {
			case <-r.failed:
			default:
				t.Errorf("cleanup ran before the harness failure was recorded")
			}
			return cleanup()
		}, nil
	}
	r.o = o
	r.doCase(context.Background(), o.Manifest.Cases[0])
	if r.err == nil || !strings.Contains(r.err.Error(), "c00") {
		t.Fatalf("err %v", r.err)
	}
}
