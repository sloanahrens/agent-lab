package score

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// RenderTable formats an om-review eval with any number of arms as one
// comparison table: a row per summary in the order of sums, the baseline
// marked, each compared arm carrying its Comparison's recommendation, and
// costCells' per-review cell (n/a when absent or nil costCells), then the
// kindTable section when any summary has a per-kind recall and the
// seeded-defects-not-blocked section when any arm has an unblocked seeded
// case. It fails, returning no table and naming the arm, when baseline, a
// Comparison arm or a costCells key names no summary.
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
	b.WriteString(kindTable(sums))
	b.WriteString(unblockedSection(sums))
	b.WriteString(formattingSection(sums))
	b.WriteString("\n## Known limits\n\n")
	b.WriteString("- There is one review per case per arm, so run-to-run noise is not measured.\n")
	b.WriteString("- Mutants are synthetic and may not resemble real defects.\n")
	b.WriteString("- Unmodified diffs are not known-clean, so false-reject can overstate real false rejects: in a hand check on 2027-01-01, 3 of 4 changes blocked by all three reviews had a major finding that was true in the code.\n")
	b.WriteString("- Agreement favours the production reviewer, whose verdicts are the recorded ones.\n")
	b.WriteString("- Cost is a provider balance difference entered by hand; arms with no entry show n/a.\n")
	b.WriteString("- A review that timed out (the arm's deadline) has no verdict: it is in no recall, false-reject or agreement rate, so an arm's rates describe the cases it finished; read Timed out beside them, and an arm whose timeout rate passes the bar in `config/eval.json` is ruled out whatever its finished verdicts show.\n")
	b.WriteString("- False-reject counts the ordinary unmodified cases; a landing marked as the first half of a split chain, whose missing caller is by design, is scored in Chain-half rejects instead.\n")
	return b.String(), nil
}

// kindTable is the blank line and per-kind recall section, n/a where an arm has none; "" if none.
func kindTable(sums []ArmSummary) string {
	ops := map[string]bool{}
	for _, s := range sums {
		for op := range s.RecallByOp {
			ops[op] = true
		}
	}
	if len(ops) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Recall by mutation kind\n\n| Mutation kind |")
	for _, s := range sums {
		fmt.Fprintf(&b, " %s |", strings.ReplaceAll(s.Arm, "|", "/"))
	}
	b.WriteString("\n|" + strings.Repeat("---|", len(sums)+1) + "\n")
	for _, op := range slices.Sorted(maps.Keys(ops)) {
		fmt.Fprintf(&b, "| %s |", strings.ReplaceAll(op, "|", "/"))
		for _, s := range sums {
			fmt.Fprintf(&b, " %s |", pct(s.RecallByOp[op]))
		}
		b.WriteString("\n")
	}
	b.WriteString("\nThe recall gap of a comparison is the mean of the per-kind gaps over the kinds both arms scored.\n")
	return b.String()
}

// unblockedSection is the blank line and seeded-defects-not-blocked section,
// one line per arm with an unblocked case; "" if no arm has one.
func unblockedSection(sums []ArmSummary) string {
	var b strings.Builder
	for _, s := range sums {
		if len(s.Unblocked) == 0 {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("\n## Seeded defects not blocked\n\n")
		}
		fmt.Fprintf(&b, "- %s: %s\n", strings.ReplaceAll(s.Arm, "|", "/"), strings.Join(s.Unblocked, ", "))
	}
	return b.String()
}

// formattingSection lists the arms with a formatting-only count; "" if none.
func formattingSection(sums []ArmSummary) string {
	var b strings.Builder
	for _, s := range sums {
		if s.FormattingOnly == 0 {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("\n## Strict hits not counted: formatting-only findings\n\n")
		}
		fmt.Fprintf(&b, "- %s: %d\n", strings.ReplaceAll(s.Arm, "|", "/"), s.FormattingOnly)
	}
	return b.String()
}
