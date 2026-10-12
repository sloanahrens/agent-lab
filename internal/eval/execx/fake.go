package execx

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Call is one recorded invocation of a Fake.
type Call struct {
	Dir  string
	Env  []string
	Name string
	Args []string
}

// Line is the command as one string, for matching in a Handler.
func (c Call) Line() string { return strings.Join(append([]string{c.Name}, c.Args...), " ") }

// Fake is an Exec for tests: every call is recorded and answered by Handler.
// A Fake with no Handler fails every call, so a test cannot run a process by
// accident.
type Fake struct {
	Handler func(Call) (Output, error)

	mu    sync.Mutex
	calls []Call
}

// Run implements Exec.
func (f *Fake) Run(_ context.Context, dir string, env []string, name string, args ...string) (Output, error) {
	c := Call{Dir: dir, Env: append([]string(nil), env...), Name: name, Args: append([]string(nil), args...)}
	f.mu.Lock()
	f.calls = append(f.calls, c)
	f.mu.Unlock()
	if f.Handler == nil {
		return Output{}, errors.New("execx.Fake: no handler for " + c.Line())
	}
	return f.Handler(c)
}

// Calls returns the recorded invocations in order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Call(nil), f.calls...)
}
