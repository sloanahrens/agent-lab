package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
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

// storeResult stores an ok result for id under the baseline arm's directory
// labeled with arm, so the runner skips id and the summary counts it under arm.
func (h *harness) storeResult(id, arm string) {
	h.t.Helper()
	r := results.Result{CaseID: id, Arm: arm, Status: results.StatusOK, WallMS: 1, Verdict: results.Verdict{Score: 0.5, Verdict: results.VerdictApprove}}
	if err := results.Write(filepath.Join(h.resultsRoot(), "2026-10-11", "sonnet"), r, true); err != nil {
		h.t.Fatal(err)
	}
}

// failU1 makes the fake git fail to add the checkout of case u1.
func (h *harness) failU1() {
	h.fake.Handler = func(c execx.Call) (execx.Output, error) {
		if c.Name == "gt" {
			return execx.Output{}, nil
		}
		if c.Name == "git" && len(c.Args) > 2 && c.Args[2] == "worktree" && strings.HasSuffix(c.Args[len(c.Args)-2], "/u1") {
			return execx.Output{}, errors.New("worktree broke")
		}
		return h.handle(c)
	}
}

// failGt makes the fake gt fail with err or a nonzero exit.
func (h *harness) failGt(err error, out execx.Output) {
	h.fake.Handler = func(c execx.Call) (execx.Output, error) {
		if c.Name == "gt" {
			return out, err
		}
		return h.handle(c)
	}
}

// checkEscalate asserts the run raised exactly one HIGH escalation whose
// message carries the rates and results directory.
func checkEscalate(t *testing.T, h *harness) {
	t.Helper()
	var n int
	for _, c := range h.fake.Calls() {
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
		{"runner fails", nil, func(h *harness) { h.mixedManifest(1, 1); h.failU1() }, "runner failed"},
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			base := h.fake.Handler
			h.fake.Handler = func(c execx.Call) (execx.Output, error) {
				if c.Name == "gt" {
					return execx.Output{}, nil
				}
				return base(c)
			}
			if tc.setup == nil {
				h.mixedManifest(1, 1)
			} else {
				tc.setup(h)
			}
			args := append([]string{"monthly", "--config", h.cfg, "--manifest", h.manifestPath(), "--repo", "/repo", "--results", h.resultsRoot()}, tc.extra...)
			code := h.eval(args...)
			ok := tc.want == ""
			if (code == 0) != ok || (tc.want != "" && !strings.Contains(h.stderr.String(), tc.want)) {
				t.Fatalf("exit %d stderr %q; want ok=%v containing %q", code, h.stderr.String(), ok, tc.want)
			}
			if !ok {
				checkEscalate(t, h)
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
}
