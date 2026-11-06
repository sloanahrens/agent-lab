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

// planted joins pieces into a fixture value. Every address, home path and
// blocked word in these tests is built this way, so no line of this file
// forms the shape it plants and the tree scan never flags the tests.
func planted(pieces ...string) string {
	return strings.Join(pieces, "")
}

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
	home := "// /ho" + "me/placeholder"
	blockedWordLine := "// " + plantedName
	files := fstest.MapFS{
		"a.go":     &fstest.MapFile{Data: []byte("package a\n" + home + "\n" + blockedWordLine + "\n")},
		"logo.bin": &fstest.MapFile{Data: []byte("\x00\x01")},
	}
	paths := []string{"a.go", "logo.bin"}
	blocked := map[string]bool{HashWord(plantedName): true}
	hash := LineHash(home)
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
			name:  "row whose rule does not fire on its line is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: "email", LineHash: hash, Reason: "placeholder"}},
			want:  "does not fire",
		},
		{
			name:  "row naming no known rule is rejected",
			allow: []AllowEntry{{Path: "a.go", Rule: "no-such-rule", LineHash: hash, Reason: "placeholder"}},
			want:  "does not fire",
		},
		{
			name:  "blocked-word row whose word is on the line is accepted",
			allow: []AllowEntry{{Path: "a.go", Rule: blockedRule, LineHash: LineHash(blockedWordLine), Reason: "fixture"}},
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
			problems := ValidateAllow(files, paths, DefaultRules(), blocked, tt.allow)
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

// TestAnAddressFollowedByAColonInProseIsAFinding checks the email rule's exact
// exemptions: documentation domains and reserved last labels matched on whole
// labels, agent identities on the town's domain, and the one ssh-remote shape.
// Every other address-shaped string is a finding, and a string whose last label
// is not a real top-level label is not an address at all.
func TestAnAddressFollowedByAColonInProseIsAFinding(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName): true}
	tests := []struct {
		name      string
		line      string
		isFinding bool
	}{
		{"documentation .com", "mail " + planted("writer@", "example", ".com"), false},
		{"documentation .org", "mail " + planted("writer@", "example", ".org"), false},
		{"documentation .net", "mail " + planted("writer@", "example", ".net"), false},
		{"a domain below a documentation domain", "mail " + planted("writer@", "build.example", ".com"), false},
		{"a .test domain", "mail " + planted("writer@", "build", ".test"), false},
		{"a .invalid domain", "mail " + planted("writer@", "build", ".invalid"), false},
		{"a .localhost domain", "mail " + planted("writer@", "build", ".localhost"), false},
		{"an example last label", "mail " + planted("a@", "x", ".example"), false},
		{"a one-letter last label", "mail " + planted("a@", "b", ".c"), false},
		{"a numeric last label", "mail " + planted("a@", "x", ".1"), false},
		{"a one-letter census label", "run " + planted("x@", "pkg", ".F"), false},
		{"a bare reserved name", "host" + ".example", false},
		{"credentials in a URL", "url https://" + planted("user:password@", "127.0.0.1") + "/path", false},
		{"an agent identity", "mail " + planted("writer@", "gastown", ".local"), false},
		{"an agent identity below the agent domain", "mail " + planted("writer@", "crew.gastown", ".local"), false},
		{"an ssh remote with a path", "clone " + planted("git@", "github", ".com") + ":owner/repo.git", false},
		{"an address followed by a colon in prose", "contact " + planted("writer@", "acme", ".io") + ": now", true},
		{"an ssh user with nothing after the colon", "remote " + planted("git@", "github", ".com") + ":", true},
		{"an ssh user with a space after the colon", "remote " + planted("git@", "github", ".com") + ": next", true},
		{"a non-git user on a remote", "clone " + planted("writer@", "github", ".com") + ":owner/repo.git", true},
		{"a user ending in git on a remote", "clone " + planted("xgit@", "github", ".com") + ":owner/repo.git", true},
		{"a user starting with git on a remote", "clone " + planted("gitx@", "github", ".com") + ":owner/repo.git", true},
		{"a documentation domain with an evil suffix", "mail " + planted("a@", "example.com.evil", ".io"), true},
		{"a documentation label inside an evil domain", "mail " + planted("a@", "example.evil", ".io"), true},
		{"a domain that only contains example", "mail " + planted("a@", "notexample", ".com"), true},
		{"a documentation domain with an evil hyphenated suffix", "mail " + planted("a@", "example.com-x", ".io"), true},
		{"a reserved last label in the middle", "mail " + planted("a@", "x.invalid", ".io"), true},
		{"a domain that only contains test", "mail " + planted("a@", "testing", ".io"), true},
		{"a documentation label above an evil domain", "mail " + planted("a@", "host.example.com.evil", ".io"), true},
		{"an agent domain with an evil suffix", "mail " + planted("a@", "gastown.local.evil", ".io"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ruleNames(scanLine(t, tt.line, DefaultRules(), blocked))
			want := []string(nil)
			if tt.isFinding {
				want = []string{"email"}
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("rules = %v, want %v on the planted line", got, want)
			}
		})
	}
}

// TestAllowedBlockedWordRowStillClearsItsFinding checks that the allowlist
// validation added for shape rules does not refuse a blocked-word row: a row
// with the excused line's hash and a reason clears that line's finding and no
// other, and a row whose line changed, or whose reason is empty, is refused.
func TestAllowedBlockedWordRowStillClearsItsFinding(t *testing.T) {
	const excused = "keep " + plantedName
	other := "other " + plantedName
	files := fstest.MapFS{
		"a.txt": &fstest.MapFile{Data: []byte(excused + "\n" + other + "\n")},
	}
	paths := []string{"a.txt"}
	blocked := map[string]bool{HashWord(plantedName): true}
	allow := []AllowEntry{{Path: "a.txt", Rule: blockedRule, LineHash: LineHash(excused), Reason: "fixture"}}

	if problems := ValidateAllow(files, paths, DefaultRules(), blocked, allow); len(problems) != 0 {
		t.Fatalf("problems = %v, want none: a valid blocked-word row must still excuse its line", problems)
	}
	findings, err := Scan(files, paths, DefaultRules(), blocked, allow)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := []Finding{{Path: "a.txt", Line: 2, Rule: blockedRule}}
	if !reflect.DeepEqual(findings, want) {
		t.Fatalf("findings = %v, want %v", findings, want)
	}

	changed := fstest.MapFS{
		"a.txt": &fstest.MapFile{Data: []byte("changed " + plantedName + "\n" + other + "\n")},
	}
	problems := ValidateAllow(changed, paths, DefaultRules(), blocked, allow)
	if len(problems) != 1 || !strings.Contains(problems[0], "matches no line") {
		t.Fatalf("problems = %v, want one saying the excused line changed", problems)
	}

	emptyReason := []AllowEntry{{Path: "a.txt", Rule: blockedRule, LineHash: LineHash(excused), Reason: " "}}
	problems = ValidateAllow(files, paths, DefaultRules(), blocked, emptyReason)
	if len(problems) != 1 || !strings.Contains(problems[0], "has no reason") {
		t.Fatalf("problems = %v, want one saying the reason is empty", problems)
	}
	if _, err := Scan(files, paths, DefaultRules(), blocked, emptyReason); err == nil {
		t.Fatal("scan with an excuse that has no reason must fail")
	}
}

// TestAStaleRowForAFixedLineIsRefusedEvenWhenTheLineIsStillThere checks that a
// row is stale when its rule no longer fires on the excused line, even though
// the line and its hash are unchanged.
func TestAStaleRowForAFixedLineIsRefusedEvenWhenTheLineIsStillThere(t *testing.T) {
	const line = "// /ho" + "me/placeholder"
	files := fstest.MapFS{
		"a.go": &fstest.MapFile{Data: []byte("package a\n" + line + "\n")},
	}
	paths := []string{"a.go"}
	blocked := map[string]bool{HashWord(plantedName): true}
	hash := LineHash(line)

	stale := []AllowEntry{{Path: "a.go", Rule: "email", LineHash: hash, Reason: "placeholder"}}
	problems := ValidateAllow(files, paths, DefaultRules(), blocked, stale)
	if len(problems) != 1 || !strings.Contains(problems[0], "does not fire") {
		t.Fatalf("problems = %v, want one saying the rule does not fire on the excused line", problems)
	}

	live := []AllowEntry{{Path: "a.go", Rule: "home-path", LineHash: hash, Reason: "placeholder"}}
	if problems := ValidateAllow(files, paths, DefaultRules(), blocked, live); len(problems) != 0 {
		t.Fatalf("problems = %v, want none for the rule that does fire", problems)
	}
}

// pathScan scans in-memory files at paths, each with clean content, and returns
// the findings.
func pathScan(t *testing.T, paths []string, blocked map[string]bool) []Finding {
	t.Helper()
	files := fstest.MapFS{}
	for _, p := range paths {
		files[p] = &fstest.MapFile{Data: []byte("clean\n")}
	}
	findings, err := Scan(files, paths, DefaultRules(), blocked, nil)
	if err != nil {
		t.Fatalf("scan %v: %v", paths, err)
	}
	return findings
}

// TestBlockedWordInATrackedPathIsAFinding checks that a blocked word in a
// tracked path is one whole-file finding per path, even when the content is
// clean. The message masks the word, so it never repeats the matched text.
func TestBlockedWordInATrackedPathIsAFinding(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName): true}
	paths := []string{
		"docs/" + plantedName + "-notes.md",
		"crew/" + plantedName + "/readme.md",
		"docs/" + plantedName + "/" + plantedName + ".md",
	}
	findings := pathScan(t, paths, blocked)
	want := []Finding{
		{Path: "docs/[blocked]-notes.md", Rule: blockedRule},
		{Path: "crew/[blocked]/readme.md", Rule: blockedRule},
		{Path: "docs/[blocked]/[blocked].md", Rule: blockedRule},
	}
	if !reflect.DeepEqual(findings, want) {
		t.Fatalf("findings = %v, want %v", findings, want)
	}
	for _, f := range findings {
		if strings.Contains(strings.ToLower(f.String()), strings.ToLower(plantedName)) {
			t.Fatalf("finding %q repeats the matched word", f)
		}
	}
}

// TestHandleExcuseDoesNotCoverAPath checks that the GitHub account word, which
// a URL line excuses, is still a finding in a path: the excuse is for a line,
// and a path names a file.
func TestHandleExcuseDoesNotCoverAPath(t *testing.T) {
	blocked := map[string]bool{handleHash: true}
	findings := pathScan(t, []string{"crew/" + plantedHandle + "/readme.md"}, blocked)
	want := []Finding{{Path: "crew/[blocked]/readme.md", Rule: blockedRule}}
	if !reflect.DeepEqual(findings, want) {
		t.Fatalf("findings = %v, want %v", findings, want)
	}
}

// TestPathWordRuleIsWholeWord checks that the path rule applies the content
// scan's whole-word test: the word inside a longer run of letters and digits is
// not a finding, and the word between separators is.
func TestPathWordRuleIsWholeWord(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName): true}
	tests := []struct {
		name     string
		path     string
		findings int
	}{
		{"longer letter run is not a finding", "docs/" + plantedName + "2x.md", 0},
		{"letter run before the word is not a finding", "docs/x" + plantedName + ".md", 0},
		{"accented letter extends the word", "docs/" + plantedName + "é.md", 0},
		{"hyphen separates words", "docs/" + plantedName + "-notes.md", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			findings := pathScan(t, []string{tt.path}, blocked)
			if len(findings) != tt.findings {
				t.Fatalf("findings = %v, want %d", findings, tt.findings)
			}
		})
	}
}

// TestCleanPathsStillPass checks that paths with no blocked word give no
// finding, and that a scan holding one blocked path and one clean path gives
// exactly one finding.
func TestCleanPathsStillPass(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName): true}
	if findings := pathScan(t, []string{"docs/notes.md", "crew/readme.md"}, blocked); len(findings) != 0 {
		t.Fatalf("findings = %v, want none", findings)
	}
	findings := pathScan(t, []string{"docs/" + plantedName + ".md", "docs/plain.md"}, blocked)
	want := []Finding{{Path: "docs/[blocked].md", Rule: blockedRule}}
	if !reflect.DeepEqual(findings, want) {
		t.Fatalf("findings = %v, want %v", findings, want)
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
