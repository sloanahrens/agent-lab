package hygiene

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// The blocked words and the shapes these tests plant are assembled from
// pieces so that this file does not match itself. These tests are hermetic:
// they scan in-memory file sets and never read the repository.
const (
	plantedName   = "Sl" + "oan"
	plantedHandle = "slo" + "anahrens"
)

// scanLine scans one line of an in-memory file and returns its findings.
func scanLine(t *testing.T, line string, rules []Rule, blocked map[string]bool) []Finding {
	t.Helper()
	files := fstest.MapFS{"a.txt": &fstest.MapFile{Data: []byte(line)}}
	findings, err := Scan(files, []string{"a.txt"}, rules, blocked, nil)
	if err != nil {
		t.Fatalf("scan %q: %v", line, err)
	}
	return findings
}

func ruleNames(findings []Finding) []string {
	var names []string
	for _, f := range findings {
		names = append(names, f.Rule)
	}
	return names
}

func TestScanReportsFindings(t *testing.T) {
	files := fstest.MapFS{
		"notes.txt": &fstest.MapFile{Data: []byte(
			"plain line\n" +
				"name " + plantedName + "\n" +
				"home /ho" + "me/placeholder\n" +
				"mail someone@realmail" + ".com\n")},
		"image.png": &fstest.MapFile{Data: []byte("\x89PNG\x00" + plantedName + "\n")},
	}
	blocked := map[string]bool{HashWord(plantedName): true}
	findings, err := Scan(files, []string{"notes.txt", "image.png"}, DefaultRules(), blocked, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := []Finding{
		{Path: "notes.txt", Line: 2, Rule: blockedRule},
		{Path: "notes.txt", Line: 3, Rule: "home-path"},
		{Path: "notes.txt", Line: 4, Rule: "email"},
		{Path: "image.png", Rule: binaryRule},
	}
	if !reflect.DeepEqual(findings, want) {
		t.Fatalf("findings = %v, want %v", findings, want)
	}
	for _, f := range findings {
		if strings.Contains(strings.ToLower(f.String()), strings.ToLower(plantedName)) {
			t.Fatalf("finding %q repeats the matched text", f)
		}
	}
}

func TestBlockedWordsWholeWord(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName): true}
	tests := []struct {
		name     string
		line     string
		findings int
	}{
		{"longer letter run is not a finding", plantedName + "2x", 0},
		{"letter run before the word is not a finding", "x" + plantedName, 0},
		{"accented letter extends the word", plantedName + "é", 0},
		{"slash separates words", "crew/" + plantedName, 1},
		{"hyphen separates words", plantedName + "-7fc", 1},
		{"underscore separates words", plantedName + "_x", 1},
		{"match is case-insensitive", strings.ToUpper(plantedName), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			findings := scanLine(t, tt.line, nil, blocked)
			if len(findings) != tt.findings {
				t.Fatalf("findings = %v, want %d", findings, tt.findings)
			}
			for _, f := range findings {
				if f.Rule != blockedRule || f.Line != 1 {
					t.Fatalf("finding = %v, want line 1 rule %s", f, blockedRule)
				}
			}
		})
	}
}

// TestLineExcuseCoversOnlyTheHandle checks the GitHub URL excuse: a line that
// holds a GitHub URL excuses the account word and nothing else on that line.
func TestLineExcuseCoversOnlyTheHandle(t *testing.T) {
	if HashWord(plantedHandle) != handleHash {
		t.Fatalf("handleHash is not the hash of the account word")
	}
	blocked := map[string]bool{HashWord(plantedName): true, handleHash: true}
	tests := []struct {
		name  string
		line  string
		rules []string
	}{
		{"account word on a module path", "module github.com/" + plantedHandle + "/agent-lab", nil},
		{"account word on an SSH remote", "origin git" + "@github.com:" + plantedHandle + "/agent-lab.git", nil},
		{"name on a module path is a finding", "module github.com/" + plantedName + "/agent-lab", []string{blockedRule}},
		{"name on the same line as the handle is a finding", "github.com/" + plantedHandle + " " + plantedName, []string{blockedRule}},
		{"account word off a URL line is a finding", "crew/" + plantedHandle, []string{blockedRule}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ruleNames(scanLine(t, tt.line, nil, blocked))
			if !reflect.DeepEqual(got, tt.rules) {
				t.Fatalf("rules = %v, want %v", got, tt.rules)
			}
		})
	}

	// A home path and an email on a GitHub URL line are still findings.
	shape := []struct {
		name string
		line string
		rule string
	}{
		{"home path on a URL line", "github.com/" + plantedHandle + " /ho" + "me/someone", "home-path"},
		{"email on a URL line", "github.com/" + plantedHandle + " someone@real" + "mail.com", "email"},
	}
	for _, tt := range shape {
		t.Run(tt.name, func(t *testing.T) {
			got := ruleNames(scanLine(t, tt.line, DefaultRules(), blocked))
			if !reflect.DeepEqual(got, []string{tt.rule}) {
				t.Fatalf("rules = %v, want only %s", got, tt.rule)
			}
		})
	}
}

// TestLineExcuseCoversOnlyItsLine checks that a line excuse silences the excused
// line and nothing else: the same shape on another line of the file is still a
// finding.
func TestLineExcuseCoversOnlyItsLine(t *testing.T) {
	const excused = "home /ho" + "me/placeholder"
	files := fstest.MapFS{
		"a.txt": &fstest.MapFile{Data: []byte(excused + "\nother /ho" + "me/someone\n")},
	}
	allow := []AllowEntry{{Path: "a.txt", Rule: "home-path", LineHash: LineHash(excused), Reason: "placeholder"}}
	blocked := map[string]bool{HashWord(plantedName): true}
	findings, err := Scan(files, []string{"a.txt"}, DefaultRules(), blocked, allow)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := []Finding{{Path: "a.txt", Line: 2, Rule: "home-path"}}
	if !reflect.DeepEqual(findings, want) {
		t.Fatalf("findings = %v, want %v", findings, want)
	}
}

// TestTrackedBinaryIsAFinding checks that a binary file is a finding unless a
// path excuse names it, and that its content is never scanned for words.
func TestTrackedBinaryIsAFinding(t *testing.T) {
	files := fstest.MapFS{
		"logo.bin": &fstest.MapFile{Data: []byte("\x00" + plantedName + "\n")},
	}
	blocked := map[string]bool{HashWord(plantedName): true}
	paths := []string{"logo.bin"}

	findings, err := Scan(files, paths, DefaultRules(), blocked, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := []Finding{{Path: "logo.bin", Rule: binaryRule}}
	if !reflect.DeepEqual(findings, want) {
		t.Fatalf("findings = %v, want %v (and no blocked-word finding: content is not scanned)", findings, want)
	}

	allow := []AllowEntry{{Path: "logo.bin", Rule: binaryRule, Reason: "image asset"}}
	findings, err = Scan(files, paths, DefaultRules(), blocked, allow)
	if err != nil {
		t.Fatalf("scan with path excuse: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("findings = %v, want none under a path excuse", findings)
	}
}

// TestScanRefusesUnjudgeableInput checks each branch where the scan must return
// an error rather than report a tree as clean.
func TestScanRefusesUnjudgeableInput(t *testing.T) {
	files := fstest.MapFS{"a.txt": &fstest.MapFile{Data: []byte("text\n")}}
	blocked := map[string]bool{HashWord(plantedName): true}
	hash := LineHash("text")
	tests := []struct {
		name    string
		paths   []string
		blocked map[string]bool
		allow   []AllowEntry
	}{
		{"empty blocked set", []string{"a.txt"}, map[string]bool{}, nil},
		{"unreadable path", []string{"missing.txt"}, blocked, nil},
		{"excuse with no path", []string{"a.txt"}, blocked, []AllowEntry{{Rule: "home-path", LineHash: hash, Reason: "p"}}},
		{"file-scoped home-path excuse", []string{"a.txt"}, blocked, []AllowEntry{{Path: "a.txt", Rule: "home-path", Reason: "p"}}},
		{"binary excuse carrying a line hash", []string{"a.txt"}, blocked, []AllowEntry{{Path: "a.txt", Rule: binaryRule, LineHash: hash, Reason: "p"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Scan(files, tt.paths, DefaultRules(), tt.blocked, tt.allow); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestAllowlistIsValid(t *testing.T) {
	files := fstest.MapFS{
		"a.go":     &fstest.MapFile{Data: []byte("package a\n// home\n")},
		"logo.bin": &fstest.MapFile{Data: []byte("\x00\x01")},
	}
	paths := []string{"a.go", "logo.bin"}
	hash := LineHash("// home")
	tests := []struct {
		name  string
		allow []AllowEntry
		want  string
	}{
		{
			name:  "justified line entry is accepted",
			allow: []AllowEntry{{Path: "a.go", Rule: "home-path", LineHash: hash, Reason: "placeholder"}},
		},
		{
			name:  "justified binary entry is accepted",
			allow: []AllowEntry{{Path: "logo.bin", Rule: binaryRule, Reason: "image asset"}},
		},
		{
			name:  "empty reason is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: "home-path", LineHash: hash, Reason: " "}},
			want:  "has no reason",
		},
		{
			name:  "entry with no rule name is rejected",
			allow: []AllowEntry{{Path: "a.go", LineHash: hash, Reason: "placeholder"}},
			want:  "has no rule name",
		},
		{
			name:  "empty path is rejected",
			allow: []AllowEntry{{Rule: "home-path", LineHash: hash, Reason: "placeholder"}},
			want:  "has no path",
		},
		{
			name:  "file-scoped excuse for a home path is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: "home-path", Reason: "placeholder"}},
			want:  "file-scoped excuse is refused",
		},
		{
			name:  "file-scoped excuse for a blocked word is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: blockedRule, Reason: "placeholder"}},
			want:  "file-scoped excuse is refused",
		},
		{
			name:  "stale line hash is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: "home-path", LineHash: LineHash("gone"), Reason: "placeholder"}},
			want:  "matches no line",
		},
		{
			name:  "path matching no tracked file is rejected",
			allow: []AllowEntry{{Path: "gone.go", Rule: "home-path", LineHash: hash, Reason: "placeholder"}},
			want:  "matches no tracked file",
		},
		{
			name:  "binary excuse for a text file is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: binaryRule, Reason: "image asset"}},
			want:  "is text",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := ValidateAllow(files, paths, tt.allow)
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

func TestLoadBlocked(t *testing.T) {
	hash := HashWord(plantedName)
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
