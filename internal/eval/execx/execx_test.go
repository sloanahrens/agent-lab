package execx

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOSEnvironment(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		drop            func([]string) []string
		parent, entries []string
		want            []string
	}{
		{
			name:    "nil Drop yields the parent then the entries",
			parent:  []string{"A=1", "B=2"},
			entries: []string{"C=3"},
			want:    []string{"A=1", "B=2", "C=3"},
		},
		{
			name:    "Drop filters the parent only",
			drop:    Scrub,
			parent:  []string{"GT_ROLE=polecat", "PATH=/bin"},
			entries: []string{"GT_ROLE=call"},
			want:    []string{"PATH=/bin", "GT_ROLE=call"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := (OS{Drop: tt.drop}).environment(tt.parent, tt.entries); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("environment() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOSCapturesOutputAndExit(t *testing.T) {
	out, err := OS{}.Run(context.Background(), "", nil, "sh", "-c", "echo hi; echo bad 1>&2; exit 3")
	if err != nil {
		t.Fatalf("a non-zero exit must not be an error: %v", err)
	}
	if out.Exit != 3 || strings.TrimSpace(string(out.Stdout)) != "hi" || strings.TrimSpace(string(out.Stderr)) != "bad" {
		t.Fatalf("got exit=%d stdout=%q stderr=%q", out.Exit, out.Stdout, out.Stderr)
	}
}

func TestOSEnvAndDir(t *testing.T) {
	dir := t.TempDir()
	out, err := OS{}.Run(context.Background(), dir, []string{"EXECX_T=ok"}, "sh", "-c", "echo $EXECX_T; pwd")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(out.Stdout), "ok\n") {
		t.Fatalf("env not applied: %q", out.Stdout)
	}
}

func TestOSContextEndIsAnError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := OS{}.Run(ctx, "", nil, "sleep", "5")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}
}

func TestOSMissingBinaryIsAnError(t *testing.T) {
	if _, err := (OS{}).Run(context.Background(), "", nil, "definitely-not-a-binary-xyz"); err == nil {
		t.Fatal("want an error for a binary that cannot start")
	}
}

func TestOSCommandHasWaitDelay(t *testing.T) {
	t.Parallel()
	if got := (OS{}).command(context.Background(), "", nil, "true").WaitDelay; got != 10*time.Second {
		t.Fatalf("WaitDelay = %v, want 10s", got)
	}
}

func TestOutcome(t *testing.T) {
	t.Parallel()
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	tests := []struct {
		name    string
		ctx     context.Context
		err     error
		wantErr bool
	}{
		{"finished", context.Background(), nil, false},
		{"pipe held by a child", context.Background(), exec.ErrWaitDelay, false},
		{"ended context", ended, exec.ErrWaitDelay, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := outcome(tt.ctx, "git", Output{Stdout: []byte("hi\n")}, tt.err)
			if (err != nil) != tt.wantErr || string(got.Stdout) != "hi\n" {
				t.Fatalf("outcome() = %q, %v; want error %v", got.Stdout, err, tt.wantErr)
			}
		})
	}
}

func TestFakeRecordsAndFailsWithoutHandler(t *testing.T) {
	var f Fake
	if _, err := f.Run(context.Background(), "d", []string{"A=1"}, "git", "status"); err == nil {
		t.Fatal("a Fake with no handler must fail")
	}
	f.Handler = func(c Call) (Output, error) { return Output{Stdout: []byte(c.Line())}, nil }
	out, err := f.Run(context.Background(), "d", nil, "git", "log", "-1")
	if err != nil || string(out.Stdout) != "git log -1" {
		t.Fatalf("got %q %v", out.Stdout, err)
	}
	if n := len(f.Calls()); n != 2 {
		t.Fatalf("want 2 recorded calls, got %d", n)
	}
}
