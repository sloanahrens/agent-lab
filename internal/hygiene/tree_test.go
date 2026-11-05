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

// These tests list the repository's files with git ls-files and read each one
// through os.ReadFile. The go test cache cannot see the git subprocess, so the
// Makefile's hygiene target runs this package with -count=1 and the gate never
// serves a cached pass.

// rootFS reads files under root with os.ReadFile, so every read is a file
// access the go test cache records. It refuses a name that is not a clean
// relative path, so a listed name cannot reach outside root.
type rootFS string

func (r rootFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	return os.Open(filepath.Join(string(r), filepath.FromSlash(name)))
}

func (r rootFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	return os.ReadFile(filepath.Join(string(r), filepath.FromSlash(name)))
}

// testAllowlist excuses the home-path findings the eval fixtures make with
// placeholder home directories. Each entry is one line, keyed by the hash of
// its exact content, so an edit to the line or a new home path on another line
// is a finding. The blocked-word handle is excused by the GitHub URL rule in
// hygiene.go and needs no entry here.
var testAllowlist = []AllowEntry{
	{Path: "cmd/agent-lab/eval_test.go", Rule: "home-path", LineHash: "047c0baccc0cc01b7eb2c8e6afa5ec396d44ed49fea21001b1783c8cbcc9c5bb", Reason: "eval fixture: placeholder home directory the harness expands ~ against"},
	{Path: "cmd/agent-lab/eval_test.go", Rule: "home-path", LineHash: "07c22941b4a2d0f107a1fa629113ffa12532e150841042b3407ea003e5295631", Reason: "eval fixture: placeholder home directory in the expected review args"},
	{Path: "internal/eval/evalcfg/evalcfg_test.go", Rule: "home-path", LineHash: "5d73f04ea8e2950fd1ff485ce652391b68835acd536184abe2ae0b485270c1c5", Reason: "config fixture: placeholder home directory passed to OmArms"},
	{Path: "internal/eval/evalcfg/evalcfg_test.go", Rule: "home-path", LineHash: "2e5c96533003801a2ddac9627930e8745f97bb80e55fe27f943b5736eb96541a", Reason: "config fixture: placeholder home directory in the expected arm backend"},
	{Path: "internal/eval/evalcfg/evalcfg_test.go", Rule: "home-path", LineHash: "97c3cb7b711e01a15d372a49c73361fc2bfa85df0f3e8b64789cf9e02b0b2351", Reason: "config fixture: placeholder home directory in the expected arm backend"},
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

// TestNoOperatorNameInTreeNamesAnAddedFixture copies the tracked files into a
// fresh repository, plants a file holding a blocked word, and checks that the
// same scan fails naming that file and line.
func TestNoOperatorNameInTreeNamesAnAddedFixture(t *testing.T) {
	src := repoRoot(t)
	dir := t.TempDir()
	if err := copyListed(src, dir, trackedPaths(t, src)); err != nil {
		t.Fatalf("copy tracked files: %v", err)
	}
	runGit(t, dir, "-c", "init.defaultBranch=main", "init", "-q")

	const name = "operator-fixture.txt"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(plantedName+"\n"), 0o644); err != nil {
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

// TestTreeScanWorksInLinkedWorktree builds its own repository in a temp
// directory, adds a linked worktree where .git is a file, and requires the
// linked worktree to yield the same findings as the checkout it came from. It
// never touches or compares against the real repository.
func TestTreeScanWorksInLinkedWorktree(t *testing.T) {
	base := t.TempDir()
	main := filepath.Join(base, "main")
	linked := filepath.Join(base, "linked")
	if err := os.Mkdir(main, 0o755); err != nil {
		t.Fatalf("mkdir main: %v", err)
	}
	runGit(t, main, "-c", "init.defaultBranch=main", "init", "-q")

	const planted = "fixture.txt"
	home := "/ho" + "me/placeholder"
	if err := os.WriteFile(filepath.Join(main, planted), []byte("plain line\n"+home+"\n"), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	runGit(t, main, "add", planted)
	runGit(t, main, "commit", "-q", "-m", "fixture")
	runGit(t, main, "worktree", "add", "--detach", linked, "HEAD")
	t.Cleanup(func() { removeWorktree(t, main, linked) })

	info, err := os.Stat(filepath.Join(linked, ".git"))
	if err != nil {
		t.Fatalf("stat linked .git: %v", err)
	}
	if info.IsDir() {
		t.Fatalf(".git in the linked worktree is a directory; the test did not exercise the linked-worktree shape")
	}

	blocked := map[string]bool{HashWord(plantedName): true}
	want := []Finding{{Path: planted, Line: 2, Rule: "home-path"}}
	for _, root := range []string{main, linked} {
		got := scanRoot(t, root, DefaultRules(), blocked, nil)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("findings under %s = %v, want %v", root, got, want)
		}
	}
}

// scanTree loads the blocked hashes from root and scans the tracked files
// under root with the shipped shape rules and allowlist.
func scanTree(t *testing.T, root string) []Finding {
	t.Helper()
	blocked, err := LoadBlocked(rootFS(root), "internal/hygiene/blocked.sha256")
	if err != nil {
		t.Fatalf("load blocked words: %v", err)
	}
	return scanRoot(t, root, DefaultRules(), blocked, testAllowlist)
}

// scanRoot lists the tracked files under root, validates the allowlist against
// them and scans them.
func scanRoot(t *testing.T, root string, rules []Rule, blocked map[string]bool, allow []AllowEntry) []Finding {
	t.Helper()
	paths := trackedPaths(t, root)
	if problems := ValidateAllow(rootFS(root), paths, rules, blocked, allow); len(problems) != 0 {
		t.Fatalf("allowlist: %s", strings.Join(problems, "; "))
	}
	findings, err := Scan(rootFS(root), paths, rules, blocked, allow)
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

// copyListed copies the named files from src to dst, creating their
// directories. It copies only what git lists, never a directory walk.
func copyListed(src, dst string, paths []string) error {
	for _, p := range paths {
		data, err := rootFS(src).ReadFile(p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
	return nil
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

// gitEnv keeps git away from the host's configuration and identity, and gives
// the throwaway repositories a commit identity that names no person.
func gitEnv(t *testing.T) []string {
	t.Helper()
	home := t.TempDir()
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + filepath.Join(home, "gitconfig"),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=hygiene-test",
		"GIT_AUTHOR_EMAIL=hygiene-test@example.invalid",
		"GIT_COMMITTER_NAME=hygiene-test",
		"GIT_COMMITTER_EMAIL=hygiene-test@example.invalid",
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
