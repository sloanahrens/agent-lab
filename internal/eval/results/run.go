package results

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const RunFile = "run.json"

type RunArm struct {
	Name          string   `json:"name"`
	Model         string   `json:"model"`
	Backend       []string `json:"backend"`
	HarnessCommit string   `json:"harness_commit"`
	OmVersion     string   `json:"om_version"`
	Started       string   `json:"started"`
}

// RunRecord is run.json for one date.
type RunRecord struct {
	Date string   `json:"date"`
	Arms []RunArm `json:"arms"`
}

// Validate rejects an arm that lacks a safe name or any provenance field.
func (a RunArm) Validate() error {
	if !SafeName(a.Name) || a.Model == "" || a.HarnessCommit == "" || a.OmVersion == "" {
		return fmt.Errorf("results: arm %q has an unsafe name or no model, harness commit or om version", a.Name)
	}
	if len(a.Backend) == 0 || slices.Contains(a.Backend, "") {
		return fmt.Errorf("results: arm %q has a missing or empty backend entry", a.Name)
	}
	if _, err := time.Parse(time.RFC3339, a.Started); err != nil {
		return fmt.Errorf("results: arm %q has a started time that is not RFC 3339", a.Name)
	}
	return nil
}

// Validate rejects a record with an unsafe date, no arms, a duplicate name or a
// bad arm.
func (r RunRecord) Validate() error {
	if !SafeName(r.Date) {
		return fmt.Errorf("results: unsafe date %q", r.Date)
	}
	if len(r.Arms) == 0 {
		return errors.New("results: run record has no arms")
	}
	seen := make(map[string]bool, len(r.Arms))
	for _, a := range r.Arms {
		if err := a.Validate(); err != nil {
			return err
		}
		if seen[a.Name] {
			return fmt.Errorf("results: duplicate arm %q", a.Name)
		}
		seen[a.Name] = true
	}
	return nil
}

// ReadRun reads root/date/run.json. found is false, with a nil error, when the
// file does not exist; an unreadable, invalid or mismatched file is an error.
func ReadRun(root, date string) (RunRecord, bool, error) {
	path := filepath.Join(root, date, RunFile)
	if !SafeName(date) {
		return RunRecord{}, false, fmt.Errorf("results: %s: unsafe date %q", path, date)
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return RunRecord{}, false, nil
	}
	if err != nil {
		return RunRecord{}, false, fmt.Errorf("results: %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r RunRecord
	if err := dec.Decode(&r); err != nil {
		return RunRecord{}, false, fmt.Errorf("results: %s: %w", path, err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("trailing data")
		}
		return RunRecord{}, false, fmt.Errorf("results: %s: %w", path, err)
	}
	if err := r.Validate(); err != nil {
		return RunRecord{}, false, fmt.Errorf("results: %s: %w", path, err)
	} else if r.Date != date {
		return RunRecord{}, false, fmt.Errorf("results: %s holds date %q", path, r.Date)
	}
	return r, true, nil
}
