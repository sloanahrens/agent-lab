package corpus

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/sloanahrens/agent-lab/internal/eval/execx"
	"github.com/sloanahrens/agent-lab/internal/eval/mutate"
)

// FileStat is one changed Go file and how many lines the change added to it.
type FileStat struct {
	Path  string
	Added int
}

func gitOut(ctx context.Context, x execx.Exec, repo string, args ...string) (string, error) {
	out, err := x.Run(ctx, "", nil, "git", append([]string{"-C", repo}, args...)...)
	if err != nil {
		return "", err
	}
	if out.Exit != 0 {
		return "", fmt.Errorf("corpus: git %s: exit %d: %s", strings.Join(args, " "), out.Exit, strings.TrimSpace(string(out.Stderr)))
	}
	return string(out.Stdout), nil
}

// ChangedGoFiles lists the .go files changed between base and landed, with
// added-line counts. Binary files (numstat "-") are skipped. Renames are off, so
// a moved file is a delete plus an add and every path is a plain repo path.
func ChangedGoFiles(ctx context.Context, x execx.Exec, repo, base, landed string) ([]FileStat, error) {
	s, err := gitOut(ctx, x, repo, "diff", "--numstat", "--no-renames", base, landed)
	if err != nil {
		return nil, err
	}
	var files []FileStat
	for _, line := range strings.Split(s, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 || f[0] == "-" || !strings.HasSuffix(f[2], ".go") {
			continue
		}
		n, err := strconv.Atoi(f[0])
		if err != nil {
			return nil, fmt.Errorf("corpus: numstat line %q: %w", line, err)
		}
		files = append(files, FileStat{Path: f[2], Added: n})
	}
	return files, nil
}

var hunkHeader = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// AddedRanges returns the new-file line ranges the change from base to landed
// added to file. Pure deletions yield no range.
func AddedRanges(ctx context.Context, x execx.Exec, repo, base, landed, file string) ([]mutate.Range, error) {
	s, err := gitOut(ctx, x, repo, "diff", "-U0", "--no-renames", base, landed, "--", file)
	if err != nil {
		return nil, err
	}
	var rs []mutate.Range
	for _, line := range strings.Split(s, "\n") {
		m := hunkHeader.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		start, err := strconv.Atoi(m[1])
		if err != nil {
			return nil, fmt.Errorf("corpus: hunk header %q: %w", line, err)
		}
		count := 1
		if m[2] != "" {
			if count, err = strconv.Atoi(m[2]); err != nil {
				return nil, fmt.Errorf("corpus: hunk header %q: %w", line, err)
			}
		}
		if count == 0 {
			continue
		}
		rs = append(rs, mutate.Range{Start: start, End: start + count - 1})
	}
	return rs, nil
}
