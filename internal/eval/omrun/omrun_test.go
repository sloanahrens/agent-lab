package omrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var testCase = corpus.Case{ID: "case-1", Base: "abc123"}
var testArm = Arm{Name: "deepseek", Backend: []string{"/bin/wrap", "-p", "--model", "x"}}

func opts(t *testing.T) Options {
	t0 := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	n := 0
	return Options{
		OmBin: "/bin/om", Timeout: 120 * time.Second, Depth: "standard", Threshold: 0.6,
		ConfigHome: t.TempDir(),
		Now: func() time.Time {
			n++
			return t0.Add(time.Duration(n-1) * 1500 * time.Millisecond)
		},
	}
}

func TestParseVerdictFixtures(t *testing.T) {
	v, err := ParseVerdict(fixture(t, "approve.json"))
	if err != nil || v.Verdict != "approve" || v.Score != 0.92 {
		t.Fatalf("approve: %+v %v", v, err)
	}
	v, err = ParseVerdict(fixture(t, "request_changes.json"))
	if err != nil || len(v.Findings) != 2 || v.Findings[0].Line != 42 || v.Findings[1].Line != 0 {
		t.Fatalf("request_changes: %+v %v", v, err)
	}
	if _, err := ParseVerdict(fixture(t, "malformed.json")); err == nil {
		t.Fatal("malformed must fail")
	}
}

func TestParseVerdictRejects(t *testing.T) {
	for name, in := range map[string]string{
		"empty":         ``,
		"unknown":       `{"score":0.5,"verdict":"maybe","findings":[]}`,
		"missing score": `{"verdict":"approve","findings":[]}`,
		"null score":    `{"score":null,"verdict":"approve","findings":[]}`,
		"high score":    `{"score":1.5,"verdict":"approve","findings":[]}`,
		"neg score":     `{"score":-0.1,"verdict":"approve","findings":[]}`,
		"no path":       `{"score":0.2,"verdict":"request_changes","findings":[{"id":"a","severity":"major","title":"t"}]}`,
		"trailing":      `{"score":0.5,"verdict":"approve","findings":[]} {"x":1}`,
	} {
		if _, err := ParseVerdict([]byte(in)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

func TestParseVerdictToleratesUnknownFields(t *testing.T) {
	in := `{"score":0.5,"verdict":"approve","findings":[],"prior_findings":{"resolved":[]},"extra":1}`
	if _, err := ParseVerdict([]byte(in)); err != nil {
		t.Fatal(err)
	}
}

func okHandler(exit int, stdout []byte) func(execx.Call) (execx.Output, error) {
	return func(execx.Call) (execx.Output, error) { return execx.Output{Exit: exit, Stdout: stdout}, nil }
}

func TestReviewArgvAndEnv(t *testing.T) {
	checkout := t.TempDir()
	o := opts(t)
	f := &execx.Fake{Handler: okHandler(0, fixture(t, "approve.json"))}
	r, err := Review(context.Background(), f, testCase, testArm, checkout, o)
	if err != nil {
		t.Fatal(err)
	}
	calls := f.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls: %d", len(calls))
	}
	c := calls[0]
	wantArgs := []string{"review", "-C", checkout, "--base", "abc123", "--head", "HEAD",
		"--threshold", "0.6", "--depth", "standard", "--timeout", "120",
		"--backend", "/bin/wrap", "--backend", "-p", "--backend", "--model", "--backend", "x"}
	if c.Name != "/bin/om" || !reflect.DeepEqual(c.Args, wantArgs) || c.Dir != checkout {
		t.Fatalf("call: %q dir=%q\nargs=%q", c.Name, c.Dir, c.Args)
	}
	if !reflect.DeepEqual(c.Env, []string{"XDG_CONFIG_HOME=" + o.ConfigHome}) {
		t.Fatalf("env: %q", c.Env)
	}
	if r.Status != results.StatusOK || r.Verdict.Verdict != "approve" || r.CaseID != "case-1" || r.Arm != "deepseek" {
		t.Fatalf("result: %+v", r)
	}
	if r.WallMS != 1500 || r.RunStarted != "2026-10-11T12:00:00Z" || r.OmVersion != "" || r.RubricSHA256 != "none" {
		t.Fatalf("result meta: %+v", r)
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestReviewThresholdFormatting(t *testing.T) {
	o := opts(t)
	o.Threshold = 0.65
	f := &execx.Fake{Handler: okHandler(0, fixture(t, "approve.json"))}
	if _, err := Review(context.Background(), f, testCase, testArm, t.TempDir(), o); err != nil {
		t.Fatal(err)
	}
	if a := f.Calls()[0].Args; a[8] != "0.65" {
		t.Fatalf("threshold arg %q", a[8])
	}
}

func TestReviewExitCodes(t *testing.T) {
	f := &execx.Fake{Handler: okHandler(1, fixture(t, "request_changes.json"))}
	r, err := Review(context.Background(), f, testCase, testArm, t.TempDir(), opts(t))
	if err != nil || r.Status != results.StatusOK || r.Verdict.Verdict != "request_changes" || len(r.Verdict.Findings) != 2 {
		t.Fatalf("exit 1: %+v %v", r, err)
	}
	f = &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
		return execx.Output{Exit: 2, Stderr: []byte("om: execution error: backend failed")}, nil
	}}
	r, err = Review(context.Background(), f, testCase, testArm, t.TempDir(), opts(t))
	if err != nil || r.Status != results.StatusError || !strings.Contains(r.Err, "exit 2") || !strings.Contains(r.Err, "backend failed") {
		t.Fatalf("exit 2: %+v %v", r, err)
	}
	if r.Validate() != nil {
		t.Fatal("error result must validate")
	}
	f = &execx.Fake{Handler: okHandler(7, nil)}
	r, _ = Review(context.Background(), f, testCase, testArm, t.TempDir(), opts(t))
	if r.Status != results.StatusError {
		t.Fatalf("unexpected exit code must be an error result: %+v", r)
	}
}

func TestReviewBadOutput(t *testing.T) {
	for name, out := range map[string][]byte{
		"malformed": fixture(t, "malformed.json"),
		"unknown":   []byte(`{"score":0.5,"verdict":"maybe","findings":[]}`),
	} {
		f := &execx.Fake{Handler: okHandler(0, out)}
		r, err := Review(context.Background(), f, testCase, testArm, t.TempDir(), opts(t))
		if err != nil || r.Status != results.StatusError || r.Err == "" {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

func TestReviewTimeoutAndExecError(t *testing.T) {
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
		return execx.Output{}, fmt.Errorf("execx: om: %w", context.DeadlineExceeded)
	}}
	r, err := Review(context.Background(), f, testCase, testArm, t.TempDir(), opts(t))
	if err != nil || r.Status != results.StatusError || !strings.Contains(r.Err, "timed out") || !results.IsTimeout(r) {
		t.Fatalf("timeout: %+v %v", r, err)
	}
	f = &execx.Fake{Handler: func(execx.Call) (execx.Output, error) { return execx.Output{}, errors.New("boom") }}
	r, err = Review(context.Background(), f, testCase, testArm, t.TempDir(), opts(t))
	if err != nil || r.Status != results.StatusError || !strings.Contains(r.Err, "boom") || results.IsTimeout(r) {
		t.Fatalf("exec error: %+v %v", r, err)
	}
}

func TestReviewContextHasSlackDeadline(t *testing.T) {
	var got time.Duration
	x := ctxExec{fn: func(ctx context.Context) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Error("no deadline")
		}
		got = time.Until(d)
	}}
	o := opts(t)
	if _, err := Review(context.Background(), x, testCase, testArm, t.TempDir(), o); err != nil {
		t.Fatal(err)
	}
	if got < 140*time.Second || got > 150*time.Second {
		t.Fatalf("deadline in %v, want about Timeout+30s", got)
	}
}

type ctxExec struct{ fn func(context.Context) }

func (c ctxExec) Run(ctx context.Context, _ string, _ []string, _ string, _ ...string) (execx.Output, error) {
	c.fn(ctx)
	return execx.Output{Exit: 2}, nil
}

func TestReviewStderrTail(t *testing.T) {
	long := strings.Repeat("a", 1000) + "TAILMARK"
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
		return execx.Output{Exit: 2, Stderr: []byte(long)}, nil
	}}
	r, _ := Review(context.Background(), f, testCase, testArm, t.TempDir(), opts(t))
	if !strings.Contains(r.Err, "TAILMARK") || len(r.Err) > 400 || strings.Contains(r.Err, strings.Repeat("a", 301)) {
		t.Fatalf("tail not truncated to 300 bytes: len=%d", len(r.Err))
	}
}

func TestReviewNeverLeaksEnv(t *testing.T) {
	o := opts(t)
	f := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) {
		return execx.Output{}, errors.New("failed")
	}}
	r, _ := Review(context.Background(), f, testCase, testArm, t.TempDir(), o)
	if strings.Contains(r.Err, o.ConfigHome) {
		t.Fatalf("Err leaks env value: %q", r.Err)
	}
}

func TestReviewInvalidInputs(t *testing.T) {
	good := opts(t)
	co := t.TempDir()
	f := &execx.Fake{Handler: okHandler(0, fixture(t, "approve.json"))}
	bad := map[string]func() (string, Arm, Options, corpus.Case){
		"empty checkout": func() (string, Arm, Options, corpus.Case) { return "", testArm, good, testCase },
		"empty ombin": func() (string, Arm, Options, corpus.Case) {
			o := good
			o.OmBin = ""
			return co, testArm, o, testCase
		},
		"empty arm name": func() (string, Arm, Options, corpus.Case) { return co, Arm{Backend: []string{"x"}}, good, testCase },
		"unsafe arm name": func() (string, Arm, Options, corpus.Case) {
			return co, Arm{Name: "../x", Backend: []string{"x"}}, good, testCase
		},
		"no backend": func() (string, Arm, Options, corpus.Case) { return co, Arm{Name: "a"}, good, testCase },
		"empty element": func() (string, Arm, Options, corpus.Case) {
			return co, Arm{Name: "a", Backend: []string{"x", ""}}, good, testCase
		},
		"zero timeout": func() (string, Arm, Options, corpus.Case) {
			o := good
			o.Timeout = 0
			return co, testArm, o, testCase
		},
		"empty config home": func() (string, Arm, Options, corpus.Case) {
			o := good
			o.ConfigHome = ""
			return co, testArm, o, testCase
		},
		"empty base": func() (string, Arm, Options, corpus.Case) { return co, testArm, good, corpus.Case{ID: "c"} },
	}
	for name, mk := range bad {
		ch, a, o, c := mk()
		if _, err := Review(context.Background(), f, c, a, ch, o); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if n := len(f.Calls()); n != 0 {
		t.Fatalf("invalid inputs must not run om, got %d calls", n)
	}
}

func TestRubricSHA(t *testing.T) {
	dir := t.TempDir()
	got, err := RubricSHA(dir)
	if err != nil || got != "none" {
		t.Fatalf("absent: %q %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".om.json"), []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = RubricSHA(dir)
	// sha256("abc")
	if err != nil || got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("present: %q %v", got, err)
	}
	if _, err := RubricSHA(""); err == nil {
		t.Fatal("empty checkout must fail")
	}
}

func TestOmVersion(t *testing.T) {
	f := &execx.Fake{Handler: okHandler(0, []byte("om version v0.14.2-3-gabc\n"))}
	v, err := OmVersion(context.Background(), f, "/bin/om")
	if err != nil || v != "v0.14.2-3-gabc" {
		t.Fatalf("%q %v", v, err)
	}
	if c := f.Calls()[0]; c.Name != "/bin/om" || !reflect.DeepEqual(c.Args, []string{"version"}) {
		t.Fatalf("call %+v", c)
	}
	for name, h := range map[string]func(execx.Call) (execx.Output, error){
		"exit":    okHandler(2, nil),
		"garbage": okHandler(0, []byte("hello\n")),
		"empty":   okHandler(0, []byte("om version \n")),
		"err":     func(execx.Call) (execx.Output, error) { return execx.Output{}, errors.New("x") },
	} {
		if _, err := OmVersion(context.Background(), &execx.Fake{Handler: h}, "/bin/om"); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := OmVersion(context.Background(), f, ""); err == nil {
		t.Fatal("empty bin")
	}
}
