package corpus

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
)

const labSrc = `package x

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

const labFile = "pkg/x.go"

// labFake answers every git and make call the corpus code makes against a
// pretend repo whose every landing holds labSrc at labFile. A worktree add
// really creates the directory and file so Materialize can edit it.
type labFake struct {
	mu       sync.Mutex
	adds     int
	removes  int
	prunes   int
	commits  int
	verifies map[string]int // case dir base name -> make runs
	makeFn   func(dir string, content []byte) (execx.Output, error)
	showFail bool
	Fake     *execx.Fake
}

func newLab(makeFn func(dir string, content []byte) (execx.Output, error)) *labFake {
	l := &labFake{verifies: map[string]int{}, makeFn: makeFn}
	l.Fake = &execx.Fake{Handler: l.handle}
	return l
}

func (l *labFake) handle(c execx.Call) (execx.Output, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c.Name == "make" {
		l.verifies[filepath.Base(c.Dir)]++
		b, err := os.ReadFile(filepath.Join(c.Dir, labFile))
		if err != nil {
			return execx.Output{}, err
		}
		if l.makeFn == nil {
			return execx.Output{}, nil
		}
		return l.makeFn(c.Dir, b)
	}
	a := c.Args // -C dir verb ...
	switch a[2] {
	case "rev-parse":
		return execx.Output{Stdout: []byte(baseOf(strings.TrimSuffix(a[3], "^1")) + "\n")}, nil
	case "diff":
		if a[3] == "--numstat" {
			return execx.Output{Stdout: []byte("5\t0\t" + labFile + "\n9\t0\tpkg/x_test.go\n")}, nil
		}
		return execx.Output{Stdout: []byte("@@ -0,0 +1,11 @@\n")}, nil
	case "show":
		if l.showFail {
			return execx.Output{Exit: 128, Stderr: []byte("bad object")}, nil
		}
		return execx.Output{Stdout: []byte(labSrc)}, nil
	case "worktree":
		switch a[3] {
		case "add":
			l.adds++
			p := a[len(a)-2]
			if err := os.MkdirAll(filepath.Join(p, "pkg"), 0o755); err != nil {
				return execx.Output{}, err
			}
			return execx.Output{}, os.WriteFile(filepath.Join(p, labFile), []byte(labSrc), 0o644)
		case "remove":
			l.removes++
			return execx.Output{}, os.RemoveAll(a[len(a)-1])
		case "prune":
			l.prunes++
		}
	case "-c":
		l.commits++
	}
	return execx.Output{}, nil
}

func lines(f *execx.Fake) []string {
	var out []string
	for _, c := range f.Calls() {
		out = append(out, c.Line())
	}
	return out
}

func labMutation(t *testing.T) *MutationRef {
	t.Helper()
	cs, err := mutate.Candidates(labFile, []byte(labSrc), []mutate.Range{{Start: 1, End: 11}})
	if err != nil || len(cs) == 0 {
		t.Fatalf("candidates: %v %d", err, len(cs))
	}
	m := cs[0]
	return &MutationRef{Op: string(m.Op), File: m.File, Line: m.Line, Offset: m.Offset, Orig: m.Orig, New: m.New, Seed: 1}
}

func seededCase(t *testing.T) Case {
	return Case{ID: "b1-seeded", Rig: "demo", Bead: "b1", Base: baseOf(sha('1')), Landed: sha('1'), Kind: Seeded, Mutation: labMutation(t), Recorded: "approve"}
}

func TestMaterializeSeededSequence(t *testing.T) {
	l := newLab(nil)
	scratch := t.TempDir()
	c := seededCase(t)
	co, cleanup, err := Materialize(context.Background(), l.Fake, "/repo", scratch, c)
	if err != nil {
		t.Fatal(err)
	}
	if co != filepath.Join(scratch, "b1-seeded") {
		t.Fatalf("checkout %q", co)
	}
	got := lines(l.Fake)
	want := []string{
		"git -C /repo worktree add --detach " + co + " " + c.Landed,
		"git -C " + co + " -c user.name=eval -c user.email=eval@localhost commit -q -am eval: seeded defect",
	}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("calls:\n%q\nwant\n%q", got, want)
	}
	b, _ := os.ReadFile(filepath.Join(co, labFile))
	mu := c.Mutation
	if string(b) != labSrc[:mu.Offset]+mu.New+labSrc[mu.Offset+len(mu.Orig):] {
		t.Fatalf("mutated file wrong:\n%s", b)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if l.removes != 1 || l.prunes != 1 {
		t.Fatalf("removes %d prunes %d, want 1/1", l.removes, l.prunes)
	}
	got = lines(l.Fake)
	if got[2] != "git -C /repo worktree remove --force "+co || got[3] != "git -C /repo worktree prune" {
		t.Fatalf("cleanup calls %q", got[2:])
	}
}

func TestMaterializeUnmodified(t *testing.T) {
	l := newLab(nil)
	c := Case{ID: "b2-unmodified", Rig: "demo", Bead: "b2", Base: baseOf(sha('2')), Landed: sha('2'), Kind: Unmodified, Recorded: "approve"}
	_, cleanup, err := Materialize(context.Background(), l.Fake, "/repo", t.TempDir(), c)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(l.Fake.Calls()); n != 1 || l.commits != 0 {
		t.Fatalf("calls %d commits %d, want 1/0", n, l.commits)
	}
	if err := cleanup(); err != nil || l.removes != 1 {
		t.Fatalf("cleanup err %v removes %d", err, l.removes)
	}
}

func TestMaterializeRefusals(t *testing.T) {
	ctx := context.Background()
	good := seededCase(t)
	mut := func(f func(*Case)) Case { c := good; m := *good.Mutation; c.Mutation = &m; f(&c); return c }
	bad := map[string]Case{
		"short base":    mut(func(c *Case) { c.Base = "abc" }),
		"short landed":  mut(func(c *Case) { c.Landed = "abc" }),
		"unsafe id":     mut(func(c *Case) { c.ID = "../x" }),
		"no mutation":   mut(func(c *Case) { c.Mutation = nil }),
		"escaping file": mut(func(c *Case) { c.Mutation.File = "../../etc/passwd" }),
		"absolute file": mut(func(c *Case) { c.Mutation.File = "/etc/passwd" }),
	}
	for name, c := range bad {
		l := newLab(nil)
		if _, _, err := Materialize(ctx, l.Fake, "/repo", t.TempDir(), c); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if n := len(l.Fake.Calls()); n != 0 {
			t.Errorf("%s: ran %d commands", name, n)
		}
	}
	if _, _, err := Materialize(ctx, newLab(nil).Fake, "/repo", "", good); err == nil {
		t.Error("empty scratch accepted")
	}
}

func TestMaterializeExistingScratchRefused(t *testing.T) {
	l := newLab(nil)
	scratch := t.TempDir()
	if err := os.Mkdir(filepath.Join(scratch, "b1-seeded"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Materialize(context.Background(), l.Fake, "/repo", scratch, seededCase(t)); err == nil {
		t.Fatal("existing dir accepted")
	}
	if n := len(l.Fake.Calls()); n != 0 {
		t.Fatalf("ran %d commands", n)
	}
}

func TestMaterializeMismatchCleansUp(t *testing.T) {
	l := newLab(nil)
	c := seededCase(t)
	c.Mutation.Orig = "zzzz"
	co := filepath.Join(t.TempDir(), "b1-seeded")
	_, cleanup, err := Materialize(context.Background(), l.Fake, "/repo", filepath.Dir(co), c)
	if err == nil || cleanup != nil {
		t.Fatalf("err %v cleanup %v", err, cleanup != nil)
	}
	if l.adds != 1 || l.removes != 1 || l.prunes != 1 || l.commits != 0 {
		t.Fatalf("adds %d removes %d prunes %d commits %d", l.adds, l.removes, l.prunes, l.commits)
	}
}

func TestMaterializeGitFailures(t *testing.T) {
	for _, verb := range []string{"add", "commit"} {
		l := newLab(nil)
		inner := l.Fake.Handler
		l.Fake.Handler = func(c execx.Call) (execx.Output, error) {
			if (verb == "add" && c.Args[2] == "worktree" && c.Args[3] == "add") || (verb == "commit" && c.Args[2] == "-c") {
				return execx.Output{Exit: 128, Stderr: []byte("nope")}, nil
			}
			return inner(c)
		}
		_, cleanup, err := Materialize(context.Background(), l.Fake, "/repo", t.TempDir(), seededCase(t))
		if err == nil || cleanup != nil || !strings.Contains(err.Error(), "nope") {
			t.Fatalf("%s: err %v", verb, err)
		}
		wantRemoves := 0
		if verb == "commit" {
			wantRemoves = 1
		}
		if l.removes != wantRemoves {
			t.Fatalf("%s: removes %d, want %d", verb, l.removes, wantRemoves)
		}
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@localhost", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestMaterializeRealGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git not on PATH, so nothing here was checked: %v", err)
	}
	repo := t.TempDir()
	gitT(t, repo, "init", "-q")
	baseSrc := "package x\n\nfunc f(a, b int) bool {\n\treturn false\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "x.go"), []byte(baseSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "add", ".")
	gitT(t, repo, "commit", "-q", "-m", "base")
	base := gitT(t, repo, "rev-parse", "HEAD")
	landedSrc := "package x\n\nfunc f(a, b int) bool {\n\tif a == b {\n\t\treturn true\n\t}\n\treturn false\n}\n"
	if err := os.WriteFile(filepath.Join(repo, "x.go"), []byte(landedSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "commit", "-q", "-am", "landing")
	landed := gitT(t, repo, "rev-parse", "HEAD")

	cs, err := mutate.Candidates("x.go", []byte(landedSrc), []mutate.Range{{Start: 4, End: 6}})
	if err != nil || len(cs) == 0 {
		t.Fatalf("candidates %v %d", err, len(cs))
	}
	m := cs[0]
	c := Case{ID: "r1-seeded", Rig: "demo", Bead: "r1", Base: base, Landed: landed, Kind: Seeded, Recorded: "approve",
		Mutation: &MutationRef{Op: string(m.Op), File: "x.go", Line: m.Line, Offset: m.Offset, Orig: m.Orig, New: m.New}}
	scratch := t.TempDir()
	co, cleanup, err := Materialize(context.Background(), execx.OS{}, repo, scratch, c)
	if err != nil {
		t.Fatal(err)
	}
	if got := gitT(t, co, "rev-parse", "HEAD~1"); got != landed {
		t.Fatalf("HEAD~1 = %s, want landed %s", got, landed)
	}
	if got := gitT(t, co, "show", "HEAD:x.go"); got+"\n" != string(m.Src) {
		t.Fatalf("HEAD file:\n%s\nwant\n%s", got, m.Src)
	}
	if got := gitT(t, co, "diff", "--name-only", landed, "HEAD"); got != "x.go" {
		t.Fatalf("mutation commit touches %q", got)
	}
	if got := gitT(t, co, "diff", "--name-only", base, "HEAD"); got != "x.go" {
		t.Fatalf("base..HEAD touches %q", got)
	}
	if st := gitT(t, co, "status", "--porcelain"); st != "" {
		t.Fatalf("checkout dirty: %q", st)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(co); !os.IsNotExist(err) {
		t.Fatalf("checkout still exists: %v", err)
	}
	if wl := gitT(t, repo, "worktree", "list", "--porcelain"); strings.Contains(wl, "r1-seeded") {
		t.Fatalf("worktree still registered:\n%s", wl)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
}
