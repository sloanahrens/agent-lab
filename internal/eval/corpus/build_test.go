package corpus

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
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
	if l.adds != 2 || l.removes != 2 {
		t.Fatalf("worktrees: %d added, %d removed (unmodified must not be materialized)", l.adds, l.removes)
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
	l := newLab(func(string, []byte) (execx.Output, error) { return execx.Output{Exit: 1}, nil })
	_, err := Build(context.Background(), l.Fake, o, buildRows())
	if err == nil || !strings.Contains(err.Error(), "verified") {
		t.Fatalf("err %v", err)
	}
	if l.adds != l.removes {
		t.Fatalf("leaked worktrees: %d/%d", l.adds, l.removes)
	}
}

func TestBuildNonVerifyErrorAborts(t *testing.T) {
	o := buildOpts(t)
	l := newLab(func(string, []byte) (execx.Output, error) { return execx.Output{}, errors.New("make missing") })
	_, err := Build(context.Background(), l.Fake, o, buildRows())
	if err == nil || errors.Is(err, ErrVerifyFailed) || !strings.Contains(err.Error(), "make missing") {
		t.Fatalf("err %v", err)
	}
	if l.verifies["b1-seeded"]+l.verifies["b2-seeded"]+l.verifies["b3-seeded"]+l.verifies["b4-seeded"]+l.verifies["b5-seeded"]+l.verifies["b6-seeded"] != 1 {
		t.Fatalf("kept going after a hard error: %v", l.verifies)
	}
	if l.adds != l.removes {
		t.Fatalf("leaked worktrees: %d/%d", l.adds, l.removes)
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
