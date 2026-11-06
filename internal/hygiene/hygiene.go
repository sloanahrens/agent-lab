// Package hygiene holds the repository hygiene scan. It fails the build when
// the operator's name, or a shape that identifies a person, reaches a tracked
// file. The caller supplies the file system and the file list, so the package
// never walks a directory and makes no network or town call.
package hygiene

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// Finding names the path, the line and the rule. Line is 0 for a finding on
// the whole file, which is a binary file or a blocked word in the path. A line
// finding never carries the matched text. A path finding's Path has each
// blocked word masked, so its message never repeats the word.
type Finding struct {
	Path string
	Line int
	Rule string
}

func (f Finding) String() string {
	if f.Line == 0 {
		return fmt.Sprintf("%s: rule %s", f.Path, f.Rule)
	}
	return fmt.Sprintf("%s:%d: rule %s", f.Path, f.Line, f.Rule)
}

// Rule is a shape rule: Match reports whether a line holds a shape that must
// not be in the repository. Reason says why the rule exists; an allowlist
// entry names the rule it excuses.
type Rule struct {
	Name   string
	Reason string
	Match  func(line string) bool
}

// DefaultRules returns the shape rules every scan runs.
func DefaultRules() []Rule {
	return []Rule{
		{Name: "home-path", Reason: "a home directory path names the account it belongs to", Match: hasHomePath},
		{Name: "email", Reason: "an email address identifies a person", Match: hasRealEmail},
	}
}

var (
	homePathPattern = regexp.MustCompile(`[/](?:Users|home)/[A-Za-z0-9._-]+`)
	// emailPattern requires a last label of at least two letters that starts
	// with a letter, so a@b.c, a@x.1 and a census label such as x@pkg.F are not
	// addresses at all.
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

func hasHomePath(line string) bool {
	return homePathPattern.MatchString(line)
}

// documentedDomains are reserved for documentation. They are matched on whole
// labels: a domain equal to one, or ending in a dot and one, is exempt, so
// example.com.evil.io, example.com-x.io and notexample.com are still findings.
var documentedDomains = []string{"example.com", "example.org", "example.net"}

// reservedLastLabels are the final labels of names reserved for documentation,
// testing and the local host. A domain ending in one is exempt, so
// host.example is not a finding and host.example.com.evil.io is.
var reservedLastLabels = map[string]bool{
	"invalid":   true,
	"example":   true,
	"test":      true,
	"localhost": true,
}

// agentDomain is the domain agent identities use in this town.
const agentDomain = "gastown.local"

// hasRealEmail reports an email address that identifies a person. An address is
// exempt when its domain is reserved for documentation, when its last label is
// reserved, when it is an agent identity on the town's domain, or when it is
// the one ssh-remote shape: the user is exactly git and a path character comes
// right after the colon. Every other address-shaped string, a prose address
// followed by a colon included, is a finding.
func hasRealEmail(line string) bool {
	for _, loc := range emailPattern.FindAllStringIndex(line, -1) {
		addr := line[loc[0]:loc[1]]
		at := strings.LastIndex(addr, "@")
		if at < 0 {
			continue
		}
		if isSSHRemote(addr[:at], line, loc[1]) {
			continue
		}
		if isReservedDomain(strings.ToLower(addr[at+1:])) {
			continue
		}
		return true
	}
	return false
}

// isSSHRemote reports the one colon form the email rule exempts: the user is
// exactly git and a path character comes right after the colon, as in a
// service-account remote. A different user, a space after the colon or the end
// of the line is a finding.
func isSSHRemote(user, line string, end int) bool {
	return strings.EqualFold(user, "git") &&
		end < len(line) && line[end] == ':' &&
		end+1 < len(line) && pathCharacter(line[end+1])
}

// pathCharacter reports whether c can start the path of an ssh remote. A space,
// a quotation mark or a control byte ends the address in prose instead.
func pathCharacter(c byte) bool {
	if c <= ' ' || c == 0x7f {
		return false
	}
	switch c {
	case '"', '\'', '`':
		return false
	}
	return true
}

// isReservedDomain reports whether domain, already lower-cased, is reserved:
// equal to a documentation domain or a subdomain of one, ending in a reserved
// last label, or equal to the agent domain or a subdomain of it. Labels are
// compared whole, so a name that merely contains example, test or the agent
// domain is not reserved.
func isReservedDomain(domain string) bool {
	labels := strings.Split(domain, ".")
	if reservedLastLabels[labels[len(labels)-1]] {
		return true
	}
	for _, reserved := range documentedDomains {
		if domain == reserved || strings.HasSuffix(domain, "."+reserved) {
			return true
		}
	}
	return domain == agentDomain || strings.HasSuffix(domain, "."+agentDomain)
}

const (
	// blockedRule is the rule name a blocked word reports.
	blockedRule = "blocked-word"
	// binaryRule is the rule name a tracked binary file reports.
	binaryRule = "binary-file"
	// maskedWord replaces a blocked word in the path a finding names.
	maskedWord = "[blocked]"
)

// handleHash is the SHA-256 of the GitHub account word that this repository's
// module path and remote URLs carry. It is the one blocked word a GitHub URL
// excuses. A name, an email or a home path on the same line is still a finding.
const handleHash = "e935640741692c6145bec1cafb0069a99f90baa514bf2e3be6b0ce0c0836550c"

// githubURLMarkers mark a line as holding a GitHub URL: a module path or an
// SSH remote. The account word on such a line is a repository coordinate. The
// SSH marker is built from pieces so the email rule does not match the marker
// itself: a service-account remote is email-shaped but names no person.
var githubURLMarkers = []string{"github.com/", "git" + "@github.com:"}

func onGitHubURL(line string) bool {
	for _, m := range githubURLMarkers {
		if strings.Contains(line, m) {
			return true
		}
	}
	return false
}

// wordPattern defines a whole word: a maximal run of Unicode letters and
// digits. Every other character, underscore and hyphen included, separates
// words, so a seat such as crew/<name> and <name>-7fc hold the word <name>, and
// <name>2x does not.
var wordPattern = regexp.MustCompile(`[\p{L}\p{N}]+`)

// isBlockedWord reports whether word is a blocked word on a line. The account
// word on a GitHub URL line is a repository coordinate, not a person, so it is
// not a finding there. Scan and ValidateAllow both use this test, so an excuse
// is judged by the rule the scan actually reports.
func isBlockedWord(word, line string, blocked map[string]bool) bool {
	h := HashWord(word)
	return blocked[h] && !(h == handleHash && onGitHubURL(line))
}

// maskBlockedPath returns path with each blocked word replaced by maskedWord,
// and whether it held one. The word is tested as a whole word, as the content
// scan tests it, and the GitHub URL excuse does not apply: a path names a file,
// not a line.
func maskBlockedPath(path string, blocked map[string]bool) (string, bool) {
	named := false
	masked := wordPattern.ReplaceAllStringFunc(path, func(word string) string {
		if !blocked[HashWord(word)] {
			return word
		}
		named = true
		return maskedWord
	})
	return masked, named
}

// Scan reads each path from fsys and returns the findings. rules are the shape
// rules to run, blocked holds the hashes of the blocked words and allow lists
// the excuses. An unreadable path, an empty blocked set or a malformed excuse
// is an error: the scan never reports a tree it could not read, or one it
// cannot judge, as clean.
func Scan(fsys fs.FS, paths []string, rules []Rule, blocked map[string]bool, allow []AllowEntry) ([]Finding, error) {
	if len(blocked) == 0 {
		return nil, fmt.Errorf("scan: blocked word set is empty")
	}
	for _, a := range allow {
		if problem := a.malformed(); problem != "" {
			return nil, fmt.Errorf("scan: %s", problem)
		}
	}
	var findings []Finding
	seen := make(map[Finding]bool)
	add := func(f Finding, line string) {
		if seen[f] || excused(allow, f, line) {
			return
		}
		seen[f] = true
		findings = append(findings, f)
	}
	for _, path := range paths {
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", path, err)
		}
		// A blocked word in the path is a whole-file finding, whatever the
		// content holds. Renaming the file removes it; no excuse covers it.
		if masked, named := maskBlockedPath(path, blocked); named {
			add(Finding{Path: masked, Rule: blockedRule}, "")
		}
		if bytes.IndexByte(data, 0) >= 0 {
			// A NUL byte means binary. Its content is never hash-scanned: the
			// file is a finding unless an excuse names its path.
			add(Finding{Path: path, Rule: binaryRule}, "")
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			for _, rule := range rules {
				if rule.Match != nil && rule.Match(line) {
					add(Finding{Path: path, Line: i + 1, Rule: rule.Name}, line)
				}
			}
			for _, word := range wordPattern.FindAllString(line, -1) {
				if isBlockedWord(word, line, blocked) {
					add(Finding{Path: path, Line: i + 1, Rule: blockedRule}, line)
				}
			}
		}
	}
	return findings, nil
}

// excused reports whether an allowlist entry covers finding f on a line with
// the given text. A line excuse matches the exact line content by hash; a
// binary excuse matches the whole file by path.
func excused(allow []AllowEntry, f Finding, line string) bool {
	for _, a := range allow {
		if a.Path != f.Path || a.Rule != f.Rule {
			continue
		}
		if a.LineHash == "" {
			if f.Line == 0 {
				return true
			}
			continue
		}
		if f.Line != 0 && a.LineHash == LineHash(line) {
			return true
		}
	}
	return false
}

// HashWord returns the lower-case hex SHA-256 of word, the form in which
// blocked words are stored.
func HashWord(word string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(word)))
	return hex.EncodeToString(sum[:])
}

// LineHash returns the hex SHA-256 of a line's exact content, without its
// newline. An allowlist line entry is keyed by this hash.
func LineHash(line string) string {
	sum := sha256.Sum256([]byte(line))
	return hex.EncodeToString(sum[:])
}

// LoadBlocked reads one SHA-256 hex hash per line, ignoring blank lines and
// lines starting with #. A malformed line, an unreadable file or an empty set
// is an error.
func LoadBlocked(fsys fs.FS, path string) (map[string]bool, error) {
	data, err := fs.ReadFile(fsys, path)
	if err != nil {
		return nil, fmt.Errorf("load blocked %s: %w", path, err)
	}
	blocked := make(map[string]bool)
	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !isHash(line) {
			return nil, fmt.Errorf("%s:%d: not a SHA-256 hex hash", path, i+1)
		}
		blocked[strings.ToLower(line)] = true
	}
	if len(blocked) == 0 {
		return nil, fmt.Errorf("%s: no blocked hashes", path)
	}
	return blocked, nil
}

func isHash(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// AllowEntry excuses one finding. Path is the exact tracked path and is
// required: an entry with no path would excuse the rule everywhere. Reason is
// mandatory. A line excuse (every rule but binary-file) carries LineHash, the
// SHA-256 of the exact line it excuses, so it stops matching when the line
// changes. A binary-file excuse carries no LineHash and excuses the whole file
// by path, which is the only file-scoped excuse the scan allows.
type AllowEntry struct {
	Path     string
	Rule     string
	LineHash string
	Reason   string
}

// malformed returns a problem for an entry that is not a complete, line-scoped
// (or binary, path-scoped) justification, or "" for a well-formed entry.
func (a AllowEntry) malformed() string {
	switch {
	case a.Path == "":
		return "allowlist entry has no path: an empty path would excuse the rule everywhere"
	case !fs.ValidPath(a.Path):
		return fmt.Sprintf("allowlist entry %q is not a repository path", a.Path)
	case strings.TrimSpace(a.Rule) == "":
		return fmt.Sprintf("allowlist entry %q has no rule name", a.Path)
	case strings.TrimSpace(a.Reason) == "":
		return fmt.Sprintf("allowlist entry %q rule %q has no reason", a.Path, a.Rule)
	case a.Rule == binaryRule && a.LineHash != "":
		return fmt.Sprintf("allowlist entry %q: %s excuses the whole file, so it takes no line hash", a.Path, binaryRule)
	case a.Rule != binaryRule && a.LineHash == "":
		return fmt.Sprintf("allowlist entry %q rule %q has no line hash: a file-scoped excuse is refused", a.Path, a.Rule)
	case a.LineHash != "" && !isHash(a.LineHash):
		return fmt.Sprintf("allowlist entry %q rule %q: line hash is not SHA-256 hex", a.Path, a.Rule)
	}
	return ""
}

// ValidateAllow returns one problem per allowlist entry that is not a complete
// justification or that no longer excuses anything: a malformed entry, a path
// that is not a tracked file, a line hash that matches no line of its file, a
// line where the excused rule does not fire, or a binary excuse for a file
// that is not binary. rules and blocked are the ones the scan runs, so a row
// naming a rule the scan no longer reports is refused rather than left to
// excuse nothing.
func ValidateAllow(fsys fs.FS, paths []string, rules []Rule, blocked map[string]bool, allow []AllowEntry) []string {
	var problems []string
	for _, a := range allow {
		if problem := a.malformed(); problem != "" {
			problems = append(problems, problem)
			continue
		}
		if !containsPath(paths, a.Path) {
			problems = append(problems, fmt.Sprintf("allowlist entry %q rule %q matches no tracked file", a.Path, a.Rule))
			continue
		}
		data, err := fs.ReadFile(fsys, a.Path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("allowlist entry %q is unreadable: %v", a.Path, err))
			continue
		}
		if a.Rule == binaryRule {
			if bytes.IndexByte(data, 0) < 0 {
				problems = append(problems, fmt.Sprintf("allowlist entry %q excuses a binary file, but the file is text", a.Path))
			}
			continue
		}
		if !hasLineHash(data, a.LineHash) {
			problems = append(problems, fmt.Sprintf("allowlist entry %q rule %q matches no line: the excused line has changed or is gone", a.Path, a.Rule))
			continue
		}
		if !excuseFires(data, a.LineHash, a.Rule, rules, blocked) {
			problems = append(problems, fmt.Sprintf("allowlist entry %q rule %q does not fire on the excused line: the row is stale", a.Path, a.Rule))
		}
	}
	return problems
}

// excuseFires reports whether the named rule fires on a line whose content has
// the given line hash. An excuse matches any line with that content, so one
// such line is enough.
func excuseFires(data []byte, lineHash, rule string, rules []Rule, blocked map[string]bool) bool {
	for _, line := range strings.Split(string(data), "\n") {
		if LineHash(line) == lineHash && ruleFires(rule, line, rules, blocked) {
			return true
		}
	}
	return false
}

// ruleFires reports whether the named rule reports a finding on line. The
// blocked-word rule uses the same test as Scan, so a blocked-word row Scan
// would need is still accepted; a rule the scan does not run never fires.
func ruleFires(name, line string, rules []Rule, blocked map[string]bool) bool {
	if name == blockedRule {
		for _, word := range wordPattern.FindAllString(line, -1) {
			if isBlockedWord(word, line, blocked) {
				return true
			}
		}
		return false
	}
	for _, r := range rules {
		if r.Name == name {
			return r.Match != nil && r.Match(line)
		}
	}
	return false
}

func containsPath(paths []string, path string) bool {
	for _, p := range paths {
		if p == path {
			return true
		}
	}
	return false
}

func hasLineHash(data []byte, hash string) bool {
	for _, line := range strings.Split(string(data), "\n") {
		if LineHash(line) == hash {
			return true
		}
	}
	return false
}
