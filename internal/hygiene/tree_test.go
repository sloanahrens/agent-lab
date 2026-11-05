package hygiene

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// testAllowlist excuses the shape findings the existing eval fixtures make
// with placeholder home directories. The blocked-word handle is excused by the
// line rule in hygiene.go, so it needs no entry.
var testAllowlist = []AllowEntry{
	{Path: "cmd/agent-lab/eval_test.go", Rule: "home-path", Reason: "the eval fixtures use a placeholder home directory for backend paths"},
	{Path: "internal/eval/evalcfg/evalcfg_test.go", Rule: "home-path", Reason: "the eval fixtures use a placeholder home directory for backend paths"},
}

func TestNoOperatorNameInTree(t *testing.T) {
	findings := scanTree(t, repoRoot(t))
	if len(findings) != 0 {
		lines := make([]string, len(findings))
		for i, f := range findings {
			lines[i] = f.String()
		}
		t.Fatalf("findings:\n\t%s", strings.Join(lines, "\n\t"))
	}
}

// TestNoOperatorNameInTreeNamesAnAddedFixture copies the tree into a fresh
// repository, plants a file holding a blocked word, and checks that the same
// scan fails naming that file and line.
func TestNoOperatorNameInTreeNamesAnAddedFixture(t *testing.T) {
	dir := t.TempDir()
	if err := copyTree(repoRoot(t), dir); err != nil {
		t.Fatalf("copy tree: %v", err)
	}
	runGit(t, dir, "-c", "init.defaultBranch=main", "init", "-q")

	const name = "operator-fixture.txt"
	word := "Sl" + "oan"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(word+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	findings := scanTree(t, dir)
	for _, f := range findings {
		if f.Path == name && f.Line == 1 && f.Rule == blockedRule {
			return
		}
	}
	t.Fatalf("findings = %v, want %s:1 rule %s", findings, name, blockedRule)
}

// TestTreeScanWorksInLinkedWorktree runs the scan against a linked worktree,
// where .git is a file rather than a directory, and requires the same findings
// as the tree it came from.
func TestTreeScanWorksInLinkedWorktree(t *testing.T) {
	root := repoRoot(t)
	linked := filepath.Join(t.TempDir(), "linked")
	runGit(t, root, "worktree", "add", "--detach", linked, "HEAD")
	t.Cleanup(func() { removeWorktree(t, root, linked) })

	info, err := os.Stat(filepath.Join(linked, ".git"))
	if err != nil {
		t.Fatalf("stat linked .git: %v", err)
	}
	if info.IsDir() {
		t.Fatalf(".git in the linked worktree is a directory; the test did not exercise the linked-worktree shape")
	}

	want := scanTree(t, root)
	got := scanTree(t, linked)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("linked worktree findings = %v, root findings = %v", got, want)
	}
}

// scanTree lists the repository's tracked files, loads the blocked hashes and
// runs the scan over the working tree at root.
func scanTree(t *testing.T, root string) []Finding {
	t.Helper()
	paths := trackedPaths(t, root)
	blocked, err := LoadBlocked(os.DirFS(root), "internal/hygiene/blocked.sha256")
	if err != nil {
		t.Fatalf("load blocked words: %v", err)
	}
	if problems := ValidateAllow(testAllowlist, paths); len(problems) != 0 {
		t.Fatalf("allowlist: %s", strings.Join(problems, "; "))
	}
	findings, err := Scan(os.DirFS(root), paths, DefaultRules(), blocked, testAllowlist)
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	return findings
}

// trackedPaths runs git ls-files in root, so the scan sees tracked files plus
// untracked files that .gitignore does not exclude.
func trackedPaths(t *testing.T, root string) []string {
	t.Helper()
	out := runGit(t, root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		t.Fatalf("git ls-files in %s listed no files", root)
	}
	return paths
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = gitEnv(t)
	out, err := cmd.Output()
	if err != nil {
		// The captured output can hold a path or a blocked word, so the
		// failure names the command only.
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

func removeWorktree(t *testing.T, root, dir string) {
	t.Helper()
	cmd := exec.Command("git", "worktree", "remove", "--force", dir)
	cmd.Dir = root
	cmd.Env = gitEnv(t)
	if err := cmd.Run(); err != nil {
		t.Errorf("git worktree remove %s: %v", dir, err)
	}
}

// gitEnv keeps git away from the host's configuration and identity.
func gitEnv(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"),
		"GIT_TERMINAL_PROMPT=0",
	}
}

// repoRoot returns the directory holding go.mod above the test's working
// directory, which go test sets to this package's directory.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod found above %s", dir)
		}
		dir = parent
	}
}

// copyTree copies the regular files and directories under src to dst, skipping
// .git, so the copy can be initialised as its own repository.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == src {
			return nil
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
}
