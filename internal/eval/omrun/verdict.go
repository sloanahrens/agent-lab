package omrun

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// ParseVerdict reads om's verdict JSON (stdout of `om review`, or --out). om
// marshals {score, verdict, summary, findings[], prior_findings?}; fields this
// harness does not model (prior_findings, anything om adds later) are ignored.
// A missing or null score is an error, as are an unknown verdict string, a
// score outside [0,1], a finding without a path, and trailing data after the
// object.
func ParseVerdict(b []byte) (results.Verdict, error) {
	var raw struct {
		Score    *float64          `json:"score"`
		Verdict  string            `json:"verdict"`
		Summary  string            `json:"summary"`
		Findings []results.Finding `json:"findings"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&raw); err != nil {
		return results.Verdict{}, fmt.Errorf("omrun: parse verdict: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return results.Verdict{}, errors.New("omrun: parse verdict: trailing data after the JSON object")
	}
	if raw.Score == nil {
		return results.Verdict{}, errors.New("omrun: verdict has no score")
	}
	v := results.Verdict{Score: *raw.Score, Verdict: raw.Verdict, Summary: raw.Summary, Findings: raw.Findings}
	if err := v.Validate(); err != nil {
		return results.Verdict{}, err
	}
	return v, nil
}
