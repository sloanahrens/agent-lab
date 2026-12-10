package corpus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
)

// ErrVerifyFailed means a seeded checkout did not pass the verification
// command, so the mutant is not a usable defect.
var ErrVerifyFailed = errors.New("corpus: mutant failed verification")

// ErrVerifyKilled means the verification command was killed (exit 137, or -1
// when a signal ended it) before it could report a result. The mutant is not
// judged: Build stops on it, so the landing is not dropped as a rejected mutant.
var ErrVerifyKilled = errors.New("corpus: verification killed")

// VerifyOptions says how to check a mutated checkout. Home must be an empty
// throwaway directory the caller owns; GoCache and GoModCache are passed on
// only when non-empty.
type VerifyOptions struct {
	Cmd                       []string
	Home, GoCache, GoModCache string
	Timeout                   time.Duration
}

const stderrTail = 300

// Verify runs o.Cmd in checkout. A zero exit is nil; a non-zero exit or a
// timeout wraps ErrVerifyFailed with the tail of stderr, and an exit that a
// kill ended (137, or -1 for a signal) wraps ErrVerifyKilled instead.
func Verify(ctx context.Context, x execx.Exec, checkout string, o VerifyOptions) error {
	switch {
	case len(o.Cmd) == 0:
		return errors.New("corpus: verify: empty command")
	case o.Home == "":
		return errors.New("corpus: verify: Home is required")
	case o.Timeout <= 0:
		return errors.New("corpus: verify: Timeout must be positive")
	}
	env := []string{"HOME=" + o.Home}
	if o.GoCache != "" {
		env = append(env, "GOCACHE="+o.GoCache)
	}
	if o.GoModCache != "" {
		env = append(env, "GOMODCACHE="+o.GoModCache)
	}
	vctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	out, err := x.Run(vctx, checkout, env, o.Cmd[0], o.Cmd[1:]...)
	if err != nil {
		if ctx.Err() == nil && errors.Is(vctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("%w: timed out after %s: %s", ErrVerifyFailed, o.Timeout, tail(out.Stderr))
		}
		return fmt.Errorf("corpus: verify: %w", err)
	}
	if out.Exit == 137 || out.Exit == -1 {
		return fmt.Errorf("%w: exit %d: %s", ErrVerifyKilled, out.Exit, tail(out.Stderr))
	}
	if out.Exit != 0 {
		return fmt.Errorf("%w: exit %d: %s", ErrVerifyFailed, out.Exit, tail(out.Stderr))
	}
	return nil
}

func tail(b []byte) string {
	if len(b) > stderrTail {
		b = b[len(b)-stderrTail:]
	}
	return strings.TrimSpace(string(b))
}
