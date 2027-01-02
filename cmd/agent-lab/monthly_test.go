package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
	"github.com/sloanahrens/agent-lab/internal/eval/score"
)

// mixedManifest saves a manifest with the given counts of seeded and
// unmodified cases; the seeded mutation flips the "==" in evalSrc.
func (h *harness) mixedManifest(seeded, unmodified int) {
	h.t.Helper()
	m := corpus.Manifest{Version: corpus.ManifestVersion, Seed: 1, Repo: "gastown", LedgerSHA256: strings.Repeat("a", 64)}
	mu := &corpus.MutationRef{Op: "cmp", File: evalFile, Line: 4, Offset: strings.Index(evalSrc, "=="), Orig: "==", New: "!=", Seed: 1}
	for i := 1; i <= seeded; i++ {
		l := fmt.Sprintf("%040x", 0xabc100+i)
		m.Cases = append(m.Cases, corpus.Case{ID: fmt.Sprintf("s%d", i), Rig: "gastown", Bead: "bs", Base: "b" + l[1:], Landed: l,
			Kind: corpus.Seeded, Verified: true, Recorded: "approve", Mutation: mu})
	}
	for i := 1; i <= unmodified; i++ {
		l := fmt.Sprintf("%040x", 0xabc200+i)
		m.Cases = append(m.Cases, corpus.Case{ID: fmt.Sprintf("u%d", i), Rig: "gastown", Bead: "bu", Base: "b" + l[1:], Landed: l,
			Kind: corpus.Unmodified, Recorded: "approve"})
	}
	if err := corpus.Save(h.manifestPath(), m); err != nil {
		h.t.Fatal(err)
	}
}

// sonnetEntry is the run.json entry stored sonnet results match: the harness
// config's model and expanded backend, commit and om version.
func (h *harness) sonnetEntry() results.RunArm {
	return results.RunArm{
		Name: "sonnet", Model: "sonnet", Backend: []string{h.d.Home + "/bin/claude", "-p", "--model", "sonnet"},
		HarnessCommit: "abc123", OmVersion: "0.9.9", Started: "2026-10-11T12:00:00Z",
	}
}

// storeRunEntry writes one run.json entry for the results date.
func (h *harness) storeRunEntry(e results.RunArm) {
	h.t.Helper()
	if err := results.WriteRun(h.resultsRoot(), "2026-10-11", []results.RunArm{e}); err != nil {
		h.t.Fatal(err)
	}
}

// storeResultBare stores an ok result for id with no run.json entry.
func (h *harness) storeResultBare(id, arm string) {
	h.t.Helper()
	r := results.Result{CaseID: id, Arm: arm, Status: results.StatusOK, WallMS: 1, Verdict: results.Verdict{Score: 0.5, Verdict: results.VerdictApprove}}
	if err := results.Write(filepath.Join(h.resultsRoot(), "2026-10-11", "sonnet"), r, true); err != nil {
		h.t.Fatal(err)
	}
}

// storeResult stores an ok result for id under the baseline arm's directory
// labeled with arm and the matching sonnet run.json entry, so the runner skips
// id and the summary counts it under arm.
func (h *harness) storeResult(id, arm string) {
	h.t.Helper()
	h.storeResultBare(id, arm)
	h.storeRunEntry(h.sonnetEntry())
}

// failU1 makes the fake git fail to add the checkout of case u1.
func (h *harness) failU1() {
	base := h.fake.Handler
	h.fake.Handler = func(c execx.Call) (execx.Output, error) {
		if c.Name == "gt" {
			return execx.Output{}, nil
		}
		if c.Name == "git" && len(c.Args) > 2 && c.Args[2] == "worktree" && strings.HasSuffix(c.Args[len(c.Args)-2], "/u1") {
			return execx.Output{}, errors.New("worktree broke")
		}
		return base(c)
	}
}

// failGt makes the fake gt fail with err or a nonzero exit.
func (h *harness) failGt(err error, out execx.Output) {
	base := h.fake.Handler
	h.fake.Handler = func(c execx.Call) (execx.Output, error) {
		if c.Name == "gt" {
			return out, err
		}
		return base(c)
	}
}

func (h *harness) baselinePath() string { return filepath.Join(h.dir, "baseline.json") }

// liveOM is the fake live om path inside the harness temp dir.
func (h *harness) liveOM() string { return filepath.Join(h.dir, "live-bin", "om") }

func (h *harness) monthlyArgs(extra ...string) []string {
	return append([]string{"monthly", "--config", h.cfg, "--manifest", h.manifestPath(),
		"--repo", "/repo", "--results", h.resultsRoot(), "--baseline", h.baselinePath(),
		"--live-om", h.liveOM()}, extra...)
}

// fetchBlockExec blocks git fetch until its context ends and records whether
// the escalate call ran on an unexpired context. guard, owned by the test,
// bounds the block so a deadline that never cancels fails the test by name.
type fetchBlockExec struct {
	execx.Exec
	guard    context.Context
	gtCalled bool
	gtErr    error
}

func (e *fetchBlockExec) Run(ctx context.Context, dir string, env []string, name string, args ...string) (execx.Output, error) {
	if name == "git" && len(args) > 0 && args[0] == "fetch" {
		select {
		case <-ctx.Done():
			return execx.Output{}, ctx.Err()
		case <-e.guard.Done():
			return execx.Output{}, errors.New("rebuildOM did not cancel the fetch")
		}
	}
	if name == "gt" {
		e.gtCalled = true
		e.gtErr = ctx.Err()
	}
	return e.Exec.Run(ctx, dir, env, name, args...)
}

// blockExec blocks each call that blocks matches until its context ends, and
// records it first. guard, owned by the test, bounds the block so a call whose
// deadline never cancels it fails the test by name.
type blockExec struct {
	execx.Exec
	blocks  func(name string, args []string) bool
	guard   context.Context
	blocked []execx.Call
}

func (e *blockExec) Run(ctx context.Context, dir string, env []string, name string, args ...string) (execx.Output, error) {
	if e.blocks(name, args) {
		e.blocked = append(e.blocked, execx.Call{Name: name, Args: args})
		select {
		case <-ctx.Done():
			return execx.Output{}, ctx.Err()
		case <-e.guard.Done():
			return execx.Output{}, errors.New("the job did not cancel the call")
		}
	}
	return e.Exec.Run(ctx, dir, env, name, args...)
}

// blockCalls makes the matching calls return only when their context ends, and
// sets the monthly call timeout to one nanosecond so those contexts expire.
func (h *harness) blockCalls(blocks func(name string, args []string) bool) *blockExec {
	guard, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	h.t.Cleanup(cancel)
	b := &blockExec{Exec: h.d.X, blocks: blocks, guard: guard}
	h.d.X = b
	h.d.CallTimeout = time.Nanosecond
	return b
}

// isVersion reports whether args are those of `om version`.
func isVersion(args []string) bool { return len(args) > 0 && args[0] == "version" }

// omVersion is one fake `om version` answer.
type omVersion struct {
	out string
	err error
}

// monthlyHarness answers `om version` per binary path.
type monthlyHarness struct {
	*harness
	versions map[string]omVersion
}

// newMonthlyHarness returns a harness whose fake om answers version per path,
// matching by default, and whose fake gt accepts escalations.
func newMonthlyHarness(t *testing.T) *monthlyHarness {
	t.Helper()
	h := newHarness(t)
	m := &monthlyHarness{harness: h, versions: map[string]omVersion{"om": {out: "om version 0.9.9\n"}, h.liveOM(): {out: "om version 0.9.9\n"}}}
	base := h.fake.Handler
	h.fake.Handler = func(c execx.Call) (execx.Output, error) {
		if len(c.Args) > 0 && c.Args[0] == "version" {
			v := m.versions[c.Name]
			return execx.Output{Stdout: []byte(v.out)}, v.err
		}
		if c.Name == "gt" {
			return execx.Output{}, nil
		}
		return base(c)
	}
	return m
}

// plistStrings parses a plist with encoding/xml and returns the text of every
// <string> element.
func plistStrings(t *testing.T, doc string) []string {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(doc))
	var vals []string
	b := &strings.Builder{}
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return vals
		}
		if err != nil {
			t.Fatalf("plist is not valid XML: %v\n%s", err, doc)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			if e.Name.Local == "string" {
				b.Reset()
			}
		case xml.CharData:
			b.Write(e)
		case xml.EndElement:
			if e.Name.Local == "string" {
				vals = append(vals, b.String())
			}
		}
	}
}

// oldBaseline writes a baseline for the sonnet arm.
func (h *harness) oldBaseline(recall, falseReject float64) {
	h.t.Helper()
	rec := score.BaselineRecord{Date: "2026-09-01", Arm: "sonnet", Threshold: 0.6, Repeats: 3,
		Rates: score.Rates{RecallStrict: recall, FalseReject: falseReject}}
	if err := score.WriteBaseline(h.baselinePath(), rec); err != nil {
		h.t.Fatal(err)
	}
}

// baselineBytes returns the baseline file's current contents.
func (h *harness) baselineBytes() []byte {
	h.t.Helper()
	b, err := os.ReadFile(h.baselinePath())
	if err != nil {
		h.t.Fatal(err)
	}
	return b
}

// expect runs eval with args and checks the exit code and stderr substring.
func (h *harness) expect(t *testing.T, args []string, ok bool, want string) {
	t.Helper()
	code := h.eval(args...)
	if (code == 0) != ok || (want != "" && !strings.Contains(h.stderr.String(), want)) {
		t.Fatalf("exit %d stderr %q; want ok=%v containing %q", code, h.stderr.String(), ok, want)
	}
}

func (h *harness) calls() []execx.Call { return h.fake.Calls() }

// checkEscalate asserts the run raised exactly one HIGH escalation whose
// message carries the rates and results directory.
func checkEscalate(t *testing.T, h interface{ calls() []execx.Call }) {
	t.Helper()
	var n int
	for _, c := range h.calls() {
		if c.Name != "gt" {
			continue
		}
		n++
		if len(c.Args) != 4 || c.Args[0] != "escalate" || c.Args[2] != "-s" || c.Args[3] != "HIGH" {
			t.Fatalf("gt args %v; want escalate <msg> -s HIGH", c.Args)
		}
		if !strings.Contains(c.Args[1], "rates: ") || !strings.Contains(c.Args[1], "results ") {
			t.Errorf("escalation message %q lacks rates and results", c.Args[1])
		}
	}
	if n != 1 {
		t.Fatalf("gt calls = %d, want 1", n)
	}
}

// gtCall returns the one gt invocation the fake recorded.
func gtCall(t *testing.T, h interface{ calls() []execx.Call }) execx.Call {
	t.Helper()
	for _, c := range h.calls() {
		if c.Name == "gt" {
			return c
		}
	}
	t.Fatal("no gt call recorded")
	return execx.Call{}
}

func TestEvalMonthly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		extra []string
		setup func(h *harness)
		want  string
	}{
		{"valid run prints the three rates", nil, nil, ""},
		{"bad flag", []string{"--wat"}, nil, "bad flags"},
		{"bad config", nil, func(h *harness) { h.write(h.cfg, "{") }, "eval config"},
		{"bad manifest", nil, func(h *harness) { h.write(h.manifestPath(), "{") }, "corpus:"},
		{"empty home", nil, func(h *harness) { h.mixedManifest(1, 1); h.d.Home = "" }, "home directory is empty"},
		{"repo required and absolute", []string{"--repo", ""}, nil, "--repo must be a required absolute path"},
		{"results required and absolute", []string{"--results", "rel"}, nil, "--results must be a required absolute path"},
		{"baseline required and absolute", []string{"--baseline", "rel"}, nil, "--baseline must be a required absolute path"},
		{"live-om required and absolute", []string{"--live-om", ""}, nil, "--live-om must be a required absolute path"},
		{"om-src relative", []string{"--om-src", "rel"}, nil, "--om-src must be an absolute path"},
		{"unknown extra arm", []string{"--arms", "nope"}, nil, "unknown arm"},
		{"runner fails", nil, func(h *harness) { h.mixedManifest(1, 1); h.failU1() }, "runner failed"},
		{"repeat 2 results unreadable", nil, func(h *harness) {
			h.mixedManifest(1, 1)
			h.write(filepath.Join(h.resultsRoot(), "2026-10-11", "repeat", "2", "sonnet", "corrupt.json"), "{")
		}, "repeat 2"},
		{"runner fails before any result", nil, func(h *harness) { h.mixedManifest(0, 1); h.failU1() }, `baseline arm "sonnet" has no results`},
		{"results cannot be read", nil, func(h *harness) {
			h.mixedManifest(1, 1)
			h.write(filepath.Join(h.resultsRoot(), "2026-10-11", "sonnet", "corrupt.json"), "{")
		}, "results unreadable"},
		{"summarize fails", nil, func(h *harness) { h.mixedManifest(1, 1); h.storeResult("stray", "sonnet") }, "invalid run: summarize:"},
		{"report fails", nil, func(h *harness) {
			h.mixedManifest(1, 1)
			h.write(filepath.Join(h.resultsRoot(), "2026-10-11", "costs.json"), "{")
		}, "invalid run: report:"},
		{"baseline arm has no results", nil, func(h *harness) {
			h.mixedManifest(1, 1)
			h.storeResult("s1", "flash")
			h.storeResult("u1", "flash")
		}, `baseline arm "sonnet" has no results`},
		{"missing case", nil, func(h *harness) { h.mixedManifest(1, 2); h.storeResult("u2", "flash") }, "1 case(s) missing"},
		{"errors exceed max_timeout_rate", nil, func(h *harness) { h.mixedManifest(1, 1); h.omOut = "not json" }, "exceed max_timeout_rate"},
		{"no unmodified case", nil, func(h *harness) { h.mixedManifest(1, 0) }, "rate over zero cases: false-reject"},
		{"no seeded case", nil, func(h *harness) { h.mixedManifest(0, 1) }, "rate over zero cases: strict recall, seeded-blocked"},
		{"escalation error is returned", nil, func(h *harness) {
			h.write(h.manifestPath(), "{")
			h.failGt(errors.New("gt not found"), execx.Output{})
		}, "escalate: gt not found"},
		{"escalation nonzero exit is returned", nil, func(h *harness) {
			h.write(h.manifestPath(), "{")
			h.failGt(nil, execx.Output{Exit: 1})
		}, "escalate exited 1"},
		{"live om version read expires", nil, func(h *harness) {
			h.mixedManifest(1, 1)
			h.blockCalls(func(name string, args []string) bool { return name == h.liveOM() && isVersion(args) })
		}, "invalid run: live om version: omrun: om version: context deadline exceeded"},
		{"harness om version read expires", nil, func(h *harness) {
			h.mixedManifest(1, 1)
			h.blockCalls(func(name string, args []string) bool { return name == "om" && isVersion(args) })
		}, "invalid run: harness om version: omrun: om version: context deadline exceeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMonthlyHarness(t)
			if tc.setup == nil {
				h.mixedManifest(1, 1)
			} else {
				tc.setup(h.harness)
			}
			h.expect(t, h.monthlyArgs(append([]string{"--rebase"}, tc.extra...)...), tc.want == "", tc.want)
			ok := tc.want == ""
			if !ok {
				checkEscalate(t, h)
				if _, err := os.Stat(h.baselinePath()); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("invalid run wrote the baseline: %v", err)
				}
				return
			}
			if !strings.Contains(h.stdout.String(), "monthly: strict recall 0.000, false-reject 0.000, seeded-blocked 0.000") {
				t.Errorf("stdout %q lacks the three rates", h.stdout.String())
			}
			if _, err := os.Stat(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md")); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		env      map[string]string
		stderr   string
		want     string
		checkEnv bool
		wantEnv  []string
	}{
		{"gt call carries BD_ACTOR when no actor is set", nil, "", "corpus:", true, []string{"BD_ACTOR=agentlab/eval-monthly"}},
		{"gt call adds no actor when BD_ACTOR is set", map[string]string{"BD_ACTOR": "operator"}, "", "corpus:", true, nil},
		{"gt call adds no actor when BEADS_ACTOR is set", map[string]string{"BEADS_ACTOR": "operator"}, "", "corpus:", true, nil},
		{"escalation nonzero exit with stderr shows its tail", nil, "gt: write refused: no actor\n", "escalate exited 1: gt: write refused: no actor", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMonthlyHarness(t)
			h.d.Getenv = func(k string) string { return tc.env[k] }
			h.write(h.manifestPath(), "{")
			if tc.stderr != "" {
				h.failGt(nil, execx.Output{Exit: 1, Stderr: []byte(tc.stderr)})
			}
			h.expect(t, h.monthlyArgs(), false, tc.want)
			checkEscalate(t, h)
			if tc.checkEnv {
				if env := gtCall(t, h).Env; !reflect.DeepEqual(env, tc.wantEnv) {
					t.Errorf("gt env = %v, want %v", env, tc.wantEnv)
				}
			}
		})
	}
	t.Run("first run writes the baseline", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.expect(t, h.monthlyArgs("--rebase"), true, "")
		if !strings.Contains(h.stdout.String(), "it is the baseline") {
			t.Errorf("stdout %q does not say it is the baseline", h.stdout.String())
		}
		rec, exists, err := score.ReadBaseline(h.baselinePath())
		if err != nil || !exists || rec.Date != "2026-10-11" || rec.Arm != "sonnet" || rec.Threshold != 0.6 {
			t.Fatalf("baseline = %+v, %v, %v", rec, exists, err)
		}
		if _, err := os.Stat(filepath.Join(h.resultsRoot(), "2026-10-11", "flash")); err == nil {
			t.Error("flash ran without --arms")
		}
	})
	for _, tc := range []struct {
		name        string
		recall, rej float64
		extra       []string
		omOut       string
		ok          bool
		want        string
		after       func(t *testing.T, h *harness)
	}{
		{"pass keeps the baseline", 0, 0, nil, "", true, "", nil},
		{"rebase replaces the baseline", 0.9, 0, []string{"--rebase"}, "", true, "", func(t *testing.T, h *harness) {
			if rec, _, err := score.ReadBaseline(h.baselinePath()); err != nil || rec.Date != "2026-10-11" || rec.RecallStrict != 0 || rec.Repeats != 3 {
				t.Fatalf("rebased baseline = %+v, %v", rec, err)
			}
		}},
		{"drop escalates once and keeps the baseline", 0.9, 0, nil, "", false, "drop: strict recall", nil},
		{"invalid run leaves the baseline", 0, 0, nil, "not json", false, "invalid run", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMonthlyHarness(t)
			h.mixedManifest(1, 1)
			h.oldBaseline(tc.recall, tc.rej)
			if tc.omOut != "" {
				h.omOut = tc.omOut
			}
			before := h.baselineBytes()
			h.expect(t, h.monthlyArgs(tc.extra...), tc.ok, tc.want)
			if tc.after != nil {
				tc.after(t, h.harness)
				return
			}
			if !tc.ok {
				checkEscalate(t, h)
			}
			if after := h.baselineBytes(); !bytes.Equal(before, after) {
				t.Fatalf("baseline changed for %s: %s", tc.name, after)
			}
		})
	}
	t.Run("wrong arm baseline escalates before any review", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		if err := score.WriteBaseline(h.baselinePath(), score.BaselineRecord{Date: "2026-09-01", Arm: "flash", Threshold: 0.6}); err != nil {
			t.Fatal(err)
		}
		h.expect(t, h.monthlyArgs(), false, `is for arm "flash"`)
		checkEscalate(t, h)
		if len(h.reviewArgs) != 0 {
			t.Fatalf("%d reviews ran for a wrong-arm baseline", len(h.reviewArgs))
		}
	})
	t.Run("missing baseline without rebase escalates before any review", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.expect(t, h.monthlyArgs(), false, "--rebase")
		checkEscalate(t, h)
		if !strings.Contains(h.stderr.String(), h.baselinePath()) {
			t.Errorf("stderr %q does not name the baseline path", h.stderr.String())
		}
		if len(h.reviewArgs) != 0 {
			t.Fatalf("%d reviews ran with no baseline and no --rebase", len(h.reviewArgs))
		}
		if _, err := os.Stat(h.baselinePath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("run without --rebase wrote the baseline: %v", err)
		}
		if _, err := os.Stat(h.resultsRoot()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("run without --rebase wrote results: %v", err)
		}
	})
	t.Run("arms runs extra arms beside the baseline", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.expect(t, h.monthlyArgs("--arms", "flash", "--rebase"), true, "")
		if rs, err := results.Read(filepath.Join(h.resultsRoot(), "2026-10-11", "flash")); err != nil || len(rs) != 2 {
			t.Fatalf("flash results = %d, %v; want 2", len(rs), err)
		}
	})
	t.Run("unreadable baseline escalates once", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		if err := os.MkdirAll(h.baselinePath(), 0o755); err != nil {
			t.Fatal(err)
		}
		h.expect(t, h.monthlyArgs(), false, "baseline")
		checkEscalate(t, h)
		if len(h.reviewArgs) != 0 {
			t.Fatalf("%d reviews ran with an unreadable baseline", len(h.reviewArgs))
		}
	})
	t.Run("failed baseline write escalates once", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		args := append(h.monthlyArgs("--rebase"), "--baseline", filepath.Join(h.dir, "missing", "baseline.json"))
		h.expect(t, args, false, "baseline")
		checkEscalate(t, h)
	})
	t.Run("print plist holds each flag and runs no review", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		home := filepath.Join(h.dir, "home")
		const path = "/opt/eval/bin:/usr/bin"
		h.d.Getenv = func(k string) string { return map[string]string{"HOME": home, "PATH": path}[k] }
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		baseline, live := h.baselinePath(), h.liveOM()
		h.expect(t, []string{"monthly", "--print-plist", "--config", h.cfg, "--manifest", h.manifestPath(),
			"--repo", "/repo", "--results", h.resultsRoot(), "--baseline", baseline, "--live-om", live, "--arms", "flash"}, true, "")
		out := h.stdout.String()
		for _, w := range []string{
			"<key>Label</key>\n\t<string>com.agent-lab.eval-monthly</string>",
			"<key>ProgramArguments</key>",
			"<string>" + exe + "</string>",
			"<string>eval</string>",
			"<string>monthly</string>",
			"<string>--config</string>",
			"<string>" + h.cfg + "</string>",
			"<string>--manifest</string>",
			"<string>" + h.manifestPath() + "</string>",
			"<string>--repo</string>",
			"<string>/repo</string>",
			"<string>--results</string>",
			"<string>" + h.resultsRoot() + "</string>",
			"<string>--baseline</string>",
			"<string>" + baseline + "</string>",
			"<string>--live-om</string>",
			"<string>" + live + "</string>",
			"<string>--arms</string>",
			"<string>flash</string>",
			"<key>WorkingDirectory</key>\n\t<string>" + wd + "</string>",
			"<key>EnvironmentVariables</key>",
			"<key>HOME</key>\n\t\t<string>" + home + "</string>",
			"<key>PATH</key>\n\t\t<string>" + path + "</string>",
			"<key>StandardOutPath</key>\n\t<string>" + filepath.Join(h.resultsRoot(), "monthly.log") + "</string>",
			"<key>StandardErrorPath</key>\n\t<string>" + filepath.Join(h.resultsRoot(), "monthly.log") + "</string>",
			"<key>StartCalendarInterval</key>",
			"<key>Day</key>\n\t\t<integer>1</integer>",
			"<key>Hour</key>\n\t\t<integer>3</integer>",
			"<key>Minute</key>\n\t\t<integer>0</integer>",
		} {
			if !strings.Contains(out, w) {
				t.Errorf("plist lacks %q:\n%s", w, out)
			}
		}
		if strings.Contains(out, "--rebase") {
			t.Errorf("plist holds --rebase:\n%s", out)
		}
		if len(h.reviewArgs) != 0 {
			t.Errorf("%d reviews ran while printing a plist", len(h.reviewArgs))
		}
		if len(h.fake.Calls()) != 0 {
			t.Errorf("printing a plist ran commands: %v", h.fake.Calls())
		}
	})
	t.Run("print plist refuses rebase", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.expect(t, h.monthlyArgs("--print-plist", "--rebase"), false, "--rebase is a one-off hand run")
		if h.stdout.Len() != 0 {
			t.Errorf("printed a plist with --rebase: %q", h.stdout.String())
		}
		if len(h.fake.Calls()) != 0 {
			t.Errorf("refused plist ran commands: %v", h.fake.Calls())
		}
	})
	t.Run("print plist failures do not escalate", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			args []string
			want string
		}{
			{"bad flag", []string{"--print-plist", "--wat"}, "bad flags"},
			{"relative results", []string{"--print-plist", "--results", "rel"}, "--results must be a required absolute path"},
			{"relative om-src", []string{"--print-plist", "--om-src", "rel"}, "--om-src must be an absolute path"},
			{"repeats 0", []string{"--print-plist", "--repeats", "0"}, "--repeats must be at least 1"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				h := newMonthlyHarness(t)
				h.expect(t, h.monthlyArgs(tc.args...), false, tc.want)
				if h.stdout.Len() != 0 {
					t.Errorf("failed plist printed output: %q", h.stdout.String())
				}
				if len(h.fake.Calls()) != 0 {
					t.Errorf("failed plist ran commands: %v", h.fake.Calls())
				}
			})
		}
	})
	t.Run("print-plist in value position escalates once", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.expect(t, h.monthlyArgs("--repo", "--print-plist", "--wat"), false, "bad flags")
		checkEscalate(t, h)
		if h.stdout.Len() != 0 {
			t.Errorf("failed plist printed output: %q", h.stdout.String())
		}
	})
	t.Run("print plist XML-escapes every value", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		const home, path, repo, results, live = "/srv/fixture/a'b&c", "/bin/<x>\"y'&z\r", "/re'po&<x>", "/res'ults&<x>", "/li've&<om>"
		h.d.Getenv = func(k string) string {
			return map[string]string{"HOME": home, "PATH": path}[k]
		}
		h.expect(t, []string{"monthly", "--print-plist", "--config", h.cfg, "--manifest", h.manifestPath(),
			"--repo", repo, "--results", results, "--baseline", h.baselinePath(), "--live-om", live}, true, "")
		out := h.stdout.String()
		vals := plistStrings(t, out)
		logPath := results + "/monthly.log"
		for _, want := range []string{home, path, repo, results, live, logPath} {
			found := false
			for _, v := range vals {
				if v == want {
					found = true
				}
			}
			if !found {
				t.Errorf("parsed plist strings %q lack %q", vals, want)
			}
		}
		if strings.Contains(out, repo) {
			t.Errorf("plist holds the raw path %q unescaped:\n%s", repo, out)
		}
		if strings.Contains(out, logPath) {
			t.Errorf("plist holds the raw log path %q unescaped:\n%s", logPath, out)
		}
	})
	t.Run("print plist carries om-src only when given", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.d.Getenv = func(k string) string {
			return map[string]string{"HOME": "/srv/fixture/home", "PATH": "/usr/bin"}[k]
		}
		const src = "/job's&<folder>/om"
		base := h.monthlyArgs("--print-plist")
		h.expect(t, base, true, "")
		withoutOut := h.stdout.String()
		without := plistStrings(t, withoutOut)
		for _, v := range without {
			if v == "--om-src" {
				t.Errorf("plist without --om-src holds it:\n%s", withoutOut)
			}
		}
		args := append(append([]string{}, base...), "--om-src", src)
		h.expect(t, args, true, "")
		out := h.stdout.String()
		with := plistStrings(t, out)
		idx := -1
		for i := 0; i+1 < len(with); i++ {
			if with[i] == "--om-src" && with[i+1] == src {
				idx = i
			}
		}
		if idx < 0 {
			t.Fatalf("parsed plist strings %q lack --om-src %q", with, src)
		}
		got := append(append([]string{}, with[:idx]...), with[idx+2:]...)
		if !reflect.DeepEqual(got, without) {
			t.Errorf("plist without --om-src %q; with it minus the flag and value %q", without, got)
		}
		if strings.Contains(out, src) {
			t.Errorf("plist holds the raw om-src %q unescaped:\n%s", src, out)
		}
		if len(h.fake.Calls()) != 0 {
			t.Errorf("printing a plist ran commands: %v", h.fake.Calls())
		}
	})
	t.Run("print plist requires HOME and PATH", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			env  map[string]string
		}{
			{"missing HOME", map[string]string{"PATH": "/usr/bin"}},
			{"missing PATH", map[string]string{"HOME": "/srv/fixture/user"}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				h := newMonthlyHarness(t)
				h.d.Getenv = func(k string) string { return tc.env[k] }
				h.expect(t, h.monthlyArgs("--print-plist"), false, "requires HOME and PATH")
				if h.stdout.Len() != 0 {
					t.Errorf("printed a plist without HOME and PATH: %q", h.stdout.String())
				}
				if len(h.fake.Calls()) != 0 {
					t.Errorf("failed plist ran commands: %v", h.fake.Calls())
				}
			})
		}
	})
	t.Run("om version match records it and prints the limit", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.versions["om"] = omVersion{out: "om version 1.2.3\n"}
		h.versions[h.liveOM()] = omVersion{out: "om version 1.2.3\n"}
		h.expect(t, h.monthlyArgs("--rebase"), true, "")
		rs, err := results.Read(filepath.Join(h.resultsRoot(), "2026-10-11", "sonnet"))
		if err != nil || len(rs) != 2 {
			t.Fatalf("results = %d, %v; want 2", len(rs), err)
		}
		for _, r := range rs {
			if r.OmVersion != "1.2.3" {
				t.Errorf("result %s om_version %q, want 1.2.3", r.CaseID, r.OmVersion)
			}
		}
		out := h.stdout.String()
		const wantLimit = "Limit: om adds the live reviewer's read-only tool flags to this arm's claude backend too; only the launcher differs. These reviews ran this machine's claude with its plan login; the live reviewer runs claude through gt daemon claude-exec with a token file."
		b, err := os.ReadFile(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md"))
		if err != nil || !strings.Contains(string(b), wantLimit) || !strings.Contains(out, wantLimit) {
			t.Fatalf("summary %q err %v; stdout %q: limit missing", b, err, out)
		}
		if i := strings.Index(out, "monthly: strict recall"); i < 0 || !strings.Contains(out[i:], "1.2.3") {
			t.Errorf("stdout %q lacks the om version on the success line", out)
		}
	})
	for _, tc := range []struct {
		name     string
		existing bool
	}{
		{"summary limit append fails with no baseline", false},
		{"summary limit append fails over an existing baseline", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newMonthlyHarness(t)
			h.mixedManifest(1, 1)
			var before []byte
			if tc.existing {
				h.oldBaseline(0, 0)
				before = h.baselineBytes()
			}
			h.d.AppendLimit = func(string, string) error { return errors.New("disk full") }
			h.expect(t, h.monthlyArgs("--rebase"), false, "summary limit")
			checkEscalate(t, h)
			if tc.existing {
				if after := h.baselineBytes(); !bytes.Equal(before, after) {
					t.Fatalf("baseline changed after a failed limit append: %s", after)
				}
			} else if _, err := os.Stat(h.baselinePath()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed limit append wrote the baseline: %v", err)
			}
		})
	}
	for _, tc := range []struct {
		name, want    string
		live, harness omVersion
		both          bool
	}{
		{"mismatch", "differs from live om", omVersion{out: "om version 1.2.3\n"}, omVersion{out: "om version 0.9.9\n"}, true},
		{"live om fails", "live om version", omVersion{err: errors.New("not executable")}, omVersion{out: "om version 0.9.9\n"}, false},
		{"harness om fails", "harness om version", omVersion{out: "om version 0.9.9\n"}, omVersion{err: errors.New("not executable")}, false},
	} {
		t.Run(tc.name+" escalates before any review", func(t *testing.T) {
			t.Parallel()
			h := newMonthlyHarness(t)
			h.mixedManifest(1, 1)
			h.versions[h.liveOM()], h.versions["om"] = tc.live, tc.harness
			h.expect(t, h.monthlyArgs("--rebase"), false, tc.want)
			checkEscalate(t, h)
			if tc.both {
				calls := h.fake.Calls()
				if msg := calls[len(calls)-1].Args[1]; !strings.Contains(msg, "0.9.9") || !strings.Contains(msg, "1.2.3") {
					t.Errorf("mismatch message %q does not name both versions", msg)
				}
			}
			if len(h.reviewArgs) != 0 {
				t.Fatalf("%d reviews ran for %s", len(h.reviewArgs), tc.name)
			}
			if _, err := os.Stat(h.baselinePath()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s wrote the baseline: %v", tc.name, err)
			}
		})
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const sha = "0123456789abcdef0123456789abcdef01234567"
	fetch := "git fetch --quiet origin"
	checkout := "git checkout --quiet --detach " + sha
	build := "go build -ldflags -X main.version=" + sha + " -o " + filepath.Join(filepath.Dir(exe), "om") + " ./cmd/om"
	rebuilt := []string{"om version", "om version", fetch, checkout, build, "om version"}
	for _, tc := range []struct {
		name, live, fail, want string
		first                  omVersion
		ok, err                bool
		exit                   int
		after                  *omVersion
		ran                    []string
	}{
		{name: "matches without a rebuild", live: sha, first: omVersion{out: "om version " + sha + "\n"}, ok: true, ran: []string{"om version", "om version"}},
		{name: "rebuilds and runs on when versions differ", live: sha, first: omVersion{out: "om version 0.9.9\n"}, ok: true, after: &omVersion{out: "om version " + sha + "\n"}, ran: rebuilt},
		{name: "rebuilds and runs on when the harness om cannot answer", live: sha, first: omVersion{err: errors.New("not executable")}, ok: true, after: &omVersion{out: "om version " + sha + "\n"}, ran: rebuilt},
		{name: "refuses a version that is not 40 hex digits", live: "1.2.3", want: "40 lowercase hex digits", first: omVersion{out: "om version 0.9.9\n"}, ran: []string{"om version", "om version"}},
		{name: "refuses a version with uppercase hex", live: strings.ToUpper(sha), want: "40 lowercase hex digits", first: omVersion{out: "om version 0.9.9\n"}, ran: []string{"om version", "om version"}},
		{name: "refuses a fetch error", live: sha, fail: "fetch", want: "om rebuild: fetch", first: omVersion{out: "om version 0.9.9\n"}, err: true, ran: []string{"om version", "om version", fetch}},
		{name: "refuses a checkout nonzero exit", live: sha, fail: "checkout", want: "om rebuild: checkout exited 1", first: omVersion{out: "om version 0.9.9\n"}, exit: 1, ran: []string{"om version", "om version", fetch, checkout}},
		{name: "refuses a build error", live: sha, fail: "build", want: "om rebuild: build", first: omVersion{out: "om version 0.9.9\n"}, err: true, ran: []string{"om version", "om version", fetch, checkout, build}},
		{name: "refuses a version still different after the build", live: sha, want: "differs from live om", first: omVersion{out: "om version 0.9.9\n"}, after: &omVersion{out: "om version 0.9.9\n"}, ran: rebuilt},
		{name: "refuses a harness om still silent after the build", live: sha, want: "harness om version", first: omVersion{out: "om version 0.9.9\n"}, after: &omVersion{err: errors.New("not executable")}, ran: rebuilt},
	} {
		t.Run("om-src "+tc.name+" before any review", func(t *testing.T) {
			t.Parallel()
			h := newMonthlyHarness(t)
			h.mixedManifest(1, 1)
			src := filepath.Join(h.dir, "om-src")
			h.versions[h.liveOM()] = omVersion{out: "om version " + tc.live + "\n"}
			h.versions["om"] = tc.first
			base := h.fake.Handler
			h.fake.Handler = func(c execx.Call) (execx.Output, error) {
				if c.Dir != src || len(c.Args) == 0 {
					return base(c)
				}
				if tc.after != nil && c.Name == "go" && c.Args[0] == "build" {
					h.versions["om"] = *tc.after
				}
				if c.Args[0] == tc.fail {
					if tc.err {
						return execx.Output{}, errors.New("step broke")
					}
					return execx.Output{Exit: tc.exit}, nil
				}
				if c.Name == "go" && c.Args[0] == "build" {
					return execx.Output{}, nil
				}
				return base(c)
			}
			h.expect(t, h.monthlyArgs("--rebase", "--om-src", src, "--repeats", "1"), tc.ok, tc.want)
			var got []string
			for _, c := range h.calls() {
				switch {
				case c.Dir == src:
					got = append(got, c.Name+" "+strings.Join(c.Args, " "))
				case (c.Name == "om" || c.Name == h.liveOM()) && len(c.Args) > 0 && c.Args[0] == "version":
					got = append(got, "om version")
				}
			}
			if !reflect.DeepEqual(got, tc.ran) {
				t.Errorf("calls = %q, want %q", got, tc.ran)
			}
			if !tc.ok {
				checkEscalate(t, h)
				if _, err := os.Stat(h.baselinePath()); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s wrote the baseline: %v", tc.name, err)
				}
			}
			if n := len(h.reviewArgs); (n == 2) != tc.ok {
				t.Errorf("%d reviews for %s, want 2 only on success", n, tc.name)
			}
		})
	}
	t.Run("escalation deadline expires and stderr keeps the run's reason", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.write(h.manifestPath(), "{")
		b := h.blockCalls(func(name string, _ []string) bool { return name == "gt" })
		h.expect(t, h.monthlyArgs("--rebase"), false, "monthly: invalid run: corpus:")
		if !strings.Contains(h.stderr.String(), "monthly: escalate timed out after ") {
			t.Errorf("stderr %q does not say the escalation timed out", h.stderr.String())
		}
		if len(b.blocked) != 1 || len(b.blocked[0].Args) == 0 || b.blocked[0].Args[0] != "escalate" {
			t.Errorf("blocked gt calls = %v; want one escalate", b.blocked)
		}
	})
	t.Run("om-src rebuild deadline expires on a hanging fetch and escalates on the run context", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		src := filepath.Join(h.dir, "om-src")
		h.versions[h.liveOM()] = omVersion{out: "om version " + sha + "\n"}
		h.versions["om"] = omVersion{out: "om version 0.9.9\n"}
		guard, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		blocked := &fetchBlockExec{Exec: h.fake, guard: guard}
		h.d.X = blocked
		h.d.RebuildTimeout = time.Nanosecond
		h.expect(t, h.monthlyArgs("--rebase", "--om-src", src), false, "om rebuild: fetch: context deadline exceeded")
		checkEscalate(t, h)
		if !blocked.gtCalled || blocked.gtErr != nil {
			t.Errorf("gt escalate called=%v with context err %v; want one call on an unexpired context", blocked.gtCalled, blocked.gtErr)
		}
		if len(h.reviewArgs) != 0 {
			t.Errorf("%d reviews ran after the rebuild deadline", len(h.reviewArgs))
		}
		if _, err := os.Stat(h.baselinePath()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expired rebuild wrote the baseline: %v", err)
		}
	})
	for _, tc := range []struct {
		name string
		set  func(h *harness)
		want string
	}{
		{"stored results with no run.json", func(*harness) {}, "has stored results but no run.json entry"},
		{"entry with another om version", func(h *harness) {
			e := h.sonnetEntry()
			e.OmVersion = "9.9.9"
			h.storeRunEntry(e)
		}, "has stored results but no run.json entry"},
		{"entry with another backend", func(h *harness) {
			e := h.sonnetEntry()
			e.Backend = []string{"/other/claude", "-p"}
			h.storeRunEntry(e)
		}, "has stored results but no run.json entry"},
		{"unreadable run.json", func(h *harness) {
			h.write(filepath.Join(h.resultsRoot(), "2026-10-11", results.RunFile), "{not json")
		}, "run record:"},
		{"unreadable stored result", func(h *harness) {
			h.write(filepath.Join(h.resultsRoot(), "2026-10-11", "sonnet", "s1.json"), "{")
		}, "case s1:"},
		{"unreadable run.json with nothing stored", func(h *harness) {
			if err := os.RemoveAll(filepath.Join(h.resultsRoot(), "2026-10-11")); err != nil {
				h.t.Fatal(err)
			}
			h.write(filepath.Join(h.resultsRoot(), "2026-10-11", results.RunFile), "{not json")
		}, "run record:"},
	} {
		t.Run(tc.name+" escalates once before any review", func(t *testing.T) {
			t.Parallel()
			h := newMonthlyHarness(t)
			h.mixedManifest(1, 1)
			h.oldBaseline(0, 0)
			h.storeResultBare("s1", "sonnet")
			h.storeResultBare("u1", "sonnet")
			tc.set(h.harness)
			dir := filepath.Join(h.resultsRoot(), "2026-10-11")
			rj := filepath.Join(dir, results.RunFile)
			beforeBase := h.baselineBytes()
			beforeRun, beforeErr := os.ReadFile(rj)
			h.expect(t, h.monthlyArgs(), false, tc.want)
			if !strings.Contains(h.stderr.String(), "move "+dir+" aside") {
				t.Errorf("stderr %q does not tell the operator to move %s aside", h.stderr.String(), dir)
			}
			checkEscalate(t, h)
			if len(h.reviewArgs) != 0 {
				t.Fatalf("%d reviews ran for %s", len(h.reviewArgs), tc.name)
			}
			if after := h.baselineBytes(); !bytes.Equal(beforeBase, after) {
				t.Fatalf("baseline changed for %s: %s", tc.name, after)
			}
			afterRun, afterErr := os.ReadFile(rj)
			if (beforeErr == nil) != (afterErr == nil) || !bytes.Equal(beforeRun, afterRun) {
				t.Fatalf("run.json changed for %s: %q -> %q", tc.name, beforeRun, afterRun)
			}
		})
	}
	t.Run("matching entry resumes without re-reviewing the stored case", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.storeResult("s1", "sonnet")
		h.expect(t, h.monthlyArgs("--rebase", "--repeats", "1"), true, "")
		if len(h.reviewArgs) != 1 {
			t.Fatalf("%d reviews, want only the unstored case", len(h.reviewArgs))
		}
		rs, err := results.Read(filepath.Join(h.resultsRoot(), "2026-10-11", "sonnet"))
		if err != nil || len(rs) != 2 {
			t.Fatalf("sonnet results = %d, %v; want 2", len(rs), err)
		}
		for _, r := range rs {
			if r.CaseID == "s1" && r.Verdict.Score != 0.5 {
				t.Errorf("stored case s1 was re-reviewed: score %v", r.Verdict.Score)
			}
		}
	})
	t.Run("fresh run writes run.json before the first review", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		base := h.fake.Handler
		h.fake.Handler = func(c execx.Call) (execx.Output, error) {
			if c.Name == "om" && len(c.Args) > 0 && c.Args[0] != "version" {
				rec, found, err := results.ReadRun(h.resultsRoot(), "2026-10-11")
				if err != nil || !found || len(rec.Arms) != 1 || rec.Arms[0].Name != "sonnet" {
					t.Errorf("review ran before run.json recorded sonnet: %+v, found %v, err %v", rec, found, err)
				}
			}
			return base(c)
		}
		h.expect(t, h.monthlyArgs("--rebase"), true, "")
		rec, found, err := results.ReadRun(h.resultsRoot(), "2026-10-11")
		if err != nil || !found || len(rec.Arms) != 1 {
			t.Fatalf("run.json = %+v, found %v, err %v; want the sonnet entry", rec, found, err)
		}
		if want := h.sonnetEntry(); !reflect.DeepEqual(rec.Arms[0], want) {
			t.Errorf("run.json entry = %+v, want %+v", rec.Arms[0], want)
		}
	})
	t.Run("three repeats store three result sets", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.expect(t, h.monthlyArgs("--rebase"), true, "")
		date := filepath.Join(h.resultsRoot(), "2026-10-11")
		for _, rc := range []struct{ root, date string }{{h.resultsRoot(), "2026-10-11"}, {filepath.Join(date, "repeat"), "2"}, {filepath.Join(date, "repeat"), "3"}} {
			dir := filepath.Join(rc.root, rc.date, "sonnet")
			if rs, err := results.Read(dir); err != nil || len(rs) != 2 {
				t.Fatalf("%s: %d results, %v; want 2", dir, len(rs), err)
			}
			if rec, found, err := results.ReadRun(rc.root, rc.date); err != nil || !found || len(rec.Arms) != 1 || rec.Arms[0].Name != "sonnet" {
				t.Fatalf("run.json %s/%s = %+v, found %v, err %v", rc.root, rc.date, rec, found, err)
			}
		}
	})
	t.Run("fake verdicts that differ by repeat give the mean rate", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.write(h.cfg, strings.Replace(evalConfigJSON, `"parallel": 2`, `"parallel": 1`, 1))
		base, n := h.fake.Handler, 0
		h.fake.Handler = func(c execx.Call) (execx.Output, error) {
			if c.Name == "om" && len(c.Args) > 0 && c.Args[0] != "version" {
				if n++; n == 3 || n == 5 {
					return execx.Output{Stdout: []byte(`{"score":0.3,"verdict":"request_changes","findings":[{"id":"f","severity":"major","path":"pkg/x.go","line":4,"title":"t"}]}`)}, nil
				}
				if n == 6 {
					return execx.Output{Stdout: []byte(`{"score":0.3,"verdict":"request_changes","findings":[]}`)}, nil
				}
			}
			return base(c)
		}
		h.expect(t, h.monthlyArgs("--rebase"), true, "")
		if !strings.Contains(h.stdout.String(), "monthly: strict recall 0.667, false-reject 0.333, seeded-blocked 0.667") {
			t.Fatalf("stdout %q lacks the mean rates", h.stdout.String())
		}
		b, err := os.ReadFile(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md"))
		if err != nil {
			t.Fatal(err)
		}
		md := string(b)
		want := "## Monthly rates over 3 reviews per case\n\nThe tables above are repeat 1 only.\n\n" +
			"- repeat 1: strict recall 0.000, false-reject 0.000, seeded-blocked 0.000\n- repeat 2: strict recall 1.000, false-reject 0.000, seeded-blocked 1.000\n- repeat 3: strict recall 1.000, false-reject 1.000, seeded-blocked 1.000\n- mean: strict recall 0.667, false-reject 0.333, seeded-blocked 0.667\n"
		if !strings.Contains(md, want) || strings.Index(md, want) > strings.Index(md, "Limit: om adds") {
			t.Errorf("summary.md lacks the rates before the limit:\n%s", md)
		}
	})
	t.Run("a 1-repeat baseline is refused with no review run", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.write(h.baselinePath(), `{"date":"2026-09-01","arm":"sonnet","threshold":0.6,"recall_strict":0.9,"false_reject_rate":0,"seeded_blocked_rate":0}`)
		h.expect(t, h.monthlyArgs(), false, "--rebase")
		checkEscalate(t, h)
		if msg := h.stderr.String(); !strings.Contains(msg, "1 reviews per case") || !strings.Contains(msg, "uses 3") {
			t.Errorf("stderr %q does not name both repeat counts", msg)
		}
		if len(h.reviewArgs) != 0 {
			t.Fatalf("%d reviews ran for a 1-repeat baseline", len(h.reviewArgs))
		}
	})
	t.Run("--repeats 0 is refused", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		h.expect(t, h.monthlyArgs("--repeats", "0"), false, "--repeats must be at least 1")
		checkEscalate(t, h)
		if len(h.reviewArgs) != 0 {
			t.Fatalf("%d reviews ran with --repeats 0", len(h.reviewArgs))
		}
	})
	t.Run("the plist carries --repeats 3", func(t *testing.T) {
		t.Parallel()
		h := newMonthlyHarness(t)
		h.d.Getenv = func(k string) string { return map[string]string{"HOME": h.dir, "PATH": "/usr/bin"}[k] }
		h.expect(t, h.monthlyArgs("--print-plist"), true, "")
		vals := plistStrings(t, h.stdout.String())
		if i := slices.Index(vals, "--repeats"); i < 0 || i+1 >= len(vals) || vals[i+1] != "3" {
			t.Fatalf("plist strings %q lack --repeats 3", vals)
		}
	})
}

func TestMonthlyLocatedInMutatedFunction(t *testing.T) {
	t.Parallel()
	const req = `{"score":0.3,"verdict":"request_changes","findings":[{"id":"f","severity":"major","path":"pkg/x.go","line":10,"title":"t"}]}`
	for _, tc := range []struct {
		setup func(h *monthlyHarness)
		args  []string
		want  [2]string
	}{
		{func(h *monthlyHarness) { h.omOut = req }, []string{"--rebase"}, [2]string{"\n## Located in the mutated function\n\n- sonnet: 1.000 (1/1)\n\n## Known limits", "- mean located in the mutated function: 1.000"}},
		{func(h *monthlyHarness) { h.storeResult("s1", "sonnet"); h.storeResult("u1", "sonnet") },
			[]string{"--rebase", "--repeats=1"}, [2]string{"- sonnet: n/a\n\n## Known limits", "- mean located in the mutated function: n/a"}},
	} {
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		tc.setup(h)
		h.expect(t, h.monthlyArgs(tc.args...), true, "")
		b, err := os.ReadFile(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md"))
		if err != nil {
			t.Fatal(err)
		}
		if md := string(b); !strings.Contains(md, tc.want[0]) || !strings.Contains(md, tc.want[1]) {
			t.Errorf("summary lacks %v:\n%s", tc.want, md)
		}
	}
}

func TestMonthlyLandingRule(t *testing.T) {
	t.Parallel()
	const majorApprove = `{"score":0.9,"verdict":"approve","findings":[{"id":"f","severity":"major","path":"pkg/x.go","line":10,"title":"t"}]}`
	for _, tc := range []struct {
		omOut                 string
		wantSection, wantMean string
	}{
		{majorApprove, "- sonnet: seeded blocked 1.000 (1/1), false-reject 1.000 (1/1)", "- mean at the landing rule: seeded blocked 1.000, false-reject 1.000"},
		{"", "- sonnet: seeded blocked 0.000 (0/1), false-reject 0.000 (0/1)", "- mean at the landing rule: seeded blocked 0.000, false-reject 0.000"},
	} {
		h := newMonthlyHarness(t)
		h.mixedManifest(1, 1)
		if tc.omOut != "" {
			h.omOut = tc.omOut
		}
		h.expect(t, h.monthlyArgs("--rebase", "--repeats=1"), true, "")
		b, err := os.ReadFile(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md"))
		if err != nil {
			t.Fatal(err)
		}
		md := string(b)
		sec := "\n## At the landing rule\n\n" + tc.wantSection + "\n\n## Located in the mutated function\n"
		if !strings.Contains(md, sec) || strings.Index(md, "## At the landing rule") > strings.Index(md, "## Known limits") {
			t.Errorf("summary lacks the landing-rule section before Known limits:\n%s", md)
		}
		if !strings.Contains(md, "\n"+tc.wantMean+"\n") {
			t.Errorf("summary lacks %q:\n%s", tc.wantMean, md)
		}
	}
}
