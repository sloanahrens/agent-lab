package score

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// Drop rule limits: strict recall 0.10 below or false-reject 0.07 above the
// baseline is a drop; exactly on either line is a drop.
const (
	RecallDropLimit      = 0.10
	FalseRejectRiseLimit = 0.07
)

// Rates are the monthly run's rates as fractions in [0,1].
type Rates struct {
	RecallStrict  float64 `json:"recall_strict"`
	FalseReject   float64 `json:"false_reject_rate"`
	SeededBlocked float64 `json:"seeded_blocked_rate"`
}

// BaselineRecord is the baseline JSON file: date, arm, threshold, rates and
// the number of reviews per case; Repeats 0 in an older file counts as 1.
type BaselineRecord struct {
	Date      string  `json:"date"`
	Arm       string  `json:"arm"`
	Threshold float64 `json:"threshold"`
	Repeats   int     `json:"repeats"`
	Rates
}

// Validate rejects an unsafe date or arm, threshold outside (0,1] or rate
// outside [0,1], and NaN, which the range comparisons would let through.
func (b BaselineRecord) Validate() error {
	if !results.SafeName(b.Date) || !results.SafeName(b.Arm) {
		return fmt.Errorf("baseline: unsafe date %q or arm %q", b.Date, b.Arm)
	}
	if b.Threshold != b.Threshold || b.Threshold <= 0 || b.Threshold > 1 {
		return fmt.Errorf("baseline: threshold %v outside (0,1]", b.Threshold)
	}
	if b.Repeats < 0 {
		return fmt.Errorf("baseline: repeats %d is negative", b.Repeats)
	}
	if err := b.Rates.validate(); err != nil {
		return fmt.Errorf("baseline: %w", err)
	}
	return nil
}

// validate rejects a NaN or a rate outside [0,1]; NaN fails both range
// comparisons, so it is checked by self-inequality.
func (r Rates) validate() error {
	names := []string{"recall_strict", "false_reject_rate", "seeded_blocked_rate"}
	for i, v := range []float64{r.RecallStrict, r.FalseReject, r.SeededBlocked} {
		if v != v || v < 0 || v > 1 {
			return fmt.Errorf("%s %v outside [0,1]", names[i], v)
		}
	}
	return nil
}

// ReadBaseline reads the baseline file: absent is false and nil; unreadable,
// malformed, unknown-field or invalid is an error.
func ReadBaseline(path string) (rec BaselineRecord, exists bool, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return BaselineRecord{}, false, nil
	}
	if err != nil {
		return BaselineRecord{}, false, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return BaselineRecord{}, false, fmt.Errorf("baseline %s: %w", path, err)
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return BaselineRecord{}, false, fmt.Errorf("baseline %s: trailing data", path)
	}
	if err := rec.Validate(); err != nil {
		return BaselineRecord{}, false, fmt.Errorf("baseline %s: %w", path, err)
	}
	return rec, true, nil
}

// WriteBaseline validates rec and writes it as JSON. The file is written
// beside path and renamed into place, so a failed write never leaves a
// truncated baseline behind.
func WriteBaseline(path string, rec BaselineRecord) error {
	if err := rec.Validate(); err != nil {
		return fmt.Errorf("baseline %s: %w", path, err)
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".baseline-*.tmp")
	if err != nil {
		return fmt.Errorf("baseline %s: %w", path, err)
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("baseline %s: %w", path, err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		return fail(err)
	}
	if err := f.Chmod(0o644); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("baseline %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("baseline %s: %w", path, err)
	}
	return nil
}

// Drop reports whether cur dropped from base and why; reason is empty when
// there is no drop. Rates that are NaN or outside [0,1] count as a drop so a
// bad measurement never passes as unchanged.
func Drop(base, cur Rates) (drop bool, reason string) {
	if err := base.validate(); err != nil {
		return true, fmt.Sprintf("invalid baseline rates: %v", err)
	}
	if err := cur.validate(); err != nil {
		return true, fmt.Sprintf("invalid current rates: %v", err)
	}
	var parts []string
	if gap := base.RecallStrict - cur.RecallStrict; gap >= RecallDropLimit-epsilon {
		parts = append(parts, fmt.Sprintf("strict recall %.3f -> %.3f (down %.3f >= %.2f)", base.RecallStrict, cur.RecallStrict, gap, RecallDropLimit))
	}
	if gap := cur.FalseReject - base.FalseReject; gap >= FalseRejectRiseLimit-epsilon {
		parts = append(parts, fmt.Sprintf("false-reject %.3f -> %.3f (up %.3f >= %.2f)", base.FalseReject, cur.FalseReject, gap, FalseRejectRiseLimit))
	}
	return len(parts) > 0, strings.Join(parts, "; ")
}
