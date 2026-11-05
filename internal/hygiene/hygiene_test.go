package hygiene

import (
	"strings"
	"testing"
	"testing/fstest"
)

// The blocked words and the shapes these tests plant are assembled from
// pieces so that this file does not match itself.

func TestBlockedWordsWholeWordAndNeverEchoed(t *testing.T) {
	word := "Sl" + "oan"
	blocked := map[string]bool{HashWord(word): true}
	files := fstest.MapFS{
		"doc.txt":    &fstest.MapFile{Data: []byte(word + "ish\n" + word + "\n")},
		"go.mod":     &fstest.MapFile{Data: []byte("module git" + "hub.com/" + word + "/agent-lab\n")},
		"remote.txt": &fstest.MapFile{Data: []byte("origin git" + "@git" + "hub.com:" + word + "/agent-lab\n")},
	}
	findings, err := Scan(files, []string{"doc.txt", "go.mod", "remote.txt"}, nil, blocked, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %v, want only the whole word on doc.txt line 2", findings)
	}
	if findings[0].Path != "doc.txt" || findings[0].Line != 2 || findings[0].Rule != blockedRule {
		t.Fatalf("finding = %v, want doc.txt:2 rule %s", findings[0], blockedRule)
	}
	if strings.Contains(strings.ToLower(findings[0].String()), strings.ToLower(word)) {
		t.Fatalf("finding %q repeats the matched text", findings[0])
	}
	if _, err := Scan(files, []string{"doc.txt"}, nil, map[string]bool{}, nil); err == nil {
		t.Fatal("an empty blocked set must be refused")
	}
	if _, err := Scan(files, []string{"missing.txt"}, nil, blocked, nil); err == nil {
		t.Fatal("an unreadable path must fail the scan")
	}
}

func TestShapeRules(t *testing.T) {
	blocked := map[string]bool{HashWord("zz" + "zz"): true}
	lines := []string{
		"/ho" + "me/" + "placeholder",
		"/Us" + "ers/" + "someone",
		"us" + "er@" + "realmail" + "." + "com",
		"us" + "er@" + "example" + "." + "com",
		"us" + "er@" + "host" + "." + "test",
		"us" + "er@" + "host" + "." + "invalid",
	}
	files := fstest.MapFS{
		"doc.txt": &fstest.MapFile{Data: []byte(strings.Join(lines, "\n"))},
	}
	findings, err := Scan(files, []string{"doc.txt"}, DefaultRules(), blocked, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := map[int]string{1: "home-path", 2: "home-path", 3: "email"}
	if len(findings) != len(want) {
		t.Fatalf("findings = %v, want %d", findings, len(want))
	}
	for _, f := range findings {
		if want[f.Line] != f.Rule {
			t.Errorf("finding %v, want rule %q on that line", f, want[f.Line])
		}
	}
}

func TestAllowlistIsValid(t *testing.T) {
	paths := trackedPaths(t, repoRoot(t))
	if problems := ValidateAllow(testAllowlist, paths); len(problems) != 0 {
		t.Fatalf("shipped allowlist: %s", strings.Join(problems, "; "))
	}
	tests := []struct {
		name  string
		allow []AllowEntry
		want  string
	}{
		{
			name:  "empty reason is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: "home-path", Reason: " "}},
			want:  "has no reason",
		},
		{
			name:  "entry with no rule name is rejected",
			allow: []AllowEntry{{Path: "a.go", Reason: "placeholder"}},
			want:  "has no rule name",
		},
		{
			name:  "entry matching no tracked file is rejected",
			allow: []AllowEntry{{Path: "gone.go", Rule: "home-path", Reason: "placeholder"}},
			want:  "matches no tracked file",
		},
		{
			name:  "justified entry is accepted",
			allow: []AllowEntry{{Path: "a.go", Rule: "home-path", Reason: "placeholder"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := ValidateAllow(tt.allow, []string{"a.go"})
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

func TestLoadBlocked(t *testing.T) {
	hash := HashWord("Sl" + "oan")
	if hash != "be034c581744e2d11ae7547f0ab239dd53e4b99b1aee041d98f4ace02cf38c5a" {
		t.Fatalf("HashWord = %s, want the stored hash", hash)
	}
	files := fstest.MapFS{
		"blocked.sha256": &fstest.MapFile{Data: []byte("# comment\n\n" + hash + "\n")},
	}
	blocked, err := LoadBlocked(files, "blocked.sha256")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !blocked[hash] {
		t.Fatalf("blocked = %v, want %s", blocked, hash)
	}
	bad := []struct {
		name string
		data string
	}{
		{"line that is not hex", "zzzz\n"},
		{"line of the wrong length", "abc\n"},
		{"file with no hashes", "# only a comment\n\n"},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			files := fstest.MapFS{"blocked.sha256": &fstest.MapFile{Data: []byte(tt.data)}}
			if _, err := LoadBlocked(files, "blocked.sha256"); err == nil {
				t.Fatal("want an error")
			}
		})
	}
	if _, err := LoadBlocked(files, "missing.sha256"); err == nil {
		t.Fatal("an unreadable blocked file must fail")
	}
}
