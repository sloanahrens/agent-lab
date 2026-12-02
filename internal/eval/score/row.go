package score

import (
	"fmt"
	"strings"
)

// TableHeader is the comparison table's eleven columns, then their separator.
const TableHeader = "| Arm | Recall (strict) | Recall (loose) | False-reject | Agreement | Scored (seeded / unmodified) | Errors | Missing | Median wall (ms) | Cost per review (USD) | Against baseline |\n" +
	"|---|---|---|---|---|---|---|---|---|---|---|\n"

// ArmRow renders one arm's eleven cells in TableHeader order. An empty against
// or cost prints n/a; a pipe in the arm, against or cost prints as a slash.
func ArmRow(s ArmSummary, against, cost string) string {
	return fmt.Sprintf("| %s | %s | %s | %s | %s | %d / %d | %d | %d | %d | %s | %s |\n",
		strings.ReplaceAll(s.Arm, "|", "/"), pct(s.RecallStrict), pct(s.RecallLoose), pct(s.FalseReject), pct(s.Agreement),
		s.Seeded, s.Unmodified, s.Errors, s.Missing, s.MedianWallMS, slashOrNA(cost), slashOrNA(against))
}

// slashOrNA escapes pipes in v and renders an empty value as n/a.
func slashOrNA(v string) string {
	if v == "" {
		return "n/a"
	}
	return strings.ReplaceAll(v, "|", "/")
}
