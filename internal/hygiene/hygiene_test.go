package hygiene

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// operatorPatterns are the spellings of the operator's identity that must not
// appear in the repository. They are assembled from pieces here so that this
// file does not match itself.
var operatorPatterns = []string{
	"Sl" + "oan",        // given name in prose
	"sloan" + ".ahrens", // email local part
	"bil" + "dit",       // company name
	"/Users/" + "sloan", // home directory path
	"sloan" + "ahrens",  // account name and Go module path
}

// allowEntry excuses every line of the file at Path, or below Path/, on which
// Pattern appears. An empty Path excuses the pattern in every file.
type allowEntry struct {
	Path    string
	Pattern string
	Reason  string
}

// operatorAllowlist is the only place an operatorPatterns hit may appear.
// Every entry must carry a reason and must excuse at least one line;
// TestAllowlistEntriesAreUsedAndJustified enforces both. go.sum holds only
// dependency hashes, so it has no line to excuse and needs no entry.
var operatorAllowlist = []allowEntry{
	{Path: "go.mod", Pattern: "github.com/sloanahrens/", Reason: "this module's own path; renaming it is out of scope"},
	{Path: "", Pattern: "github.com/sloanahrens/", Reason: "Go import path of this module, used by every source file"},
}

type violation struct {
	Path    string
	Line    int
	Pattern string
}

func (v violation) String() string {
	return fmt.Sprintf("%s:%d: contains %q", v.Path, v.Line, v.Pattern)
}

// excuses reports whether the entry covers a hit on line in the file at rel.
func (e allowEntry) excuses(rel, line string) bool {
	if e.Path != "" && rel != e.Path && !strings.HasPrefix(rel, e.Path+"/") {
		return false
	}
	return e.Pattern != "" && strings.Contains(line, e.Pattern)
}

// findViolations walks root, skipping .git, node_modules and vendor, and reads
// every text file. It returns the hits no allowlist entry excuses, plus, per
// allowlist entry, the number of lines it excused. An unreadable path is an
// error: the scan never reports a tree it could not read as clean.
func findViolations(root string, allow []allowEntry) ([]violation, []int, error) {
	var violations []violation
	excused := make([]int, len(allow))
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "vendor" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			// A symlink or device is not repository text.
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(data, 0) >= 0 {
			// NUL bytes mean binary, not a text file.
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			for _, pattern := range operatorPatterns {
				if !strings.Contains(line, pattern) {
					continue
				}
				excusedBy := 0
				for j, e := range allow {
					if e.excuses(rel, line) {
						excused[j]++
						excusedBy++
					}
				}
				if excusedBy == 0 {
					violations = append(violations, violation{Path: rel, Line: i + 1, Pattern: pattern})
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return violations, excused, nil
}

// justifyAllowlist reports every entry that is not a complete justification:
// no reason, an empty pattern, or a pattern that excused no line.
func justifyAllowlist(allow []allowEntry, excused []int) []string {
	if len(excused) != len(allow) {
		return []string{fmt.Sprintf("%d allowlist entries but %d excuse counts", len(allow), len(excused))}
	}
	var problems []string
	for i, e := range allow {
		switch {
		case strings.TrimSpace(e.Reason) == "":
			problems = append(problems, fmt.Sprintf("allowlist entry %q (pattern %q) has no reason", e.Path, e.Pattern))
		case e.Pattern == "":
			problems = append(problems, fmt.Sprintf("allowlist entry %q has an empty pattern", e.Path))
		case excused[i] == 0:
			problems = append(problems, fmt.Sprintf("allowlist entry %q (pattern %q) matches no line", e.Path, e.Pattern))
		}
	}
	return problems
}

func TestNoOperatorNameInTree(t *testing.T) {
	violations, _, err := findViolations(repoRoot(t), operatorAllowlist)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(violations) != 0 {
		lines := make([]string, len(violations))
		for i, v := range violations {
			lines[i] = v.String()
		}
		t.Fatalf("operator name in tree:\n\t%s", strings.Join(lines, "\n\t"))
	}
}

func TestAllowlistEntriesAreUsedAndJustified(t *testing.T) {
	_, excused, err := findViolations(repoRoot(t), operatorAllowlist)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	for _, problem := range justifyAllowlist(operatorAllowlist, excused) {
		t.Error(problem)
	}
}

// TestNoOperatorNameInTreeNamesAnAddedFixture copies the tree, plants a file
// holding the operator's name, and checks that the same scan fails naming the
// file and line.
func TestNoOperatorNameInTreeNamesAnAddedFixture(t *testing.T) {
	dir := t.TempDir()
	if err := copyTree(repoRoot(t), dir); err != nil {
		t.Fatalf("copy tree: %v", err)
	}
	const name = "operator-fixture.txt"
	content := "Sl" + "oan Ahrens <sloan" + ".ahrens@example.com>\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	violations, _, err := findViolations(dir, operatorAllowlist)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	for _, v := range violations {
		if v.Path == name && v.Line == 1 {
			return
		}
	}
	t.Fatalf("violations = %v, want one for %s:1", violations, name)
}

func TestAllowlistJustification(t *testing.T) {
	const moduleLine = "module github.com/sloanahrens/agent-lab\n"
	tests := []struct {
		name    string
		content string
		allow   []allowEntry
		want    string
	}{
		{
			name:    "empty reason is rejected",
			content: moduleLine,
			allow:   []allowEntry{{Pattern: "github.com/sloanahrens/", Reason: " "}},
			want:    "has no reason",
		},
		{
			name:    "empty pattern is rejected",
			content: "clean\n",
			allow:   []allowEntry{{Path: "a.txt", Reason: "does nothing"}},
			want:    "has an empty pattern",
		},
		{
			name:    "entry matching no line is rejected",
			content: "clean\n",
			allow:   []allowEntry{{Pattern: "github.com/sloanahrens/", Reason: "module path"}},
			want:    "matches no line",
		},
		{
			name:    "justified entry is accepted",
			content: moduleLine,
			allow:   []allowEntry{{Pattern: "github.com/sloanahrens/", Reason: "module path"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte(tt.content), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			_, excused, err := findViolations(dir, tt.allow)
			if err != nil {
				t.Fatalf("scan: %v", err)
			}
			problems := justifyAllowlist(tt.allow, excused)
			if tt.want == "" {
				if len(problems) != 0 {
					t.Fatalf("problems = %v, want none", problems)
				}
				return
			}
			if len(problems) != 1 || !strings.Contains(problems[0], tt.want) {
				t.Fatalf("problems = %v, want one containing %q", problems, tt.want)
			}
		})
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
// .git.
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
