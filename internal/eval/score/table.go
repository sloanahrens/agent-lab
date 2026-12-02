package score

import (
	"fmt"
	"strings"
)

// RenderTable formats an om-review eval with any number of arms as one
// comparison table: a row per summary in the order of sums, the baseline
// marked, each compared arm carrying its Comparison's recommendation, and
// costCells' per-review cell (n/a when absent or nil costCells). It fails,
// returning no table and naming the arm, when baseline, a Comparison arm or a
// costCells key names no summary.
func RenderTable(sums []ArmSummary, baseline string, cmp []Comparison, costCells map[string]string) (string, error) {
	known := make(map[string]bool, len(sums))
	for _, s := range sums {
		known[s.Arm] = true
	}
	if !known[baseline] {
		return "", fmt.Errorf("score: baseline arm %q is not in the summaries", baseline)
	}
	recs := make(map[string]Recommendation, len(cmp))
	for _, c := range cmp {
		if !known[c.Arm] {
			return "", fmt.Errorf("score: comparison for unknown arm %q", c.Arm)
		}
		recs[c.Arm] = c.Rec
	}
	for arm := range costCells {
		if !known[arm] {
			return "", fmt.Errorf("score: cost for unknown arm %q", arm)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# om-review eval summary\n\nBaseline: %s\n\n", baseline)
	b.WriteString(TableHeader)
	for _, s := range sums {
		against := ""
		if s.Arm == baseline {
			against = baseline
		} else if rec, ok := recs[s.Arm]; ok {
			against = string(rec)
		}
		b.WriteString(ArmRow(s, against, costCells[s.Arm]))
	}
	b.WriteString("\n## Known limits\n\n")
	b.WriteString("- There is one review per case per arm, so run-to-run noise is not measured.\n")
	b.WriteString("- Mutants are synthetic and may not resemble real defects.\n")
	b.WriteString("- Unmodified diffs are not known-clean, so false-reject can overstate real false rejects.\n")
	b.WriteString("- Agreement favours the production reviewer, whose verdicts are the recorded ones.\n")
	b.WriteString("- Cost is a provider balance difference entered by hand; arms with no entry show n/a.\n")
	return b.String(), nil
}
