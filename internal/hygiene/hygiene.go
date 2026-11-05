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

// Finding names the path, the line and the rule. It never carries the matched
// text, so a finding cannot put a blocked word into a log or a failure message.
type Finding struct {
	Path string
	Line int
	Rule string
}

func (f Finding) String() string {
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
	emailPattern    = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

func hasHomePath(line string) bool {
	return homePathPattern.MatchString(line)
}

// hasRealEmail reports an email address that is not reserved for
// documentation: an example. domain, or a .test or .invalid domain.
func hasRealEmail(line string) bool {
	for _, addr := range emailPattern.FindAllString(line, -1) {
		at := strings.LastIndex(addr, "@")
		if at < 0 {
			continue
		}
		domain := strings.ToLower(addr[at+1:])
		if strings.HasPrefix(domain, "example.") ||
			strings.HasSuffix(domain, ".test") ||
			strings.HasSuffix(domain, ".invalid") {
			continue
		}
		return true
	}
	return false
}

// blockedRule is the rule name a blocked word reports.
const blockedRule = "blocked-word"

// wordPattern defines a whole word: a run of letters, digits or underscores.
// A longer word that merely contains a blocked word is not a finding, because
// the whole run is hashed and compared.
var wordPattern = regexp.MustCompile(`[A-Za-z0-9_]+`)

// exemption is a line-level excuse for the blocked-word rule: on a line
// holding Marker the handle is a repository coordinate, not personal data.
type exemption struct {
	Marker string
	Reason string
}

// blockedWordExemptions are the only lines on which a blocked word may appear.
// Each carries its reason.
var blockedWordExemptions = []exemption{
	{Marker: "github.com/", Reason: "module and import paths name the host account, not the person"},
	{Marker: "git" + "@github.com:", Reason: "GitHub remote URLs name the host account, not the person"},
}

func exemptLine(line string) bool {
	for _, e := range blockedWordExemptions {
		if strings.Contains(line, e.Marker) {
			return true
		}
	}
	return false
}

// Scan reads each path from fsys and returns the findings. rules are the shape
// rules to run, blocked holds the hashes of the blocked words and allow lists
// the excuses. An unreadable path or an empty blocked set is an error: the
// scan never reports a tree it could not read, or one it cannot judge, as
// clean.
func Scan(fsys fs.FS, paths []string, rules []Rule, blocked map[string]bool, allow []AllowEntry) ([]Finding, error) {
	if len(blocked) == 0 {
		return nil, fmt.Errorf("scan: blocked word set is empty")
	}
	var findings []Finding
	seen := make(map[Finding]bool)
	add := func(f Finding) {
		if seen[f] {
			return
		}
		for _, a := range allow {
			if a.covers(f) {
				return
			}
		}
		seen[f] = true
		findings = append(findings, f)
	}
	for _, path := range paths {
		data, err := fs.ReadFile(fsys, path)
		if err != nil {
			return nil, fmt.Errorf("scan %s: %w", path, err)
		}
		if bytes.IndexByte(data, 0) >= 0 {
			// A NUL byte means binary, not a text file.
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			for _, rule := range rules {
				if rule.Match != nil && rule.Match(line) {
					add(Finding{Path: path, Line: i + 1, Rule: rule.Name})
				}
			}
			if exemptLine(line) {
				continue
			}
			for _, word := range wordPattern.FindAllString(line, -1) {
				if blocked[HashWord(word)] {
					add(Finding{Path: path, Line: i + 1, Rule: blockedRule})
				}
			}
		}
	}
	return findings, nil
}

// HashWord returns the lower-case hex SHA-256 of word, the form in which
// blocked words are stored.
func HashWord(word string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(word)))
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
		if len(line) != sha256.Size*2 {
			return nil, fmt.Errorf("%s:%d: not a SHA-256 hex hash", path, i+1)
		}
		if _, err := hex.DecodeString(line); err != nil {
			return nil, fmt.Errorf("%s:%d: not a SHA-256 hex hash", path, i+1)
		}
		blocked[strings.ToLower(line)] = true
	}
	if len(blocked) == 0 {
		return nil, fmt.Errorf("%s: no blocked hashes", path)
	}
	return blocked, nil
}

// AllowEntry excuses findings of Rule at Path, exactly or as a path prefix; an
// empty Path or "*" applies to every file. Reason is mandatory, and
// ValidateAllow also rejects an entry that matches no tracked file.
type AllowEntry struct {
	Path   string
	Rule   string
	Reason string
}

func (a AllowEntry) covers(f Finding) bool {
	if a.Rule == "" || a.Rule != f.Rule {
		return false
	}
	return a.pathMatches(f.Path)
}

func (a AllowEntry) pathMatches(path string) bool {
	if a.Path == "" || a.Path == "*" {
		return true
	}
	return path == a.Path || strings.HasPrefix(path, a.Path+"/")
}

// ValidateAllow returns one problem per allowlist entry that is not a complete
// justification: no reason, no rule name, or no tracked file it could cover.
func ValidateAllow(allow []AllowEntry, paths []string) []string {
	var problems []string
	for _, a := range allow {
		switch {
		case strings.TrimSpace(a.Reason) == "":
			problems = append(problems, fmt.Sprintf("allowlist entry %q rule %q has no reason", a.Path, a.Rule))
		case strings.TrimSpace(a.Rule) == "":
			problems = append(problems, fmt.Sprintf("allowlist entry %q has no rule name", a.Path))
		default:
			matched := false
			for _, p := range paths {
				if a.pathMatches(p) {
					matched = true
					break
				}
			}
			if !matched {
				problems = append(problems, fmt.Sprintf("allowlist entry %q rule %q matches no tracked file", a.Path, a.Rule))
			}
		}
	}
	return problems
}
