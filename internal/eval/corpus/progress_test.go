package corpus

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAppendProgressTwoLinesInOrderMode0600(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "progress.jsonl")
	kept := ProgressEntry{Rig: "demo", Bead: "x-1", Case: &Case{ID: "x-1-unmodified"}}
	dropped := ProgressEntry{Rig: "demo", Bead: "x-2", Reason: "no go file in diff"}
	for _, e := range []ProgressEntry{kept, dropped} {
		if err := AppendProgress(p, e); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %q", b)
	}
	var got [2]ProgressEntry
	for i, l := range lines {
		if err := json.Unmarshal([]byte(l), &got[i]); err != nil {
			t.Fatalf("line %d does not parse: %v", i+1, err)
		}
	}
	if got[0].Bead != "x-1" || got[0].Case == nil || got[1].Bead != "x-2" || got[1].Case != nil || got[1].Reason == "" {
		t.Fatalf("lines out of order or drop shape wrong: %+v", got)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("want mode 0600, got %o", info.Mode().Perm())
	}
}

func TestAppendProgressUnopenablePathNamesIt(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "missing", "progress.jsonl")
	if err := AppendProgress(p, ProgressEntry{Bead: "x-3"}); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("want error naming %s, got %v", p, err)
	}
}
