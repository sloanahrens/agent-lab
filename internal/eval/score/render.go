package score

import (
	"fmt"
	"strings"
)

func pct(r Rate) string {
	if r.N == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%% (%d/%d, 95%% CI %.1f-%.1f%%)", 100*r.P, r.K, r.N, 100*r.Lo, 100*r.Hi)
}

// Render formats the summaries and recommendation as markdown for summary.md.
func Render(sums []ArmSummary, rec Recommendation) string {
	var b strings.Builder
	b.WriteString("# om-review eval summary\n\n")
	for _, s := range sums {
		fmt.Fprintf(&b, "## Arm %s\n\n| Metric | Value |\n|---|---|\n", s.Arm)
		fmt.Fprintf(&b, "| Recall (strict) | %s |\n", pct(s.RecallStrict))
		fmt.Fprintf(&b, "| Recall (loose) | %s |\n", pct(s.RecallLoose))
		fmt.Fprintf(&b, "| False-reject | %s |\n", pct(s.FalseReject))
		fmt.Fprintf(&b, "| Agreement | %s |\n", pct(s.Agreement))
		fmt.Fprintf(&b, "| Seeded / unmodified scored | %d / %d |\n", s.Seeded, s.Unmodified)
		fmt.Fprintf(&b, "| Errors | %d |\n| Missing | %d |\n", s.Errors, s.Missing)
		fmt.Fprintf(&b, "| Median wall (ms) | %d |\n\n", s.MedianWallMS)
	}
	fmt.Fprintf(&b, "## Recommendation\n\n**%s**\n\n", string(rec))
	b.WriteString("## Known limits\n\n")
	b.WriteString("- There is one review per case per arm, so run-to-run noise is not measured.\n")
	b.WriteString("- Mutants are synthetic and may not resemble real defects.\n")
	b.WriteString("- Unmodified diffs are not known-clean, so false-reject can overstate real false rejects.\n")
	b.WriteString("- Agreement favours the production reviewer, whose verdicts are the recorded ones.\n")
	return b.String()
}
