package corpus

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
)

func buildRows() []LedgerRow {
	return []LedgerRow{
		row("b1", '1', "2026-01"), row("b2", '2', "2026-02"), row("b3", '3', "2026-03"),
		row("b4", '4', "2026-04"), row("b5", '5', "2026-05"), row("b6", '6', "2026-06"),
	}
}

// logCount is how many lines of logs equal want.
func logCount(logs []string, want string) int {
	n := 0
	for _, s := range logs {
		if s == want {
			n++
		}
	}
	return n
}

// capRows is buildRows with eight rows, each in its own landing month so Select
// returns them in bead order.
func capRows() []LedgerRow {
	rows := make([]LedgerRow, 8)
	for i := range rows {
		rows[i] = row(fmt.Sprintf("b%d", i+1), '1'+byte(i), fmt.Sprintf("2026-%02d", i+1))
	}
	return rows
}

func buildOpts(t *testing.T) BuildOptions {
	return BuildOptions{
		Repo: "/repo", Rig: "demo", Scratch: t.TempDir(), LedgerSHA256: strings.Repeat("a", 64),
		Seed: 7, Seeded: 2, Unmodified: 2, MinGoAdded: 3, Spare: 1, MaxTries: 2,
		Verify: VerifyOptions{Cmd: []string{"make", "gate-test"}, Home: t.TempDir(), Timeout: time.Minute},
	}
}

func selectFor(t *testing.T, l *labFake, o BuildOptions, rows []LedgerRow) (seeded, unmod []Landing) {
	t.Helper()
	s, u, err := Select(context.Background(), l.Fake, SelectOptions{Repo: o.Repo, Rig: o.Rig, Seed: o.Seed, Seeded: o.Seeded + o.Spare, Unmodified: o.Unmodified, MinGoAdded: o.MinGoAdded}, rows)
	if err != nil {
		t.Fatal(err)
	}
	return s, u
}

func labCands(t *testing.T) []mutate.Mutant {
	cs, err := mutate.Candidates(labFile, []byte(labSrc), []mutate.Range{{Start: 1, End: 11}})
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func TestBuildHappyPath(t *testing.T) {
	l := newLab(nil)
	o := buildOpts(t)
	rows := buildRows()
	m, err := Build(context.Background(), l.Fake, o, rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	s, u := m.Counts()
	if s != 2 || u != 2 || m.Version != ManifestVersion || m.Seed != 7 || m.Repo != "demo" || m.LedgerSHA256 != o.LedgerSHA256 {
		t.Fatalf("manifest header %+v counts %d/%d", m, s, u)
	}
	selS, selU := selectFor(t, newLab(nil), o, rows)
	cands := labCands(t)
	for i, c := range m.Cases[:2] {
		l := selS[i]
		wantMut, _ := mutate.Choose(cands, o.Seed+int64(i))
		if c.ID != l.Row.Bead+"-seeded" || c.Kind != Seeded || !c.Verified || c.Base != l.Base || c.Landed != l.Row.LandedCommit || c.Rig != "demo" || c.Bead != l.Row.Bead || c.Recorded != "approve" {
			t.Fatalf("seeded case %d: %+v", i, c)
		}
		want := MutationRef{Op: string(wantMut.Op), File: labFile, Line: wantMut.Line, Offset: wantMut.Offset, Orig: wantMut.Orig, New: wantMut.New, Seed: o.Seed + int64(i)}
		if *c.Mutation != want {
			t.Fatalf("mutation %d: %+v want %+v", i, *c.Mutation, want)
		}
	}
	for i, c := range m.Cases[2:] {
		l := selU[i]
		if c.ID != l.Row.Bead+"-unmodified" || c.Kind != Unmodified || c.Mutation != nil || c.Verified || c.Landed != l.Row.LandedCommit || c.Base != l.Base {
			t.Fatalf("unmodified case %d: %+v", i, c)
		}
	}
	beads := map[string]bool{}
	for _, c := range m.Cases {
		if beads[c.Bead] {
			t.Fatalf("bead %s reused", c.Bead)
		}
		beads[c.Bead] = true
	}
	if l.verifies[selS[0].Row.Bead+"-base"] != 1 || l.verifies[selS[1].Row.Bead+"-base"] != 1 {
		t.Fatalf("base verifies %v, want one per used landing", l.verifies)
	}
	if l.adds != 4 || l.removes != 4 {
		t.Fatalf("worktrees: %d added, %d removed (2 base checks and 2 mutants, all removed)", l.adds, l.removes)
	}
}

func TestBuildFailingFirstCandidateFallsThrough(t *testing.T) {
	o := buildOpts(t)
	rows := buildRows()
	cands := labCands(t)
	first, _ := mutate.Choose(cands, o.Seed+0)
	// Fail whatever mutant the first landing draws first.
	failSrc := string(first.Src)
	l := newLab(func(_ string, b []byte) (execx.Output, error) {
		if string(b) == failSrc {
			return execx.Output{Exit: 1, Stderr: []byte("FAIL")}, nil
		}
		return execx.Output{}, nil
	})
	var logs []string
	o.Log = func(f string, a ...any) { logs = append(logs, f) }
	m, err := Build(context.Background(), l.Fake, o, rows)
	if err != nil {
		t.Fatal(err)
	}
	c := m.Cases[0]
	if c.Mutation.Offset == first.Offset && c.Mutation.Orig == first.Orig && c.Mutation.New == first.New {
		t.Fatalf("kept the failing mutant %+v", c.Mutation)
	}
	selS, _ := selectFor(t, newLab(nil), o, rows)
	if c.Bead != selS[0].Row.Bead {
		t.Fatalf("first landing dropped: got %s", c.Bead)
	}
	if n := l.verifies[c.ID]; n != 2 {
		t.Fatalf("verify ran %d times for the first landing, want 2", n)
	}
	if len(logs) == 0 {
		t.Fatal("nothing logged")
	}
	if l.adds != l.removes {
		t.Fatalf("leaked worktrees: %d added %d removed", l.adds, l.removes)
	}
}

func TestBuildBaseFailureDropsLandingAndUsesSpare(t *testing.T) {
	t.Parallel()
	o := buildOpts(t)
	selS, _ := selectFor(t, newLab(nil), o, buildRows())
	doomed := selS[0].Row.Bead
	l := newLab(func(dir string, _ []byte) (execx.Output, error) {
		if filepath.Base(dir) == doomed+"-base" {
			return execx.Output{Exit: 1, Stderr: []byte("base down")}, nil
		}
		return execx.Output{}, nil
	})
	var logs []string
	o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	m, err := Build(context.Background(), l.Fake, o, buildRows())
	if err != nil {
		t.Fatal(err)
	}
	if l.verifies[doomed+"-base"] != 1 || l.verifies[doomed+"-seeded"] != 0 {
		t.Fatalf("verifies %v: the base must run once and no mutant may be materialized", l.verifies)
	}
	if m.Cases[0].Bead != selS[1].Row.Bead || m.Cases[1].Bead != selS[2].Row.Bead {
		t.Fatalf("seeded beads %s/%s, want the spares %s/%s", m.Cases[0].Bead, m.Cases[1].Bead, selS[1].Row.Bead, selS[2].Row.Bead)
	}
	if log := strings.Join(logs, "\n"); !strings.Contains(log, "dropping "+doomed+": base failed") || !strings.Contains(log, "base down") {
		t.Fatalf("log %q does not name %s, base failed and the error", logs, doomed)
	}
	if l.adds != l.removes {
		t.Fatalf("leaked worktrees: %d added %d removed", l.adds, l.removes)
	}
}

func TestBuildDropsLandingAfterMaxTriesAndUsesSpare(t *testing.T) {
	o := buildOpts(t)
	rows := buildRows()
	selS, _ := selectFor(t, newLab(nil), o, rows)
	doomed := selS[0].Row.Bead + "-seeded"
	l := newLab(nil)
	l.makeFn = func(dir string, _ []byte) (execx.Output, error) {
		if filepath.Base(dir) == doomed {
			return execx.Output{Exit: 1, Stderr: []byte("FAIL")}, nil
		}
		return execx.Output{}, nil
	}
	m, err := Build(context.Background(), l.Fake, o, rows)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range m.Cases[:2] {
		got = append(got, c.Bead)
	}
	if want := []string{selS[1].Row.Bead, selS[2].Row.Bead}; !reflect.DeepEqual(got, want) {
		t.Fatalf("seeded beads %v, want %v", got, want)
	}
	if n := l.verifies[doomed]; n != o.MaxTries {
		t.Fatalf("doomed landing verified %d times, want MaxTries=%d", n, o.MaxTries)
	}
	// The spare is the third landing, so its Seed offset is its list index.
	if m.Cases[1].Mutation.Seed != o.Seed+2 {
		t.Fatalf("spare seed %d, want %d", m.Cases[1].Mutation.Seed, o.Seed+2)
	}
}

func TestBuildSparesExhausted(t *testing.T) {
	o := buildOpts(t)
	l := newLab(func(dir string, _ []byte) (execx.Output, error) {
		if strings.HasSuffix(filepath.Base(dir), "-seeded") {
			return execx.Output{Exit: 1}, nil
		}
		return execx.Output{}, nil
	})
	_, err := Build(context.Background(), l.Fake, o, buildRows())
	if err == nil || !strings.Contains(err.Error(), "verified") {
		t.Fatalf("err %v", err)
	}
	if l.adds != l.removes {
		t.Fatalf("leaked worktrees: %d/%d", l.adds, l.removes)
	}
}

func TestBuildNonVerifyErrorAborts(t *testing.T) {
	t.Parallel()
	selS, _ := selectFor(t, newLab(nil), buildOpts(t), buildRows())
	first := selS[0].Row.Bead
	for _, tc := range []struct {
		name, want string
		keys       int
	}{
		{"base", first + "-base", 1},
		{"mutant", first + "-seeded", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := buildOpts(t)
			l := newLab(func(dir string, _ []byte) (execx.Output, error) {
				if filepath.Base(dir) == tc.want {
					return execx.Output{}, errors.New("make missing")
				}
				return execx.Output{}, nil
			})
			_, err := Build(context.Background(), l.Fake, o, buildRows())
			if err == nil || errors.Is(err, ErrVerifyFailed) || !strings.Contains(err.Error(), "make missing") {
				t.Fatalf("err %v", err)
			}
			if l.verifies[tc.want] != 1 || len(l.verifies) != tc.keys {
				t.Fatalf("verifies %v, want %s once and nothing after it", l.verifies, tc.want)
			}
			if l.adds != l.removes {
				t.Fatalf("leaked worktrees: %d/%d", l.adds, l.removes)
			}
		})
	}
}

func TestBuildGitShowFailureAborts(t *testing.T) {
	l := newLab(nil)
	l.showFail = true
	if _, err := Build(context.Background(), l.Fake, buildOpts(t), buildRows()); err == nil {
		t.Fatal("expected error")
	}
}

func TestBuildDeterministic(t *testing.T) {
	var ms []Manifest
	for i := 0; i < 2; i++ {
		m, err := Build(context.Background(), newLab(nil).Fake, buildOpts(t), buildRows())
		if err != nil {
			t.Fatal(err)
		}
		ms = append(ms, m)
	}
	if !reflect.DeepEqual(ms[0], ms[1]) {
		t.Fatalf("same seed gave different manifests:\n%+v\n%+v", ms[0], ms[1])
	}
}

func TestBuildDefaultsAndInvalidOptions(t *testing.T) {
	o := buildOpts(t)
	o.Spare, o.MaxTries = 0, 0
	o.Seeded = 2 // Spare defaults to 1
	if _, err := Build(context.Background(), newLab(nil).Fake, o, buildRows()); err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*BuildOptions){
		"no repo":    func(o *BuildOptions) { o.Repo = "" },
		"no rig":     func(o *BuildOptions) { o.Rig = "" },
		"no scratch": func(o *BuildOptions) { o.Scratch = "" },
		"no ledger":  func(o *BuildOptions) { o.LedgerSHA256 = "" },
		"no seeded":  func(o *BuildOptions) { o.Seeded = 0 },
		"bad verify": func(o *BuildOptions) { o.Verify.Home = "" },
	} {
		o := buildOpts(t)
		mod(&o)
		if _, err := Build(context.Background(), newLab(nil).Fake, o, buildRows()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func rowAt(bead string, c byte, landedAt string) LedgerRow {
	r := row(bead, c, "2026-01")
	r.LandedAt = landedAt
	return r
}

func TestSinceCutoff(t *testing.T) {
	const cut = "2026-03-05T00:00:00Z"
	rows := []LedgerRow{
		rowAt("before", '1', "2026-03-04T23:59:59Z"),
		rowAt("equal", '2', cut),
		rowAt("after", '3', "2026-03-05T00:00:01Z"),
		rowAt("offset-before", '4', "2026-03-05T01:00:00+02:00"), // 2026-03-04T23:00:00Z
		rowAt("unparsable", '5', "2026-13-45T00:00:00Z"),
		rowAt("date-only", '6', "2026-03-06"),
	}
	got, err := sinceCutoff(cut, rows, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range got {
		names = append(names, r.Bead)
	}
	if want := []string{"equal", "after"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("kept %v, want %v", names, want)
	}
	// With no cutoff nothing is dropped, not even an unparsable landed_at.
	got, err = sinceCutoff("", rows, nil)
	if err != nil || len(got) != len(rows) {
		t.Fatalf("empty cutoff kept %d of %d, err %v", len(got), len(rows), err)
	}
	if _, err := sinceCutoff("2026-03-05", rows, func(string, ...any) {}); err == nil {
		t.Fatal("a cutoff that is not RFC 3339 was accepted")
	}
}

func TestBuildMinLandedAt(t *testing.T) {
	rows := []LedgerRow{
		rowAt("old1", '1', "2026-02-05T00:00:00Z"), rowAt("old2", '2', "2026-02-06T00:00:00Z"),
		rowAt("bad", '3', "2026-13-45T00:00:00Z"),
		rowAt("n1", '4', "2026-03-05T00:00:00Z"), rowAt("n2", '5', "2026-03-06T00:00:00Z"), rowAt("n3", '6', "2026-03-07T00:00:00Z"),
		rowAt("n4", '7', "2026-03-08T00:00:00Z"), rowAt("n5", '8', "2026-03-09T00:00:00Z"),
	}
	o := buildOpts(t)
	o.MinLandedAt = "2026-03-05T00:00:00Z"
	var logged []string
	o.Log = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	m, err := Build(context.Background(), newLab(nil).Fake, o, rows)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range m.Cases {
		if strings.HasPrefix(c.Bead, "old") || c.Bead == "bad" {
			t.Fatalf("case %s landed before the cutoff or has no landed_at", c.ID)
		}
	}
	if len(logged) == 0 || !strings.Contains(logged[0], "dropped 2 landings before it and 1 with an unparsable") {
		t.Fatalf("log %q", logged)
	}

	// The same rows without a cutoff may use the early ones.
	o.MinLandedAt = ""
	if _, err := Build(context.Background(), newLab(nil).Fake, o, rows[:5]); err != nil {
		t.Fatalf("no cutoff: %v", err)
	}

	// A cutoff that leaves too few landings fails rather than shrinking the corpus.
	o.MinLandedAt = "2026-03-09T00:00:00Z"
	if _, err := Build(context.Background(), newLab(nil).Fake, o, rows); err == nil {
		t.Fatal("built a corpus from too few landings after the cutoff")
	}
	o.MinLandedAt = "yesterday"
	if _, err := Build(context.Background(), newLab(nil).Fake, o, rows); err == nil {
		t.Fatal("accepted an unparsable cutoff")
	}
}

func TestBuildVerifyRunsOnVerifyExecOnly(t *testing.T) {
	t.Parallel()
	l := newLab(nil)
	v := &execx.Fake{Handler: func(execx.Call) (execx.Output, error) { return execx.Output{}, nil }}
	o := buildOpts(t)
	o.VerifyExec = v
	if _, err := Build(context.Background(), l.Fake, o, buildRows()); err != nil {
		t.Fatal(err)
	}
	if len(v.Calls()) == 0 {
		t.Fatal("verify never ran on VerifyExec")
	}
	for _, c := range v.Calls() {
		if c.Line() != "make gate-test" {
			t.Fatalf("VerifyExec ran %q, want only the verify command", c.Line())
		}
	}
	if len(l.verifies) != 0 {
		t.Fatalf("the Build exec ran verify: %v", l.verifies)
	}
}

func TestBuildNilVerifyExecUsesBuildExec(t *testing.T) {
	t.Parallel()
	l := newLab(nil)
	if _, err := Build(context.Background(), l.Fake, buildOpts(t), buildRows()); err != nil {
		t.Fatal(err)
	}
	if len(l.verifies) == 0 {
		t.Fatal("verify did not run on the Exec passed to Build")
	}
}

func TestBuildProgressResume(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, fail string }{
		{"kept", ""}, {"base-failed drop", "-base"}, {"no-mutant drop", "-seeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := buildOpts(t)
			o.Progress = filepath.Join(t.TempDir(), "progress.jsonl")
			sel, _ := selectFor(t, newLab(nil), o, buildRows())
			decide := func(d string, _ []byte) (execx.Output, error) {
				if tc.fail != "" && filepath.Base(d) == sel[0].Row.Bead+tc.fail {
					return execx.Output{Exit: 1}, nil
				}
				return execx.Output{}, nil
			}
			stop := func(d string, _ []byte) (execx.Output, error) {
				if filepath.Base(d) == sel[1].Row.Bead+"-base" {
					return execx.Output{}, errors.New("git broke")
				}
				return decide(d, nil)
			}
			if _, err := Build(context.Background(), newLab(stop).Fake, o, buildRows()); err == nil {
				t.Fatal("the first run did not abort")
			}
			resume := newLab(nil)
			m, err := Build(context.Background(), resume.Fake, o, buildRows())
			if err != nil {
				t.Fatal(err)
			}
			if resume.verifies[sel[0].Row.Bead+"-base"] != 0 || resume.verifies[sel[0].Row.Bead+"-seeded"] != 0 {
				t.Fatalf("the decided landing was verified again: %v", resume.verifies)
			}
			if resume.verifies[sel[1].Row.Bead+"-base"] != 1 {
				t.Fatalf("the aborted landing was not retried: %v", resume.verifies)
			}
			plain := o
			plain.Progress = ""
			want, err := Build(context.Background(), newLab(decide).Fake, plain, buildRows())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(m, want) {
				t.Fatalf("resumed manifest differs:\n%+v\n%+v", m, want)
			}
		})
	}
}

const quotaTestSrc = `package x
import "testing"
func TestA(t *testing.T) {
	if f(1, 2) { t.Fatal("a") }
}`

// newCapLab is newLab plus a changed test file: every landing adds quotaTestSrc
// at pkg/x_test.go beside labSrc's non-test operators. srcFor overrides a file's
// source with the key "<sha>:<path>", so a landing can have no candidate at all.
func newCapLab(srcFor map[string]string) *labFake {
	l := newLab(nil)
	inner := l.Fake.Handler
	l.Fake.Handler = func(c execx.Call) (execx.Output, error) {
		if c.Name != "git" {
			return inner(c)
		}
		for i, a := range c.Args {
			switch a {
			case "show":
				spec := ""
				for _, b := range c.Args[i+1:] {
					if !strings.HasPrefix(b, "-") {
						spec = b
						break
					}
				}
				landed, path, cut := strings.Cut(spec, ":")
				if !cut {
					return inner(c)
				}
				if src, ok := srcFor[landed+":"+path]; ok {
					return execx.Output{Stdout: []byte(src)}, nil
				}
				if path == labFile {
					return inner(c)
				}
				return execx.Output{Stdout: []byte(quotaTestSrc)}, nil
			case "worktree":
				out, err := inner(c)
				if err != nil {
					return out, err
				}
				var dir, sha string
				for _, b := range c.Args[i+1:] {
					switch {
					case b == "add" || strings.HasPrefix(b, "-"):
					case filepath.IsAbs(b):
						dir = b
					default:
						sha = b
					}
				}
				if dir == "" || !sha40.MatchString(sha) {
					return out, nil
				}
				ts := quotaTestSrc
				if src, ok := srcFor[sha+":pkg/x_test.go"]; ok {
					ts = src
				}
				return out, os.WriteFile(filepath.Join(dir, "pkg/x_test.go"), []byte(ts), 0o644)
			}
		}
		return inner(c)
	}
	return l
}

func TestBuildMaxPerOp(t *testing.T) {
	t.Parallel()
	t.Run("caps per operation", func(t *testing.T) {
		t.Parallel()
		o := buildOpts(t)
		o.Seeded, o.Spare, o.MaxPerOp = 3, 1, 1
		var logs []string
		o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		m, err := Build(context.Background(), newCapLab(nil).Fake, o, buildRows())
		if err != nil {
			t.Fatal(err)
		}
		ops := map[string]bool{m.Cases[0].Mutation.Op: true, m.Cases[1].Mutation.Op: true, m.Cases[2].Mutation.Op: true}
		if len(ops) != 3 || m.Cases[2].Mutation.Op != string(mutate.DropAssert) {
			t.Fatalf("operations %v, want one case per op and the drop-assert last", m.Cases[:3])
		}
		if n := logCount(logs, "capped skips: 0"); n != 1 {
			t.Fatalf("logs %q: want capped skips: 0 once", logs)
		}
	})
	t.Run("counts two capped skips once", func(t *testing.T) {
		t.Parallel()
		o := buildOpts(t)
		o.Seeded, o.Spare, o.MaxPerOp, o.Progress = 3, 3, 1, filepath.Join(t.TempDir(), "p")
		sel, _ := selectFor(t, newLab(nil), o, capRows())
		rec := &Case{ID: sel[4].Row.Bead + "-seeded", Rig: o.Rig, Bead: sel[4].Row.Bead, Base: sel[4].Base, Landed: sel[4].Row.LandedCommit, Kind: Seeded, Verified: true, Recorded: "approve", Mutation: &MutationRef{Op: string(mutate.OffByOne), File: labFile, Line: 10, Offset: 107, Orig: "3", New: "4", Seed: o.Seed}}
		if err := AppendProgress(o.Progress, ProgressEntry{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, VerifySHA256: verifySettingsSHA256(o), LandedCommit: sel[4].Row.LandedCommit, Bead: sel[4].Row.Bead, Case: rec}); err != nil {
			t.Fatal(err)
		}
		var logs []string
		o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		m, err := Build(context.Background(), newCapLab(nil).Fake, o, capRows())
		if err != nil {
			t.Fatal(err)
		}
		if m.Cases[0].Bead != sel[0].Row.Bead || m.Cases[1].Bead != sel[1].Row.Bead || m.Cases[2].Bead != sel[4].Row.Bead {
			t.Fatalf("seeded cases %+v: want %s and %s then the reused %s past the two skipped landings", m.Cases[:3], sel[0].Row.Bead, sel[1].Row.Bead, sel[4].Row.Bead)
		}
		if n := logCount(logs, "capped skips: 2"); n != 1 {
			t.Fatalf("logs %q: want capped skips: 2 once", logs)
		}
	})
	t.Run("drop, reuse and kept case are not capped skips", func(t *testing.T) {
		t.Parallel()
		o := buildOpts(t)
		o.Seeded, o.Spare, o.MaxPerOp, o.Progress = 2, 1, 1, filepath.Join(t.TempDir(), "p")
		sel, _ := selectFor(t, newLab(nil), o, buildRows())
		rec := &Case{ID: sel[2].Row.Bead + "-seeded", Rig: o.Rig, Bead: sel[2].Row.Bead, Base: sel[2].Base, Landed: sel[2].Row.LandedCommit, Kind: Seeded, Verified: true, Recorded: "approve", Mutation: &MutationRef{Op: string(mutate.OffByOne), File: labFile, Line: 10, Offset: 107, Orig: "3", New: "4", Seed: o.Seed}}
		if err := AppendProgress(o.Progress, ProgressEntry{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, VerifySHA256: verifySettingsSHA256(o), LandedCommit: sel[2].Row.LandedCommit, Bead: sel[2].Row.Bead, Case: rec}); err != nil {
			t.Fatal(err)
		}
		srcFor := map[string]string{sel[1].Row.LandedCommit + ":pkg/x.go": "package x\n", sel[1].Row.LandedCommit + ":pkg/x_test.go": "package x\n"}
		var logs []string
		o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		m, err := Build(context.Background(), newCapLab(srcFor).Fake, o, buildRows())
		if err != nil {
			t.Fatal(err)
		}
		if m.Cases[0].Bead != sel[0].Row.Bead || m.Cases[1].Bead != sel[2].Row.Bead {
			t.Fatalf("seeded cases %+v: want the kept case then the reused decision", m.Cases[:2])
		}
		if n := logCount(logs, "capped skips: 0"); n != 1 {
			t.Fatalf("logs %q: want capped skips: 0 once", logs)
		}
	})
	t.Run("resume holds back a recorded op and skips a capped landing", func(t *testing.T) {
		t.Parallel()
		o := buildOpts(t)
		o.Seeded, o.MaxPerOp, o.Progress = 3, 1, filepath.Join(t.TempDir(), "p")
		sel, _ := selectFor(t, newLab(nil), o, buildRows())
		// sel[1] is recorded after the new sel[0]: its op must still cap sel[0].
		rec := &Case{ID: sel[1].Row.Bead + "-seeded", Rig: o.Rig, Bead: sel[1].Row.Bead, Base: sel[1].Base, Landed: sel[1].Row.LandedCommit, Kind: Seeded, Verified: true, Recorded: "approve", Mutation: &MutationRef{Op: string(mutate.OffByOne), File: labFile, Line: 10, Offset: 107, Orig: "3", New: "4", Seed: o.Seed}}
		if err := AppendProgress(o.Progress, ProgressEntry{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, VerifySHA256: verifySettingsSHA256(o), LandedCommit: sel[1].Row.LandedCommit, Bead: sel[1].Row.Bead, Case: rec}); err != nil {
			t.Fatal(err)
		}
		srcFor := map[string]string{sel[2].Row.LandedCommit + ":pkg/x_test.go": "package x\n"}
		l := newCapLab(srcFor)
		var logs []string
		o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		m, err := Build(context.Background(), l.Fake, o, buildRows())
		if err != nil {
			t.Fatal(err)
		}
		if m.Cases[0].Bead != sel[0].Row.Bead || m.Cases[0].Mutation.Op == string(mutate.OffByOne) || m.Cases[1].Bead != sel[1].Row.Bead || m.Cases[2].Bead != sel[3].Row.Bead {
			t.Fatalf("seeded cases %+v: want off-by-one held back and the recorded case kept", m.Cases[:3])
		}
		if l.verifies[sel[2].Row.Bead+"-base"] != 0 || l.verifies[sel[2].Row.Bead+"-seeded"] != 0 {
			t.Fatalf("verifies %v: the capped landing must be skipped before any base or mutant check", l.verifies)
		}
		skip := "skipping " + sel[2].Row.Bead + ": capped by MaxPerOp 1, no base check run"
		if !slices.Contains(logs, skip) {
			t.Fatalf("logs %q: want the skip line %q", logs, skip)
		}
		decided, err := LoadProgress(o.Progress, ProgressKey{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, VerifySHA256: verifySettingsSHA256(o)})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := decided[sel[2].Row.LandedCommit]; ok || len(decided) != 3 {
			t.Fatalf("progress %v: a skip must record nothing", decided)
		}
	})
	t.Run("no candidates drops even when capped", func(t *testing.T) {
		t.Parallel()
		o := buildOpts(t)
		o.Seeded, o.MaxPerOp, o.Progress = 2, 1, filepath.Join(t.TempDir(), "p")
		sel, _ := selectFor(t, newLab(nil), o, buildRows())
		srcFor := map[string]string{sel[1].Row.LandedCommit + ":pkg/x.go": "package x\n", sel[1].Row.LandedCommit + ":pkg/x_test.go": "package x\n"}
		l := newCapLab(srcFor)
		m, err := Build(context.Background(), l.Fake, o, buildRows())
		if err != nil {
			t.Fatal(err)
		}
		if m.Cases[0].Bead != sel[0].Row.Bead || m.Cases[1].Bead != sel[2].Row.Bead {
			t.Fatalf("seeded cases %v, want %s then %s past the drop", []string{m.Cases[0].Bead, m.Cases[1].Bead}, sel[0].Row.Bead, sel[2].Row.Bead)
		}
		if l.verifies[sel[1].Row.Bead+"-base"] != 1 || l.verifies[sel[1].Row.Bead+"-seeded"] != 0 {
			t.Fatalf("verifies %v: a landing with no candidate still runs its base check and no mutant", l.verifies)
		}
		decided, err := LoadProgress(o.Progress, ProgressKey{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, VerifySHA256: verifySettingsSHA256(o)})
		if err != nil {
			t.Fatal(err)
		}
		if e := decided[sel[1].Row.LandedCommit]; e.Case != nil || e.Reason != "no mutant passed" {
			t.Fatalf("decision %+v, want a recorded no-mutant drop", e)
		}
	})
	t.Run("candidates error under a cap aborts before the base run", func(t *testing.T) {
		t.Parallel()
		o := buildOpts(t)
		o.MaxPerOp = 1
		l := newCapLab(nil)
		l.showFail = true
		if _, err := Build(context.Background(), l.Fake, o, buildRows()); err == nil {
			t.Fatal("a candidate listing error was ignored")
		}
		if len(l.verifies) != 0 {
			t.Fatalf("verifies %v: the listing error must return before any base check", l.verifies)
		}
	})
	t.Run("zero unchanged and negative rejected", func(t *testing.T) {
		t.Parallel()
		o := buildOpts(t)
		var logs []string
		o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		m, err := Build(context.Background(), newLab(nil).Fake, o, buildRows())
		if err != nil {
			t.Fatal(err)
		}
		for i, c := range m.Cases[:2] {
			w, _ := mutate.Choose(labCands(t), o.Seed+int64(i))
			if c.Mutation.Op != string(w.Op) || c.Mutation.Offset != w.Offset {
				t.Fatalf("case %d %+v, want the unfiltered pick %+v", i, *c.Mutation, w)
			}
		}
		for _, s := range logs {
			if strings.Contains(s, "skipping") || strings.Contains(s, "capped skips") {
				t.Fatalf("log %q: nothing is skipped with MaxPerOp 0", s)
			}
		}
		l := newLab(nil)
		o.MaxPerOp = -1
		if _, err := Build(context.Background(), l.Fake, o, buildRows()); err == nil || !strings.Contains(err.Error(), "MaxPerOp") {
			t.Fatalf("err %v, want one naming MaxPerOp", err)
		}
		if n := len(l.Fake.Calls()); n != 0 {
			t.Fatalf("%d exec calls before the option error", n)
		}
	})
}

const invertOnlySrc = "package x\n\nfunc f(a, b int) bool {\n\tif a == b {\n\t\treturn true\n\t}\n\treturn false\n}\n"

// TestBuildSkipOpsOnTheQuotaPath checks that with MaxPerOp above 0 a landing
// whose every candidate is skipped runs no base check and records nothing,
// while a landing with an off-by-one candidate tries only that.
func TestBuildSkipOpsOnTheQuotaPath(t *testing.T) {
	t.Parallel()
	o := buildOpts(t)
	o.Seeded, o.Spare, o.MaxPerOp = 2, 1, 2
	o.SkipOps = []mutate.Op{mutate.InvertCond}
	o.Progress = filepath.Join(t.TempDir(), "p")
	sel, _ := selectFor(t, newLab(nil), o, buildRows())
	only := sel[1].Row
	l := newCapLab(map[string]string{only.LandedCommit + ":pkg/x.go": invertOnlySrc, only.LandedCommit + ":pkg/x_test.go": "package x\n"})
	var logs []string
	o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	m, err := Build(context.Background(), l.Fake, o, buildRows())
	if err != nil {
		t.Fatal(err)
	}
	if l.verifies[only.Bead+"-base"] != 0 || l.verifies[only.Bead+"-seeded"] != 0 {
		t.Fatalf("verifies %v: the skip_ops landing must run no base or mutant check", l.verifies)
	}
	if !slices.Contains(logs, "skipping "+only.Bead+": every mutant is on skip_ops, no base check run") || logCount(logs, "capped skips: 0") != 1 {
		t.Fatalf("logs %q: want the skip_ops skip line, and capped skips: 0 once", logs)
	}
	if m.Cases[0].Mutation == nil || m.Cases[0].Mutation.Op != string(mutate.OffByOne) ||
		m.Cases[1].Mutation == nil || m.Cases[1].Mutation.Op != string(mutate.OffByOne) {
		t.Fatalf("cases %+v: want only off-by-one left after skip_ops", m.Cases[:o.Seeded])
	}
	decided, err := LoadProgress(o.Progress, ProgressKey{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, VerifySHA256: verifySettingsSHA256(o)})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := decided[only.LandedCommit]; ok {
		t.Fatalf("progress %v: a skip_ops skip must record nothing", decided)
	}
}

// TestBuildSkipOpsWithoutAQuota checks that with MaxPerOp 0 the skipped
// operations are never tried, and an emptied landing runs its base check then
// ends in the no-mutant drop.
func TestBuildSkipOpsWithoutAQuota(t *testing.T) {
	t.Parallel()
	o := buildOpts(t)
	o.Seeded, o.Spare = 2, 1
	o.SkipOps = []mutate.Op{mutate.InvertCond}
	sel, _ := selectFor(t, newLab(nil), o, buildRows())
	clear := sel[0].Row
	l := newCapLab(map[string]string{clear.LandedCommit + ":pkg/x.go": invertOnlySrc, clear.LandedCommit + ":pkg/x_test.go": "package x\n"})
	var logs []string
	o.Log = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	m, err := Build(context.Background(), l.Fake, o, buildRows())
	if err != nil {
		t.Fatal(err)
	}
	if l.verifies[clear.Bead+"-base"] != 1 || l.verifies[clear.Bead+"-seeded"] != 0 {
		t.Fatalf("verifies %v: the emptied landing runs its base check then no mutant", l.verifies)
	}
	if !slices.Contains(logs, "dropping "+clear.Bead+": no mutant passed verification") {
		t.Fatalf("logs %q: want the no-mutant drop", logs)
	}
	for _, c := range m.Cases[:o.Seeded] {
		if c.Mutation.Op == string(mutate.InvertCond) {
			t.Fatalf("case %+v: a skipped operation was tried", c)
		}
	}
}

func TestBuildProgressFileErrorAborts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		path func(*testing.T, BuildOptions) string
		runs int
	}{
		{"load", func(t *testing.T, _ BuildOptions) string { return t.TempDir() }, 0},
		{"append", func(t *testing.T, _ BuildOptions) string { return filepath.Join(t.TempDir(), "missing", "p") }, 2},
		{"no decision", func(t *testing.T, o BuildOptions) string {
			sel, _ := selectFor(t, newLab(nil), o, buildRows())
			p := filepath.Join(t.TempDir(), "p")
			if err := AppendProgress(p, ProgressEntry{Rig: o.Rig, Seed: o.Seed, LedgerSHA256: o.LedgerSHA256, VerifySHA256: verifySettingsSHA256(o), LandedCommit: sel[0].Row.LandedCommit}); err != nil {
				t.Fatal(err)
			}
			return p
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := buildOpts(t)
			o.Progress = tc.path(t, o)
			l := newLab(nil)
			if _, err := Build(context.Background(), l.Fake, o, buildRows()); err == nil || !strings.Contains(err.Error(), o.Progress) {
				t.Fatalf("err %v", err)
			}
			if len(l.verifies) != tc.runs {
				t.Fatalf("verifies %v, want %d runs", l.verifies, tc.runs)
			}
		})
	}
}
