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

func TestLoadProgressAbsentFileEmptyMap(t *testing.T) {
	t.Parallel()
	got, err := LoadProgress(filepath.Join(t.TempDir(), "progress.jsonl"), ProgressKey{})
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("want empty map and no error, got %v, %v", got, err)
	}
}

func TestLoadProgressIOErrorReturned(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "dir")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ro := filepath.Join(t.TempDir(), "ro.jsonl")
	if err := os.WriteFile(ro, []byte("{}"), 0o400); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, ro} {
		if _, err := LoadProgress(p, ProgressKey{}); err == nil || !strings.Contains(err.Error(), p) {
			t.Fatalf("want an error naming %s, got %v", p, err)
		}
	}
}

func TestLoadProgressCutOffFinalLineTruncated(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "progress.jsonl")
	want := ProgressKey{Rig: "demo", Seed: 7, LedgerSHA256: "abc", MinLandedAt: "2026-01-01T00:00:00Z"}
	line, err := json.Marshal(ProgressEntry{Rig: want.Rig, Seed: want.Seed, LedgerSHA256: want.LedgerSHA256, MinLandedAt: want.MinLandedAt, LandedCommit: "aaa"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(line, []byte("\n{\"rig\":\"demo\"")...), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadProgress(p, want)
	b, rerr := os.ReadFile(p)
	if err != nil || len(got) != 1 || rerr != nil || string(b) != string(line)+"\n" {
		t.Fatalf("cut-off line not ignored or not truncated: %v, %v, %q, %v", got, err, b, rerr)
	}
	if err := AppendProgress(p, ProgressEntry{Rig: want.Rig, Seed: want.Seed, LedgerSHA256: want.LedgerSHA256, MinLandedAt: want.MinLandedAt, LandedCommit: "bbb"}); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadProgress(p, want); err != nil || len(got) != 2 {
		t.Fatalf("append after truncation does not parse: %v, %v", got, err)
	}
}

func TestLoadProgressOtherVerifySettingsIsDifferentRun(t *testing.T) {
	t.Parallel()
	const old = `{"rig":"demo","seed":7,"ledger_sha256":"abc","min_landed_at":"2026-01-01T00:00:00Z","landed_commit":"aaa"}`
	written, err := json.Marshal(ProgressEntry{Rig: "demo", Seed: 7, LedgerSHA256: "abc", MinLandedAt: "2026-01-01T00:00:00Z", LandedCommit: "aaa", VerifySHA256: "1111"})
	if err != nil {
		t.Fatal(err)
	}
	rows := []struct{ name, line string }{
		{"changed verify settings", string(written)},
		{"old line without the field", old},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "progress.jsonl")
			if err := os.WriteFile(p, []byte(r.line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			want := ProgressKey{Rig: "demo", Seed: 7, LedgerSHA256: "abc", MinLandedAt: "2026-01-01T00:00:00Z", VerifySHA256: "2222"}
			if _, err := LoadProgress(p, want); err == nil || !strings.Contains(err.Error(), "entry belongs to a different run") {
				t.Fatalf("want the different-run error, got %v", err)
			}
		})
	}
}

func TestLoadProgressBadLineErrors(t *testing.T) {
	t.Parallel()
	want := ProgressKey{Rig: "demo", Seed: 7, LedgerSHA256: "abc", MinLandedAt: "2026-01-01T00:00:00Z"}
	good := `{"rig":"demo","seed":7,"ledger_sha256":"abc","min_landed_at":"2026-01-01T00:00:00Z","landed_commit":"aaa"}`
	rows := []struct{ name, line string }{
		{"unparsable", `{"rig":`},
		{"rig", `{"rig":"other","seed":7,"ledger_sha256":"abc","min_landed_at":"2026-01-01T00:00:00Z","landed_commit":"bbb"}`},
		{"seed", `{"rig":"demo","seed":8,"ledger_sha256":"abc","min_landed_at":"2026-01-01T00:00:00Z","landed_commit":"bbb"}`},
		{"ledger", `{"rig":"demo","seed":7,"ledger_sha256":"def","min_landed_at":"2026-01-01T00:00:00Z","landed_commit":"bbb"}`},
		{"cutoff", `{"rig":"demo","seed":7,"ledger_sha256":"abc","min_landed_at":"2026-02-02T00:00:00Z","landed_commit":"bbb"}`},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(t.TempDir(), "progress.jsonl")
			if err := os.WriteFile(p, []byte(string(good)+"\n"+r.line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadProgress(p, want); err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "line 2") {
				t.Fatalf("want an error naming %s line 2, got %v", p, err)
			}
		})
	}
}
