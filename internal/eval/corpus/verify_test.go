package corpus

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
)

func TestVerifyPassAndExactCall(t *testing.T) {
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) { return execx.Output{}, nil }}
	o := VerifyOptions{Cmd: []string{"make", "gate-test"}, Home: "/h", GoCache: "/gc", GoModCache: "/gm", Timeout: time.Minute}
	if err := Verify(context.Background(), f, "/co", o); err != nil {
		t.Fatal(err)
	}
	c := f.Calls()[0]
	if c.Dir != "/co" || c.Name != "make" || !reflect.DeepEqual(c.Args, []string{"gate-test"}) {
		t.Fatalf("call %+v", c)
	}
	if want := []string{"HOME=/h", "GOCACHE=/gc", "GOMODCACHE=/gm"}; !reflect.DeepEqual(c.Env, want) {
		t.Fatalf("env %q, want %q", c.Env, want)
	}
}

func TestVerifyEnvOmitsEmptyCaches(t *testing.T) {
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) { return execx.Output{}, nil }}
	o := VerifyOptions{Cmd: []string{"make"}, Home: "/h", Timeout: time.Minute}
	if err := Verify(context.Background(), f, "/co", o); err != nil {
		t.Fatal(err)
	}
	if env := f.Calls()[0].Env; !reflect.DeepEqual(env, []string{"HOME=/h"}) {
		t.Fatalf("env %q", env)
	}
}

func TestVerifyFailureTailsStderr(t *testing.T) {
	stderr := strings.Repeat("x", 1000) + "THE-END"
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
		return execx.Output{Exit: 2, Stderr: []byte(stderr)}, nil
	}}
	o := VerifyOptions{Cmd: []string{"make"}, Home: "/secret-home", Timeout: time.Minute}
	err := Verify(context.Background(), f, "/co", o)
	if !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("err %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "THE-END") || strings.Contains(msg, strings.Repeat("x", 301)) {
		t.Fatalf("stderr tail wrong: %q", msg)
	}
	if strings.Contains(msg, "secret-home") {
		t.Fatalf("env leaked: %q", msg)
	}
}

func TestVerifyKilled(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		exit   int
		killed bool
	}{{137, true}, {-1, true}, {2, false}} {
		stderr := strings.Repeat("x", 1000) + "THE-END"
		f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
			return execx.Output{Exit: tc.exit, Stderr: []byte(stderr)}, nil
		}}
		o := VerifyOptions{Cmd: []string{"make"}, Home: "/h", Timeout: time.Minute}
		err := Verify(context.Background(), f, "/co", o)
		if got := errors.Is(err, ErrVerifyKilled); got != tc.killed {
			t.Fatalf("exit %d: killed=%v, err %v", tc.exit, got, err)
		}
		if got := errors.Is(err, ErrVerifyFailed); got == tc.killed {
			t.Fatalf("exit %d: failed=%v, err %v", tc.exit, got, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, fmt.Sprintf("exit %d", tc.exit)) || !strings.Contains(msg, "THE-END") || strings.Contains(msg, strings.Repeat("x", 301)) {
			t.Fatalf("exit %d: message %q", tc.exit, msg)
		}
	}
}

// hangsUntilDone is a command that never finishes on its own: it returns when
// the context Verify gave it ends, as the real OS exec does.
type hangsUntilDone struct{}

func (hangsUntilDone) Run(ctx context.Context, _ string, _ []string, _ string, _ ...string) (execx.Output, error) {
	<-ctx.Done()
	return execx.Output{Stderr: []byte("slow")}, ctx.Err()
}

func TestVerifyTimeout(t *testing.T) {
	o := VerifyOptions{Cmd: []string{"make"}, Home: "/h", Timeout: 5 * time.Millisecond}
	if err := Verify(context.Background(), hangsUntilDone{}, "/co", o); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("err %v", err)
	}
}

func TestVerifyCallerCancelIsNotAVerifyFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
		cancel()
		return execx.Output{}, context.Canceled
	}}
	err := Verify(ctx, f, "/co", VerifyOptions{Cmd: []string{"make"}, Home: "/h", Timeout: time.Minute})
	if err == nil || errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("err %v", err)
	}
}

func TestVerifyStartErrorIsPlain(t *testing.T) {
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) { return execx.Output{}, errors.New("no make") }}
	err := Verify(context.Background(), f, "/co", VerifyOptions{Cmd: []string{"make"}, Home: "/h", Timeout: time.Minute})
	if err == nil || errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("err %v", err)
	}
}

func TestVerifyInvalidOptions(t *testing.T) {
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) { return execx.Output{}, nil }}
	for name, o := range map[string]VerifyOptions{
		"no cmd":     {Home: "/h", Timeout: time.Second},
		"no home":    {Cmd: []string{"make"}, Timeout: time.Second},
		"no timeout": {Cmd: []string{"make"}, Home: "/h"},
	} {
		err := Verify(context.Background(), f, "/co", o)
		if err == nil || errors.Is(err, ErrVerifyFailed) {
			t.Errorf("%s: err %v", name, err)
		}
	}
	if len(f.Calls()) != 0 {
		t.Fatal("invalid options still ran a command")
	}
}
