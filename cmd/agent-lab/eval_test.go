package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

const evalSrc = `package x

func f(a, b int) bool {
	if a == b {
		return true
	}
	if a < b {
		return false
	}
	return a > 3
}
`

const evalFile = "pkg/x.go"

const approveJSON = `{"score":0.92,"verdict":"approve","summary":"ok","findings":[]}`

const evalConfigJSON = `{
  "arms": [
    {"name": "sonnet", "model": "sonnet", "backend": ["~/bin/claude", "-p", "--model", "sonnet"]},
    {"name": "flash",  "model": "deepseek-flash", "backend": ["~/bin/flash", "-p"]}
  ],
  "baseline": "sonnet",
  "tolerance_lines": 3,
  "bar": {"recall_margin": 0.10, "false_reject_margin": 0.05, "stay_recall_gap": 0.20, "stay_false_reject_gap": 0.10, "max_timeout_rate": 0.05},
  "parallel": 2,
  "om_bin": "om",
  "om_depth": "standard",
  "om_threshold": 0.6,
  "om_timeout_sec": 300,
  "verify_timeout_sec": 600,
  "verify_cmd": ["make", "gate-test"],
  "seeded": 2,
  "unmodified": 2,
  "min_go_added": 3,
  "seed": 7
}`

// harness fakes git, go, make and om for the eval commands.
type harness struct {
	t              *testing.T
	dir            string
	cfg            string
	ledger         string
	stdout, stderr bytes.Buffer
	fake           *execx.Fake
	verify         *execx.Fake
	d              evalDeps

	mu         sync.Mutex
	omOut      string
	makeEnv    [][]string
	reviewArgs [][]string
	reviewEnv  [][]string
	worktrees  int
	verifyExit int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, dir: t.TempDir(), omOut: approveJSON}
	h.cfg = filepath.Join(h.dir, "eval.json")
	h.write(h.cfg, evalConfigJSON)
	h.ledger = filepath.Join(h.dir, "ledger.jsonl")
	var rows []string
	for i := 1; i <= 6; i++ {
		rows = append(rows, fmt.Sprintf(`{"bead":"b%d","rig":"gastown","landed_commit":"%040x","gate_result":"pass (ci)","om_verdict":"approve","landed_at":"2026-0%d-05T00:00:00Z"}`, i, 0xabc000+i, i))
	}
	h.write(h.ledger, strings.Join(rows, "\n")+"\n")
	h.fake = &execx.Fake{Handler: h.handle}
	h.verify = &execx.Fake{Handler: h.handleVerify}
	h.d = evalDeps{
		X:      h.fake,
		Now:    func() time.Time { return time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC) },
		Stdout: &h.stdout, Stderr: &h.stderr,
		Getenv: func(string) string { return "" },
		Home:   "/home/tester",
		Commit: "abc123",
	}
	h.d.VerifyX = h.verify
	return h
}

func (h *harness) write(path, s string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) handle(c execx.Call) (execx.Output, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch c.Name {
	case "go":
		switch strings.Join(c.Args, " ") {
		case "env GOCACHE":
			return execx.Output{Stdout: []byte("/fake/gocache\n")}, nil
		case "env GOMODCACHE":
			return execx.Output{Stdout: []byte("/fake/gomod\n")}, nil
		}
	case "om":
		if c.Args[0] == "version" {
			return execx.Output{Stdout: []byte("om version 0.9.9\n")}, nil
		}
		h.reviewArgs = append(h.reviewArgs, c.Args)
		h.reviewEnv = append(h.reviewEnv, c.Env)
		return execx.Output{Stdout: []byte(h.omOut)}, nil
	case "git":
		a := c.Args // -C dir verb ...
		switch a[2] {
		case "rev-parse":
			return execx.Output{Stdout: []byte("b" + strings.TrimSuffix(a[3], "^1")[1:] + "\n")}, nil
		case "diff":
			if a[3] == "--numstat" {
				return execx.Output{Stdout: []byte("5\t0\t" + evalFile + "\n")}, nil
			}
			return execx.Output{Stdout: []byte("@@ -0,0 +1,11 @@\n")}, nil
		case "show":
			return execx.Output{Stdout: []byte(evalSrc)}, nil
		case "worktree":
			switch a[3] {
			case "add":
				h.worktrees++
				p := a[len(a)-2]
				if err := os.MkdirAll(filepath.Join(p, "pkg"), 0o755); err != nil {
					return execx.Output{}, err
				}
				return execx.Output{}, os.WriteFile(filepath.Join(p, evalFile), []byte(evalSrc), 0o644)
			case "remove":
				return execx.Output{}, os.RemoveAll(a[len(a)-1])
			}
		}
		return execx.Output{}, nil
	}
	return execx.Output{}, fmt.Errorf("unexpected command %s", c.Line())
}

// handleVerify is the fake VerifyX: the corpus verify command (make) runs here.
func (h *harness) handleVerify(c execx.Call) (execx.Output, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.makeEnv = append(h.makeEnv, c.Env)
	return execx.Output{Exit: h.verifyExit}, nil
}

func (h *harness) eval(args ...string) int {
	h.stdout.Reset()
	h.stderr.Reset()
	return runEval(args, h.d)
}

func (h *harness) manifestPath() string { return filepath.Join(h.dir, "manifest.json") }
func (h *harness) progressPath() string { return h.manifestPath() + ".progress.jsonl" }
func (h *harness) resultsRoot() string  { return filepath.Join(h.dir, "results") }

// unmodifiedManifest saves a manifest of n unmodified cases and returns it.
func (h *harness) unmodifiedManifest(n int) corpus.Manifest {
	h.t.Helper()
	m := corpus.Manifest{Version: corpus.ManifestVersion, Seed: 1, Repo: "gastown", LedgerSHA256: strings.Repeat("a", 64)}
	for i := 1; i <= n; i++ {
		l := fmt.Sprintf("%040x", 0xabc000+i)
		m.Cases = append(m.Cases, corpus.Case{ID: fmt.Sprintf("b%d-unmodified", i), Rig: "gastown", Bead: fmt.Sprintf("b%d", i),
			Base: "b" + l[1:], Landed: l, Kind: corpus.Unmodified, Recorded: "approve"})
	}
	if err := corpus.Save(h.manifestPath(), m); err != nil {
		h.t.Fatal(err)
	}
	return m
}

func (h *harness) runArgs(extra ...string) []string {
	return append([]string{"om-review", "run", "--config", h.cfg, "--manifest", h.manifestPath(), "--results", h.resultsRoot(),
		"--repo", "/repo", "--scratch", filepath.Join(h.dir, "scratch")}, extra...)
}

func (h *harness) corpusArgs(extra ...string) []string {
	return append([]string{"om-review", "corpus", "--config", h.cfg, "--repo", "/repo", "--ledger", h.ledger,
		"--out", h.manifestPath(), "--scratch", filepath.Join(h.dir, "scratch")}, extra...)
}

func TestEvalUsageErrors(t *testing.T) {
	h := newHarness(t)
	for name, args := range map[string][]string{
		"none":             {},
		"no suite":         {"nope"},
		"suite only":       {"om-review"},
		"unknown sub":      {"om-review", "bogus"},
		"corpus no repo":   {"om-review", "corpus", "--config", h.cfg, "--ledger", h.ledger},
		"corpus no ledger": {"om-review", "corpus", "--config", h.cfg, "--repo", "/repo"},
		"run no repo":      {"om-review", "run", "--config", h.cfg, "--manifest", h.manifestPath()},
		"bad flag":         {"om-review", "report", "--wat"},
		"bad config":       {"om-review", "report", "--config", filepath.Join(h.dir, "missing.json")},
		"corpus bad cfg":   {"om-review", "corpus", "--config", filepath.Join(h.dir, "missing.json"), "--repo", "/r", "--ledger", h.ledger},
	} {
		if code := h.eval(args...); code != 2 {
			t.Errorf("%s: exit %d, want 2 (stderr %q)", name, code, h.stderr.String())
		}
		if name != "bad flag" && !strings.Contains(h.stderr.String(), "agent-lab: ") && !strings.Contains(h.stderr.String(), "usage") {
			t.Errorf("%s: stderr %q lacks prefix", name, h.stderr.String())
		}
	}
	if n := len(h.fake.Calls()); n != 0 {
		t.Fatalf("usage errors ran %d commands", n)
	}
	if code := h.eval("om-review", "jobcheck"); code != 2 || !strings.Contains(h.stderr.String(), evalUsage) || !strings.Contains(evalUsage, "jobcheck") {
		t.Fatalf("jobcheck usage: exit %d stderr %q", code, h.stderr.String())
	}
}

// jobCheckGood is a manifest CheckJobManifest accepts: the image is a digest
// and sits on line 6. jobCheckBad makes the same image a tag.
const (
	jobCheckDigest = "registry.example.com/team/app@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	jobCheckHead   = "kind: Job\nspec:\n  template:\n    spec:\n      containers:\n        - image: "
	jobCheckGood   = jobCheckHead + jobCheckDigest + "\n"
	jobCheckBad    = jobCheckHead + "registry.example.com/team/app:latest\n"
)

func TestEvalJobCheck(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	good := filepath.Join(h.dir, "good.yaml")
	good2 := filepath.Join(h.dir, "good2.yaml")
	bad := filepath.Join(h.dir, "bad.yaml")
	missing := filepath.Join(h.dir, "missing.yaml")
	h.write(good, jobCheckGood)
	h.write(good2, jobCheckGood)
	h.write(bad, jobCheckBad)

	rows := []struct {
		name   string
		args   []string
		want   int
		stdout []string
		stderr string
	}{
		{
			name: "passing then refusing in argument order", args: []string{"om-review", "jobcheck", good, bad}, want: 2,
			stdout: []string{"ok " + good, bad + ": corpus: manifest line 6:"},
		},
		{
			name: "all passing exits zero", args: []string{"om-review", "jobcheck", good, good2}, want: 0,
			stdout: []string{"ok " + good, "ok " + good2},
		},
		{
			name: "no file prints usage", args: []string{"om-review", "jobcheck"}, want: 2,
			stderr: evalUsage,
		},
		{
			name: "unreadable file is named and the rest are checked", args: []string{"om-review", "jobcheck", missing, good}, want: 2,
			stdout: []string{missing + ": cannot read:", "ok " + good},
		},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			if code := h.eval(r.args...); code != r.want {
				t.Fatalf("exit %d, want %d; stdout %q stderr %q", code, r.want, h.stdout.String(), h.stderr.String())
			}
			if r.stderr != "" && !strings.Contains(h.stderr.String(), r.stderr) {
				t.Fatalf("stderr %q lacks %q", h.stderr.String(), r.stderr)
			}
			pos := -1
			for _, want := range r.stdout {
				i := strings.Index(h.stdout.String(), want)
				if i < 0 {
					t.Fatalf("stdout %q lacks %q", h.stdout.String(), want)
				}
				if i <= pos {
					t.Fatalf("stdout %q has %q out of order", h.stdout.String(), want)
				}
				pos = i
			}
		})
	}
	if n := len(h.fake.Calls()); n != 0 {
		t.Fatalf("jobcheck ran %d commands", n)
	}
}

func TestEvalRepoFromEnv(t *testing.T) {
	h := newHarness(t)
	h.d.Getenv = func(k string) string {
		return map[string]string{"AGENT_LAB_EVAL_REPO": "/repo", "AGENT_LAB_EVAL_LEDGER": h.ledger}[k]
	}
	code := h.eval("om-review", "corpus", "--config", h.cfg, "--out", h.manifestPath())
	if code != 2 || !strings.Contains(h.stdout.String(), "--yes") || strings.Contains(h.stderr.String(), "required") {
		t.Fatalf("exit %d stdout %q stderr %q", code, h.stdout.String(), h.stderr.String())
	}
}

func TestCorpusRefusesWithoutYes(t *testing.T) {
	h := newHarness(t)
	if code := h.eval(h.corpusArgs()...); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.stdout.String(), "--yes") {
		t.Fatalf("stdout %q does not say how to proceed", h.stdout.String())
	}
	if _, err := os.Stat(h.manifestPath()); err == nil {
		t.Fatal("manifest written without --yes")
	}
	if n := len(h.fake.Calls()); n != 0 {
		t.Fatalf("ran %d commands without --yes", n)
	}
}

func TestCorpusYesBuildsManifest(t *testing.T) {
	h := newHarness(t)
	if code := h.eval(h.corpusArgs("--yes")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	m, err := corpus.Load(h.manifestPath())
	if err != nil {
		t.Fatal(err)
	}
	if s, u := m.Counts(); s != 2 || u != 2 || m.Repo != "gastown" || m.Seed != 7 {
		t.Fatalf("manifest %d/%d %+v", s, u, m)
	}
	if !strings.Contains(h.stdout.String(), "2 seeded") {
		t.Fatalf("stdout %q", h.stdout.String())
	}
	if len(h.makeEnv) == 0 {
		t.Fatal("verify never ran")
	}
	env := strings.Join(h.makeEnv[0], " ")
	if !strings.Contains(env, "GOCACHE=/fake/gocache") || !strings.Contains(env, "GOMODCACHE=/fake/gomod") || !strings.Contains(env, "HOME=") {
		t.Fatalf("verify env %q", env)
	}
	for _, e := range h.makeEnv[0] {
		if home, ok := strings.CutPrefix(e, "HOME="); ok {
			if _, err := os.Stat(home); err == nil {
				t.Fatalf("throwaway home %s not removed", home)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(h.dir, "scratch", "b1-seeded")); err == nil {
		t.Fatal("checkout left behind")
	}
}

func TestCorpusPassesVerifyXToBuild(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if code := h.eval(h.corpusArgs("--yes")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	// A verify that reached the git fake would fail on make and the exit would be 2.
	if len(h.verify.Calls()) == 0 {
		t.Fatal("verify never ran on VerifyX")
	}
}

func TestCorpusPassesMaxPerOpToBuild(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// Every landing shows a file with one mutation operation (inverting the
	// only if condition), so max_per_op 1 admits only one seeded case and
	// Build reports that it fell short: the cap reached Build.
	const oneOp = "package x\n\nfunc f(a, b int) bool {\n\tif a == b {\n\t\treturn true\n\t}\n\treturn false\n}\n"
	h.write(h.cfg, strings.Replace(evalConfigJSON, `"seed": 7`, `"seed": 7, "max_per_op": 1`, 1))
	h.fake.Handler = func(c execx.Call) (execx.Output, error) {
		if c.Name == "git" && len(c.Args) > 2 && c.Args[2] == "show" {
			return execx.Output{Stdout: []byte(oneOp)}, nil
		}
		return h.handle(c)
	}
	if code := h.eval(h.corpusArgs("--yes")...); code != 2 {
		t.Fatalf("exit %d, want 2; stderr %s", code, h.stderr.String())
	}
	if got := h.stderr.String(); !strings.Contains(got, "only 1 of 2 seeded") {
		t.Fatalf("stderr %q lacks the only-N-of-M seeded error", got)
	}
}

func TestCorpusSkipOpsReachBuild(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	const oneOp = "package x\n\nfunc f(a, b int) bool {\n\tif a == b {\n\t\treturn true\n\t}\n\treturn false\n}\n"
	h.write(h.cfg, strings.Replace(evalConfigJSON, `"seed": 7`, `"seed": 7, "skip_ops": ["invert-cond"]`, 1))
	h.fake.Handler = func(c execx.Call) (execx.Output, error) {
		if c.Name == "git" && len(c.Args) > 2 && c.Args[2] == "show" {
			return execx.Output{Stdout: []byte(oneOp)}, nil
		}
		return h.handle(c)
	}
	if code := h.eval(h.corpusArgs("--yes")...); code != 2 {
		t.Fatalf("exit %d, want 2; stderr %s", code, h.stderr.String())
	}
	if got := h.stderr.String(); !strings.Contains(got, "only 0 of 2 seeded") {
		t.Fatalf("stderr %q lacks the skip_ops drop count", got)
	}
}

func TestSpareReachesBuild(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// seeded 2 with spare 2 selects 4 landings; every verify fails, so Build
	// reports how many it selected: without the config's spare it selects 3.
	h.write(h.cfg, strings.Replace(evalConfigJSON, `"seed": 7`, `"seed": 7, "spare": 2`, 1))
	h.verifyExit = 1
	if code := h.eval(h.corpusArgs("--yes")...); code != 2 {
		t.Fatalf("exit %d, want 2; stderr %s", code, h.stderr.String())
	}
	if got := h.stderr.String(); !strings.Contains(got, "using all 4 selected landings") {
		t.Fatalf("stderr %q lacks the 4-landing selection the config's spare asks for", got)
	}
}

func TestCorpusSuccessSavesManifestAndRemovesProgress(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if code := h.eval(h.corpusArgs("--yes")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	if _, err := corpus.Load(h.manifestPath()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.progressPath()); !os.IsNotExist(err) {
		t.Fatalf("progress file after a saved manifest: %v", err)
	}
}

func TestCorpusFailedBuildKeepsProgressWritesNoManifest(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// Every verify exits 1, so each landing is dropped with its decision recorded and Build errors.
	h.verifyExit = 1
	if code := h.eval(h.corpusArgs("--yes")...); code != 2 {
		t.Fatalf("exit %d, want 2; stderr %s", code, h.stderr.String())
	}
	if _, err := os.Stat(h.progressPath()); err != nil {
		t.Fatalf("progress file after a failed build: %v", err)
	}
	if _, err := os.Stat(h.manifestPath()); !os.IsNotExist(err) {
		t.Fatalf("manifest after a failed build: %v", err)
	}
}

func TestCorpusFailedRemoveAfterSaveNamesFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.d.Remove = func(string) error { return fmt.Errorf("permission denied") }
	if code := h.eval(h.corpusArgs("--yes")...); code != 2 {
		t.Fatalf("exit %d, want 2; stderr %s", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), h.progressPath()) {
		t.Fatalf("stderr %q does not name %s", h.stderr.String(), h.progressPath())
	}
	if _, err := corpus.Load(h.manifestPath()); err != nil {
		t.Fatalf("manifest not saved before the failed removal: %v", err)
	}
}

func TestCorpusSeedFlagOverridesConfig(t *testing.T) {
	h := newHarness(t)
	if code := h.eval(h.corpusArgs("--yes", "--seed", "99")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	m, _ := corpus.Load(h.manifestPath())
	if m.Seed != 99 {
		t.Fatalf("seed %d", m.Seed)
	}
}

func TestRunRefusesWithoutYes(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(3)
	if code := h.eval(h.runArgs()...); code != 2 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	for _, want := range []string{"3 cases", "2 arms", "6 reviews", "Pro Max", "--yes"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan output lacks %q:\n%s", want, out)
		}
	}
	if n := len(h.fake.Calls()); n != 0 {
		t.Fatalf("ran %d commands without --yes", n)
	}
	if _, err := os.Stat(h.resultsRoot()); err == nil {
		t.Fatal("results written without --yes")
	}
}

func TestRunHappyPathAndResume(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(3)
	if code := h.eval(h.runArgs("--yes")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "ran 6") {
		t.Fatalf("stdout %q", h.stdout.String())
	}
	date := "2026-10-11"
	for _, arm := range []string{"sonnet", "flash"} {
		rs, err := results.Read(filepath.Join(h.resultsRoot(), date, arm))
		if err != nil || len(rs) != 3 {
			t.Fatalf("%s: %d results, %v", arm, len(rs), err)
		}
		if rs[0].OmVersion != "0.9.9" || rs[0].Verdict.Verdict != "approve" {
			t.Fatalf("%s result %+v", arm, rs[0])
		}
	}
	// Review args: the arm's backend, ~ expanded against Home, one element per flag.
	var sawSonnet bool
	for _, a := range h.reviewArgs {
		line := strings.Join(a, " ")
		if strings.Contains(line, "--backend /home/tester/bin/claude --backend -p --backend --model --backend sonnet") {
			sawSonnet = true
		}
	}
	if !sawSonnet {
		t.Fatalf("no sonnet review args: %v", h.reviewArgs[0])
	}
	for _, e := range h.reviewEnv {
		dir, ok := strings.CutPrefix(e[0], "XDG_CONFIG_HOME=")
		if !ok {
			t.Fatalf("env %v", e)
		}
		if _, err := os.Stat(dir); err == nil {
			t.Fatalf("per-review config home %s not removed", dir)
		}
	}
	if h.worktrees != 3 {
		t.Fatalf("%d worktrees, want one per case", h.worktrees)
	}

	reviews := len(h.reviewArgs)
	if code := h.eval(h.runArgs("--yes")...); code != 0 {
		t.Fatalf("resume exit %d stderr %s", code, h.stderr.String())
	}
	if len(h.reviewArgs) != reviews || !strings.Contains(h.stdout.String(), "0 reviews") || !strings.Contains(h.stdout.String(), "ran 0") {
		t.Fatalf("resume reran reviews: %d -> %d\n%s", reviews, len(h.reviewArgs), h.stdout.String())
	}
}

func TestRunErroredReviewsStillExitZero(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(1)
	h.omOut = "not json"
	if code := h.eval(h.runArgs("--yes", "--arms", "flash")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "errored 1") {
		t.Fatalf("stdout %q", h.stdout.String())
	}
}

func TestRunArmsLimitAndForce(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(3)
	if code := h.eval(h.runArgs("--arms", "nope")...); code != 2 || !strings.Contains(h.stderr.String(), "nope") {
		t.Fatalf("unknown arm: exit %d stderr %q", code, h.stderr.String())
	}
	if code := h.eval(h.runArgs("--arms", "flash,flash")...); code != 2 {
		t.Fatalf("duplicate arm: exit %d", code)
	}
	if code := h.eval(h.runArgs("--yes", "--arms", "flash", "--limit", "1")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	rs, _ := results.Read(filepath.Join(h.resultsRoot(), "2026-10-11", "flash"))
	if len(rs) != 1 {
		t.Fatalf("limit 1 wrote %d results", len(rs))
	}
	if _, err := os.Stat(filepath.Join(h.resultsRoot(), "2026-10-11", "sonnet")); err == nil {
		t.Fatal("sonnet ran though --arms flash")
	}
	n := len(h.reviewArgs)
	if code := h.eval(h.runArgs("--yes", "--arms", "flash", "--limit", "1", "--force")...); code != 0 {
		t.Fatalf("force exit %d stderr %s", code, h.stderr.String())
	}
	if len(h.reviewArgs) != n+1 {
		t.Fatalf("--force did not re-run: %d -> %d", n, len(h.reviewArgs))
	}
	if code := h.eval(h.runArgs("--limit", "-1")...); code != 2 {
		t.Fatalf("negative limit: exit %d", code)
	}
	if code := h.eval(h.runArgs("--date", "../x")...); code != 2 {
		t.Fatalf("unsafe date: exit %d", code)
	}
}

func TestRunBadManifest(t *testing.T) {
	h := newHarness(t)
	h.write(h.manifestPath(), `{"version":1,"cases":[]}`)
	if code := h.eval(h.runArgs("--yes")...); code != 2 {
		t.Fatalf("exit %d", code)
	}
	if n := len(h.fake.Calls()); n != 0 {
		t.Fatalf("ran %d commands on a bad manifest", n)
	}
}

func TestMultiArmRunRecordWritten(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(2)
	if code := h.eval(h.runArgs("--yes")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	rec, found, err := results.ReadRun(h.resultsRoot(), "2026-10-11")
	if err != nil || !found {
		t.Fatalf("ReadRun = %+v, %v, %v; want a written run.json", rec, found, err)
	}
	home := h.d.Home
	want := []results.RunArm{
		{Name: "flash", Model: "deepseek-flash", Backend: []string{home + "/bin/flash", "-p"}, HarnessCommit: "abc123", OmVersion: "0.9.9", Started: "2026-10-11T12:00:00Z"},
		{Name: "sonnet", Model: "sonnet", Backend: []string{home + "/bin/claude", "-p", "--model", "sonnet"}, HarnessCommit: "abc123", OmVersion: "0.9.9", Started: "2026-10-11T12:00:00Z"},
	}
	if !reflect.DeepEqual(rec.Arms, want) {
		t.Fatalf("run.json arms = %+v, want %+v", rec.Arms, want)
	}
}

func TestMultiArmRunRecordFails(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(2)
	// A corrupt run.json makes WriteRun refuse, while the per-case results
	// MakePlan reads stay readable.
	h.write(filepath.Join(h.resultsRoot(), "2026-10-11", results.RunFile), "{not json")
	if code := h.eval(h.runArgs("--yes")...); code != 2 {
		t.Fatalf("exit %d, want 2 (stderr %q)", code, h.stderr.String())
	}
	if !strings.Contains(h.stderr.String(), "run record:") {
		t.Fatalf("stderr %q does not name the recording failure", h.stderr.String())
	}
	if len(h.reviewArgs) != 0 || h.worktrees != 0 {
		t.Fatalf("recording failed but %d reviews and %d worktrees ran", len(h.reviewArgs), h.worktrees)
	}
}

func TestMultiArmRunRecordResumeKeepsStoredArm(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(2)
	if code := h.eval(h.runArgs("--yes", "--arms", "flash")...); code != 0 {
		t.Fatalf("first run exit %d stderr %s", code, h.stderr.String())
	}
	// A later run must not relabel verdicts the first run already stored: the
	// wholly stored arm keeps its entry, including its started time.
	h.d.Commit = "def456"
	h.d.Now = func() time.Time { return time.Date(2026, 10, 11, 18, 0, 0, 0, time.UTC) }
	if code := h.eval(h.runArgs("--yes")...); code != 0 {
		t.Fatalf("second run exit %d stderr %s", code, h.stderr.String())
	}
	rec, _, err := results.ReadRun(h.resultsRoot(), "2026-10-11")
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Arms) != 2 || rec.Arms[0].Name != "flash" || rec.Arms[0].HarnessCommit != "abc123" ||
		rec.Arms[0].Started != "2026-10-11T12:00:00Z" || rec.Arms[1].HarnessCommit != "def456" {
		t.Fatalf("run.json = %+v, want flash kept from the first run and sonnet from the second", rec.Arms)
	}
}

func TestMultiArmRunRecordStoredArmNoEntry(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(2)
	if code := h.eval(h.runArgs("--yes", "--arms", "flash")...); code != 0 {
		t.Fatalf("first run exit %d stderr %s", code, h.stderr.String())
	}
	n := len(h.reviewArgs)
	// Results stored before run.json recorded provenance: the arm is wholly
	// stored and has no entry.
	if err := os.Remove(filepath.Join(h.resultsRoot(), "2026-10-11", results.RunFile)); err != nil {
		t.Fatal(err)
	}
	h.d.Now = func() time.Time { return time.Date(2026, 10, 11, 18, 0, 0, 0, time.UTC) }
	if code := h.eval(h.runArgs("--yes", "--arms", "flash")...); code != 0 {
		t.Fatalf("second run exit %d stderr %s", code, h.stderr.String())
	}
	if len(h.reviewArgs) != n {
		t.Fatalf("%d reviews after the second run, want the first run's %d: stored cases must not re-run", len(h.reviewArgs), n)
	}
	rec, found, err := results.ReadRun(h.resultsRoot(), "2026-10-11")
	if err != nil || !found {
		t.Fatalf("ReadRun = %+v, %v, %v; want an entry saying the provenance is unknown", rec, found, err)
	}
	const unknown = "unknown (stored before run.json)"
	want := []results.RunArm{{Name: "flash", Model: unknown, Backend: []string{unknown}, HarnessCommit: unknown, OmVersion: unknown, Started: "2026-10-11T18:00:00Z"}}
	if !reflect.DeepEqual(rec.Arms, want) {
		t.Fatalf("run.json arms = %+v, want %+v", rec.Arms, want)
	}
	// A corrupt run.json refuses the stored arm's recording, before any review.
	h.write(filepath.Join(h.resultsRoot(), "2026-10-11", results.RunFile), "{not json")
	if code := h.eval(h.runArgs("--yes", "--arms", "flash")...); code != 2 || !strings.Contains(h.stderr.String(), "run record:") {
		t.Fatalf("corrupt run.json: exit %d stderr %q, want 2 naming the recording failure", code, h.stderr.String())
	}
	if len(h.reviewArgs) != n {
		t.Fatalf("%d reviews after the corrupt record, want %d", len(h.reviewArgs), n)
	}
}

func TestMultiArmRunRecordResumePartialArm(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(2)
	if code := h.eval(h.runArgs("--yes", "--arms", "flash", "--limit", "1", "--date", "2026-10-11")...); code != 0 {
		t.Fatalf("first run exit %d stderr %s", code, h.stderr.String())
	}
	// A dry run prints the plan and the --yes hint, then exits 2; the
	// provenance check never runs.
	if code := h.eval(h.runArgs("--arms", "flash", "--date", "2026-10-11")...); code != 2 || !strings.Contains(h.stdout.String(), "--yes") {
		t.Fatalf("dry run exit %d stdout %q, want the plan and how to proceed", code, h.stdout.String())
	}
	// The same provenance may resume the partly stored arm, and the entry the
	// first run wrote keeps its started time.
	h.d.Now = func() time.Time { return time.Date(2026, 10, 11, 18, 0, 0, 0, time.UTC) }
	if code := h.eval(h.runArgs("--yes", "--arms", "flash", "--date", "2026-10-11")...); code != 0 {
		t.Fatalf("resume exit %d stderr %s", code, h.stderr.String())
	}
	if len(h.reviewArgs) != 2 {
		t.Fatalf("%d reviews, want the first run's plus the one resumed case", len(h.reviewArgs))
	}
	rec, _, err := results.ReadRun(h.resultsRoot(), "2026-10-11")
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Arms) != 1 || rec.Arms[0].Name != "flash" || rec.Arms[0].HarnessCommit != "abc123" || rec.Arms[0].Started != "2026-10-11T12:00:00Z" {
		t.Fatalf("run.json = %+v, want the first run's flash entry kept", rec.Arms)
	}
}

func TestMultiArmRunRecordRefusesMixedArm(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(2)
	if code := h.eval(h.runArgs("--yes", "--arms", "flash", "--limit", "1")...); code != 0 {
		t.Fatalf("first run exit %d stderr %s", code, h.stderr.String())
	}
	// Another commit cannot add to verdicts the first run recorded.
	h.d.Commit = "def456"
	code := h.eval(h.runArgs("--yes", "--arms", "flash")...)
	if code != 2 || !strings.Contains(h.stderr.String(), "stored results") {
		t.Fatalf("exit %d stderr %q, want a refusal naming the stored results", code, h.stderr.String())
	}
	if len(h.reviewArgs) != 1 {
		t.Fatalf("%d reviews after the refusal, want only the first run's", len(h.reviewArgs))
	}
}

// seedReport stores hand-made results for date: cases c1 seeded (mutation
// pkg/x.go:4), c2 and c3 unmodified.
func (h *harness) seedReport(date string, arms ...string) {
	h.t.Helper()
	l := func(i int) string { return fmt.Sprintf("%040x", 0xabc000+i) }
	m := corpus.Manifest{Version: 1, Seed: 1, Repo: "gastown", LedgerSHA256: strings.Repeat("a", 64), Cases: []corpus.Case{
		{ID: "c1", Rig: "gastown", Bead: "b1", Base: "b" + l(1)[1:], Landed: l(1), Kind: corpus.Seeded, Verified: true, Recorded: "approve",
			Mutation: &corpus.MutationRef{Op: "cmp", File: evalFile, Line: 4, Offset: 30, Orig: "==", New: "!=", Seed: 1}},
		{ID: "c2", Rig: "gastown", Bead: "b2", Base: "b" + l(2)[1:], Landed: l(2), Kind: corpus.Unmodified, Recorded: "approve"},
		{ID: "c3", Rig: "gastown", Bead: "b3", Base: "b" + l(3)[1:], Landed: l(3), Kind: corpus.Unmodified, Recorded: "approve"},
	}}
	if err := corpus.Save(h.manifestPath(), m); err != nil {
		h.t.Fatal(err)
	}
	for _, arm := range arms {
		dir := filepath.Join(h.resultsRoot(), date, arm)
		hit := results.Result{CaseID: "c1", Arm: arm, Status: results.StatusOK, WallMS: 1000,
			Verdict: results.Verdict{Score: 0.2, Verdict: "request_changes", Findings: []results.Finding{{ID: "f", Severity: "major", Path: evalFile, Line: 5, Title: "t"}}}}
		ok := func(id string) results.Result {
			return results.Result{CaseID: id, Arm: arm, Status: results.StatusOK, WallMS: 2000, Verdict: results.Verdict{Score: 0.9, Verdict: "approve", Findings: []results.Finding{}}}
		}
		for _, r := range []results.Result{hit, ok("c2"), ok("c3")} {
			if err := results.Write(dir, r, false); err != nil {
				h.t.Fatal(err)
			}
		}
	}
}

func (h *harness) reportArgs(extra ...string) []string {
	return append([]string{"om-review", "report", "--config", h.cfg, "--manifest", h.manifestPath(), "--results", h.resultsRoot()}, extra...)
}

func TestReportWritesSummary(t *testing.T) {
	h := newHarness(t)
	h.seedReport("2026-10-11", "sonnet", "flash")
	if code := h.eval(h.reportArgs("--date", "2026-10-11")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	for _, want := range []string{"# om-review eval summary", "Baseline: sonnet", "| flash | 100.0% (1/1", "| sonnet | 100.0% (1/1", "| n/a | recommend |", "| n/a | sonnet |"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	b, err := os.ReadFile(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md"))
	if err != nil || string(b) != out {
		t.Fatalf("summary.md %v differs from stdout", err)
	}
	// A summary.md next to the arm dirs must not break a second report.
	if code := h.eval(h.reportArgs("--date", "2026-10-11")...); code != 0 {
		t.Fatalf("second report exit %d stderr %s", code, h.stderr.String())
	}
	if n := len(h.fake.Calls()); n != 0 {
		t.Fatalf("report ran %d commands", n)
	}
}

func TestReportJSON(t *testing.T) {
	h := newHarness(t)
	h.seedReport("2026-10-11", "sonnet", "flash")
	if code := h.eval(h.reportArgs("--date", "2026-10-11", "--json")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	var got struct {
		Date        string `json:"date"`
		Baseline    string `json:"baseline"`
		Comparisons []struct{ Arm, Rec string }
		Arms        []struct {
			Arm          string
			Seeded       int
			RecallStrict struct{ K, N int }
		}
	}
	out := h.stdout.String()
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got.Date != "2026-10-11" || got.Baseline != "sonnet" || len(got.Comparisons) != 1 || got.Comparisons[0].Arm != "flash" || got.Comparisons[0].Rec != "recommend" || len(got.Arms) != 2 || got.Arms[0].Arm != "flash" || got.Arms[0].RecallStrict.K != 1 {
		t.Fatalf("json %+v", got)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"date", "baseline", "comparisons", "arms"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("json lacks %q", key)
		}
	}
	if _, ok := raw["recommendation"]; ok {
		t.Error("json still has a recommendation key")
	}
	if _, err := os.Stat(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md")); err != nil {
		t.Fatal("--json must still write summary.md")
	}
}

func TestReportMissingArm(t *testing.T) {
	h := newHarness(t)
	h.seedReport("2026-10-11", "flash")
	if code := h.eval(h.reportArgs("--date", "2026-10-11")...); code != 2 ||
		!strings.Contains(h.stderr.String(), `"sonnet"`) ||
		!strings.Contains(h.stderr.String(), filepath.Join(h.resultsRoot(), "2026-10-11")) {
		t.Fatalf("exit %d stderr %q", code, h.stderr.String())
	}
	if _, err := os.Stat(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md")); err == nil {
		t.Fatal("summary.md written for an incomplete eval")
	}
}

func TestReportLatestDate(t *testing.T) {
	h := newHarness(t)
	if code := h.eval(h.reportArgs()...); code != 2 {
		t.Fatalf("no results: exit %d", code)
	}
	h.seedReport("2026-10-09", "sonnet")
	h.seedReport("2026-10-11", "sonnet", "flash")
	if code := h.eval(h.reportArgs("--json")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	var got struct{ Date, Baseline string }
	if err := json.Unmarshal(h.stdout.Bytes(), &got); err != nil || got.Date != "2026-10-11" || got.Baseline != "sonnet" {
		t.Fatalf("date %q baseline %q err %v", got.Date, got.Baseline, err)
	}
}

func TestMultiArmReportThreeArms(t *testing.T) {
	h := newHarness(t)
	h.write(h.cfg, strings.Replace(evalConfigJSON,
		`{"name": "flash",  "model": "deepseek-flash", "backend": ["~/bin/flash", "-p"]}`,
		`{"name": "flash",  "model": "deepseek-flash", "backend": ["~/bin/flash", "-p"]},
    {"name": "lite", "model": "deepseek-flash-lite", "backend": ["~/bin/lite", "-p"]}`, 1))
	h.seedReport("2026-10-11", "sonnet", "flash", "lite")
	if code := h.eval(h.reportArgs("--date", "2026-10-11")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	for _, want := range []string{"Baseline: sonnet", "| flash |", "| lite |", "| sonnet |", "| n/a | sonnet |"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	rows := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "| flash ") || strings.HasPrefix(line, "| lite ") || strings.HasPrefix(line, "| sonnet ") {
			rows++
		}
	}
	if rows != 3 {
		t.Fatalf("table has %d arm rows, want 3:\n%s", rows, out)
	}
	b, err := os.ReadFile(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md"))
	if err != nil || string(b) != out {
		t.Fatalf("summary.md %v differs from stdout", err)
	}
}

// costsReport seeds the two-arm report for 2026-10-11 and writes costs as its
// costs.json, or no costs.json when costs is empty.
func (h *harness) costsReport(costs string) {
	h.t.Helper()
	h.seedReport("2026-10-11", "sonnet", "flash")
	if costs != "" {
		h.write(filepath.Join(h.resultsRoot(), "2026-10-11", results.CostsFile), costs)
	}
}

func TestMultiArmReportCostsPresent(t *testing.T) {
	h := newHarness(t)
	h.costsReport(`{"sonnet": 0.6, "flash": 0.3}`)
	if code := h.eval(h.reportArgs("--date", "2026-10-11")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	// Each arm has three reviews (one seeded, two unmodified): 0.6 is 0.2000 a review.
	out := h.stdout.String()
	for _, want := range []string{"| 0.2000 | sonnet |", "| 0.1000 | recommend |"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if code := h.eval(h.reportArgs("--date", "2026-10-11", "--json")...); code != 0 {
		t.Fatalf("json exit %d stderr %s", code, h.stderr.String())
	}
	var got struct{ Costs map[string]float64 }
	if err := json.Unmarshal(h.stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Costs) != 2 || got.Costs["sonnet"] != 0.6 || got.Costs["flash"] != 0.3 {
		t.Fatalf("json costs %v, want sonnet 0.6 and flash 0.3", got.Costs)
	}
}

func TestMultiArmReportCostsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ costs, want string }{
		"malformed":   {`{"sonnet": "cheap"}`, "costs.json"},
		"unknown arm": {`{"ghost": 1.5}`, `"ghost"`},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.costsReport(tc.costs)
			if code := h.eval(h.reportArgs("--date", "2026-10-11")...); code != 2 || !strings.Contains(h.stderr.String(), tc.want) {
				t.Fatalf("exit %d stderr %q, want 2 naming %s", code, h.stderr.String(), tc.want)
			}
			if _, err := os.Stat(filepath.Join(h.resultsRoot(), "2026-10-11", "summary.md")); err == nil {
				t.Fatal("summary.md written for refused costs")
			}
		})
	}
}

func TestMultiArmReportCostsAbsent(t *testing.T) {
	h := newHarness(t)
	h.costsReport("")
	if code := h.eval(h.reportArgs("--date", "2026-10-11")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	out := h.stdout.String()
	for _, want := range []string{"| n/a | sonnet |", "| n/a | recommend |"} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if code := h.eval(h.reportArgs("--date", "2026-10-11", "--json")...); code != 0 {
		t.Fatalf("json exit %d stderr %s", code, h.stderr.String())
	}
	var got struct{ Costs map[string]float64 }
	if err := json.Unmarshal(h.stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Costs != nil {
		t.Fatalf("json costs %v, want absent or null", got.Costs)
	}
}

func TestRunDispatchesEval(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	if code := run([]string{"eval"}, &stderr); code != 2 || !strings.Contains(stderr.String(), evalUsage) {
		t.Fatalf("eval without args: exit %d stderr %q", code, stderr.String())
	}
}

func TestRunUsageNamesEvalNotLedger(t *testing.T) {
	t.Parallel()
	var stderr bytes.Buffer
	if code := run(nil, &stderr); code != 2 {
		t.Fatalf("no args: exit %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "eval") || strings.Contains(stderr.String(), "ledger") {
		t.Fatalf("usage %q must name eval and not ledger", stderr.String())
	}
}

// longLedger writes a ledger of n rows, bead b<i> landed on 2026-<i>-05.
func (h *harness) longLedger(n int) {
	h.t.Helper()
	var rows []string
	for i := 1; i <= n; i++ {
		rows = append(rows, fmt.Sprintf(`{"bead":"b%d","rig":"gastown","landed_commit":"%040x","gate_result":"pass (ci)","om_verdict":"approve","landed_at":"2026-%02d-05T00:00:00Z"}`, i, 0xabc000+i, i))
	}
	h.write(h.ledger, strings.Join(rows, "\n")+"\n")
}

func (h *harness) setMinLandedAt(v string) {
	h.t.Helper()
	h.write(h.cfg, strings.Replace(evalConfigJSON, `"seed": 7`, `"min_landed_at": "`+v+`", "seed": 7`, 1))
}

func TestCorpusSinceFlagOverridesConfig(t *testing.T) {
	h := newHarness(t)
	h.longLedger(9)
	// The config cutoff leaves one landing, too few for a corpus; --since
	// replaces it, and --since "" lifts it.
	h.setMinLandedAt("2026-09-05T00:00:00Z")
	if code := h.eval(h.corpusArgs("--yes")...); code != 2 {
		t.Fatalf("config cutoff: exit %d, want a failure", code)
	}
	if code := h.eval(h.corpusArgs("--yes", "--since", "2026-05-05T00:00:00Z")...); code != 0 {
		t.Fatalf("--since: exit %d stderr %s", code, h.stderr.String())
	}
	m, err := corpus.Load(h.manifestPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range m.Cases {
		if c.Bead < "b5" {
			t.Fatalf("case %s landed before --since", c.ID)
		}
	}
	if !strings.Contains(h.stderr.String(), "dropped 4 landings before it") {
		t.Fatalf("stderr %q does not report the cutoff", h.stderr.String())
	}
	if code := h.eval(h.corpusArgs("--yes", "--since", "")...); code != 0 {
		t.Fatalf("empty --since: exit %d stderr %s", code, h.stderr.String())
	}
}

func TestCorpusUsesConfigCutoff(t *testing.T) {
	h := newHarness(t)
	h.longLedger(9)
	h.setMinLandedAt("2026-05-05T00:00:00Z")
	if code := h.eval(h.corpusArgs("--yes")...); code != 0 {
		t.Fatalf("exit %d stderr %s", code, h.stderr.String())
	}
	m, _ := corpus.Load(h.manifestPath())
	for _, c := range m.Cases {
		if c.Bead < "b5" {
			t.Fatalf("case %s landed before min_landed_at", c.ID)
		}
	}
}

func TestCorpusBadSinceFailsBeforeAnyCommand(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{h.corpusArgs("--yes", "--since", "2026-10-01"), h.corpusArgs("--since", "soon")} {
		if code := h.eval(args...); code != 2 || !strings.Contains(h.stderr.String(), "min_landed_at") {
			t.Fatalf("exit %d stderr %q", code, h.stderr.String())
		}
	}
	if n := len(h.fake.Calls()); n != 0 {
		t.Fatalf("ran %d commands", n)
	}
}

func TestCorpusDryRunNamesCutoff(t *testing.T) {
	h := newHarness(t)
	h.eval(h.corpusArgs("--since", "2026-10-01T12:00:00Z")...)
	if !strings.Contains(h.stdout.String(), "landed since 2026-10-01T12:00:00Z") {
		t.Fatalf("stdout %q", h.stdout.String())
	}
}

// The plan line a user reads before passing --yes adds every arm's reviews and
// stored results together: one arm stored, one not, reads the two counts apart.
func TestMultiArmPlanLineSumsArms(t *testing.T) {
	h := newHarness(t)
	h.unmodifiedManifest(2)
	if code := h.eval(h.runArgs("--yes", "--arms", "flash")...); code != 0 {
		t.Fatalf("first run exit %d stderr %s", code, h.stderr.String())
	}
	h.stdout.Reset()
	if code := h.eval(h.runArgs()...); code != 1 && code != 2 {
		t.Fatalf("dry run exit %d, want a refusal without --yes", code)
	}
	if !strings.Contains(h.stdout.String(), "2 reviews to run, 2 already stored") {
		t.Fatalf("plan line %q does not read 2 reviews to run and 2 already stored", h.stdout.String())
	}
}
