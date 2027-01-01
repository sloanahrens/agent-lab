// Package execx runs external commands behind an interface, so the eval
// harness never needs a real process, a real om or a real git in a unit test.
package execx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// Output is what a finished command produced. Exit is the process exit code;
// a non-zero exit is reported here, not as an error.
type Output struct {
	Stdout, Stderr []byte
	Exit           int
}

// Exec runs one command in dir. env entries are KEY=VALUE pairs added to the
// parent environment (they win over it). The returned error means the command
// could not be started or its context ended; a command that ran and exited
// non-zero returns a nil error and Output.Exit.
type Exec interface {
	Run(ctx context.Context, dir string, env []string, name string, args ...string) (Output, error)
}

// OS runs commands for real.
type OS struct {
	// Drop, when non-nil, filters the parent environment before the call's entries are added.
	Drop func([]string) []string
}

// environment assembles the child environment: the parent, filtered by Drop
// when one is set, followed by the call's entries, which are never filtered.
func (o OS) environment(parent, entries []string) []string {
	if o.Drop != nil {
		parent = o.Drop(parent)
	}
	out := make([]string, 0, len(parent)+len(entries))
	return append(append(out, parent...), entries...)
}

// waitDelay bounds how long Run waits for pipes a child still holds after the command ends.
const waitDelay = 10 * time.Second

// command builds the process without starting it.
func (o OS) command(ctx context.Context, dir string, env []string, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = o.environment(os.Environ(), env)
	cmd.WaitDelay = waitDelay
	return cmd
}

// Run implements Exec.
func (o OS) Run(ctx context.Context, dir string, env []string, name string, args ...string) (Output, error) {
	cmd := o.command(ctx, dir, env, name, args...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	return outcome(ctx, name, Output{Stdout: so.Bytes(), Stderr: se.Bytes()}, err)
}

// outcome maps a finished run to Run's result. An ended context is an error
// first; ErrWaitDelay is a success, as the command exited 0.
func outcome(ctx context.Context, name string, out Output, err error) (Output, error) {
	var ee *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil:
		return out, fmt.Errorf("execx: %s: %w", name, ctx.Err())
	case errors.Is(err, exec.ErrWaitDelay):
		return out, nil
	case errors.As(err, &ee):
		out.Exit = ee.ExitCode()
		return out, nil
	default:
		return out, fmt.Errorf("execx: %s: %w", name, err)
	}
}
