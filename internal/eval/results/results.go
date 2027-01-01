// Package results is the per-case record of one om review in an eval run. It
// is a leaf package: it knows nothing about corpora, scoring or om itself.
package results

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	StatusOK    = "ok"
	StatusError = "error"

	VerdictApprove        = "approve"
	VerdictRequestChanges = "request_changes"
)

// ErrExists is returned by Write when a different result is already stored
// for the case and arm.
var ErrExists = errors.New("results: a different result already exists")

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// SafeName reports whether s may be used as a file or directory name.
func SafeName(s string) bool { return safeName.MatchString(s) && !strings.Contains(s, "..") }

// Finding is one review comment from om. Line is 0 when om gave none.
type Finding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Path     string `json:"path"`
	Line     int    `json:"line,omitempty"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
}

// Verdict is om's parsed review output.
type Verdict struct {
	Score    float64   `json:"score"`
	Verdict  string    `json:"verdict"`
	Summary  string    `json:"summary,omitempty"`
	Findings []Finding `json:"findings"`
}

// Validate rejects a verdict the harness cannot score: an unknown verdict
// string, a score outside [0,1], or a finding with no path or a negative line.
func (v Verdict) Validate() error {
	if v.Verdict != VerdictApprove && v.Verdict != VerdictRequestChanges {
		return fmt.Errorf("results: unknown verdict %q", v.Verdict)
	}
	if math.IsNaN(v.Score) || v.Score < 0 || v.Score > 1 {
		return fmt.Errorf("results: score %v outside [0,1]", v.Score)
	}
	for i, f := range v.Findings {
		if f.Path == "" {
			return fmt.Errorf("results: finding %d has no path", i)
		}
		if f.Line < 0 {
			return fmt.Errorf("results: finding %d has a negative line", i)
		}
	}
	return nil
}

// MutatedFunc is the inclusive line range of the top-level function containing a seeded mutation.
type MutatedFunc struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Result is one case reviewed by one arm. Status "error" means om failed or
// timed out; Verdict is then the zero value and Err says why.
type Result struct {
	CaseID       string  `json:"case_id"`
	Arm          string  `json:"arm"`
	Status       string  `json:"status"`
	Err          string  `json:"err,omitempty"`
	Verdict      Verdict `json:"verdict"`
	WallMS       int64   `json:"wall_ms"`
	OmVersion    string  `json:"om_version,omitempty"`
	RubricSHA256 string  `json:"rubric_sha256,omitempty"`
	RunStarted   string  `json:"run_started,omitempty"`

	MutatedFunc *MutatedFunc `json:"mutated_func,omitempty"`
}

// Validate rejects a result that could not be scored or stored safely.
func (r Result) Validate() error {
	if !SafeName(r.CaseID) {
		return fmt.Errorf("results: unsafe case id %q", r.CaseID)
	}
	if !SafeName(r.Arm) {
		return fmt.Errorf("results: unsafe arm %q", r.Arm)
	}
	if mf := r.MutatedFunc; mf != nil && (mf.Start < 1 || mf.End < mf.Start) {
		return fmt.Errorf("results: invalid mutated_func %d..%d", mf.Start, mf.End)
	}
	switch r.Status {
	case StatusOK:
		return r.Verdict.Validate()
	case StatusError:
		if r.Err == "" {
			return errors.New("results: an error result needs Err")
		}
		return nil
	default:
		return fmt.Errorf("results: unknown status %q", r.Status)
	}
}

// IsTimeout reports whether an error result ran out of time: either the
// harness's "om timed out" (omrun.Review) or om's own timeout, stored as
// "om exit N:  deadline exceeded; stderr: ...".
func IsTimeout(r Result) bool {
	return r.Status == StatusError && (strings.HasPrefix(r.Err, "om timed out") || strings.Contains(r.Err, "deadline exceeded"))
}

// Dir is the directory for one arm's results on one date: root/date/arm.
func Dir(root, date, arm string) (string, error) {
	if !SafeName(date) || !SafeName(arm) {
		return "", fmt.Errorf("results: unsafe date %q or arm %q", date, arm)
	}
	return filepath.Join(root, date, arm), nil
}

// Exists reports whether a result for the case is already stored in dir.
func Exists(dir, caseID string) bool {
	if !SafeName(caseID) {
		return false
	}
	_, err := os.Stat(filepath.Join(dir, caseID+".json"))
	return err == nil
}

// Write stores r as dir/<case>.json atomically. Writing the identical result
// again is a no-op; a different result for the same case fails with ErrExists
// unless force is set.
func Write(dir string, r Result, force bool) error {
	if err := r.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, r.CaseID+".json")
	if old, err := os.ReadFile(path); err == nil {
		if bytes.Equal(old, b) {
			return nil
		}
		if !force {
			return fmt.Errorf("%w: %s", ErrExists, path)
		}
	}
	tmp, err := os.CreateTemp(dir, ".result-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Get loads the stored result for one case. found is false, with a nil error,
// when no file exists; an unreadable or invalid file is an error.
func Get(dir, caseID string) (Result, bool, error) {
	if !SafeName(caseID) {
		return Result{}, false, fmt.Errorf("results: unsafe case id %q", caseID)
	}
	path := filepath.Join(dir, caseID+".json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r Result
	if err := dec.Decode(&r); err != nil {
		return Result{}, false, fmt.Errorf("results: %s: %w", path, err)
	}
	if err := r.Validate(); err != nil {
		return Result{}, false, fmt.Errorf("results: %s: %w", path, err)
	}
	if r.CaseID != caseID {
		return Result{}, false, fmt.Errorf("results: %s holds case %q", path, r.CaseID)
	}
	return r, true, nil
}

// Read loads every *.json result in dir, sorted by file name. Any unreadable,
// unknown-field or invalid file is an error: a partial read would skew a score.
func Read(dir string) ([]Result, error) {
	names, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var out []Result
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		var r Result
		if err := dec.Decode(&r); err != nil {
			return nil, fmt.Errorf("results: %s: %w", n, err)
		}
		if err := r.Validate(); err != nil {
			return nil, fmt.Errorf("results: %s: %w", n, err)
		}
		out = append(out, r)
	}
	return out, nil
}

// ReadDate loads every arm's results under root/date.
func ReadDate(root, date string) ([]Result, error) {
	if !SafeName(date) {
		return nil, fmt.Errorf("results: unsafe date %q", date)
	}
	arms, err := os.ReadDir(filepath.Join(root, date))
	if err != nil {
		return nil, err
	}
	var out []Result
	for _, a := range arms {
		if !a.IsDir() {
			continue
		}
		rs, err := Read(filepath.Join(root, date, a.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, rs...)
	}
	return out, nil
}
