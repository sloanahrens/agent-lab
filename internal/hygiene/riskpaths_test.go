package hygiene

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestRiskPathsCoverTheGate requires the risk list to name the files that
// decide what the landing gate runs, so a change to one of them is reviewed by
// the overseer.
func TestRiskPathsCoverTheGate(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "internal", "land", "riskpaths.txt"))
	if err != nil {
		t.Fatalf("read the risk list: %v", err)
	}
	listed := strings.Split(string(data), "\n")
	for _, want := range []string{
		"Makefile",
		"ci/**",
		".forgejo/workflows/**",
		"internal/hygiene/**",
	} {
		if !slices.Contains(listed, want) {
			t.Errorf("internal/land/riskpaths.txt does not list %q", want)
		}
	}
}
