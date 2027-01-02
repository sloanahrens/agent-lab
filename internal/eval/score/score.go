// Package score turns an eval's cases and per-arm results into recall,
// false-reject and agreement rates and a recommendation. It never reads files
// or runs om.
package score

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

// ArmSummary is one arm's scores. Seeded and Unmodified count ok results by
// case kind; Errors counts error-status results and Missing counts cases with
// no result for the arm. Neither enters a verdict rate's denominator. Timeouts
// counts the errors that ran out of time, and TimeoutRate is Timeouts over the
// arm's seeded, unmodified and error results; Missing is not in it.
// ChainHalves counts the ok unmodified cases marked ChainHalf and ChainMiss is
// their request_changes rate; FalseReject excludes them, while Agreement covers
// every ok unmodified result.
// SeededBlocked is the share of the arm's ok seeded cases whose verdict is
// request_changes; Unblocked is the sorted IDs of the ok seeded cases that were
// not blocked. Error results enter neither. BlockedAtLanding and
// FalseRejectAtLanding apply the landing worker's pass rule over the same
// cases as SeededBlocked and FalseReject.
// FormattingOnly counts the ok seeded cases that are a strict hit only through
// formatting-only findings, which count toward no recall.
// LocatedInMutatedFunc is the share of ok seeded cases with a range whose review located it.
type ArmSummary struct {
	Arm                                               string
	Seeded, Unmodified                                int
	Errors, Missing                                   int
	Timeouts                                          int
	TimeoutRate                                       Rate
	RecallStrict, RecallLoose, FalseReject, Agreement Rate
	SeededBlocked                                     Rate
	BlockedAtLanding, FalseRejectAtLanding            Rate
	Unblocked                                         []string
	FormattingOnly                                    int
	ChainHalves                                       int
	ChainMiss                                         Rate
	MedianWallMS                                      int64
	// RecallByOp is each operation's strict recall over the arm's ok seeded
	// cases; nil when the arm has no ok seeded case.
	RecallByOp map[string]Rate

	LocatedInMutatedFunc Rate
}

// normPath puts a repo-relative path in canonical form for comparison.
func normPath(p string) string {
	return strings.TrimPrefix(path.Clean(p), "/")
}

// whiteSpaceTitle matches a finding title that names whitespace.
var whiteSpaceTitle = regexp.MustCompile(`(?i)white[- ]?space`)

// formattingOnly reports whether a finding only tidies whitespace: a minor or
// info finding whose title names it. A major or critical finding never is.
func formattingOnly(f results.Finding) bool {
	return (f.Severity == "minor" || f.Severity == "info") && whiteSpaceTitle.MatchString(f.Title)
}

// blockedAtLanding reports whether the landing worker refuses the review:
// request_changes, any critical or major finding, or more than five minors.
func blockedAtLanding(v results.Verdict) bool {
	if v.Verdict == results.VerdictRequestChanges {
		return true
	}
	minor := 0
	for _, f := range v.Findings {
		switch f.Severity {
		case "critical", "major":
			return true
		case "minor":
			minor++
		}
	}
	return minor > 5
}

// hit reports whether some counted finding names the mutated file (loose) and,
// for strict, also carries a line within tol of the mutated line. Formatting-only
// findings are not counted.
func hit(f []results.Finding, m *corpus.MutationRef, tol int) (strict, loose bool) {
	return locate(slices.DeleteFunc(slices.Clone(f), formattingOnly), m, tol)
}

// locate is hit over every finding it is given, formatting-only ones included.
func locate(f []results.Finding, m *corpus.MutationRef, tol int) (strict, loose bool) {
	file := normPath(m.File)
	for _, x := range f {
		if normPath(x.Path) != file {
			continue
		}
		loose = true
		d := x.Line - m.Line
		if d < 0 {
			d = -d
		}
		if x.Line > 0 && d <= tol {
			strict = true
		}
	}
	return strict, loose
}

// inRange reports whether a counted finding is on the mutated file inside fr; no line never counts.
func inRange(f []results.Finding, m *corpus.MutationRef, fr *results.MutatedFunc) bool {
	file := normPath(m.File)
	for _, x := range f {
		if !formattingOnly(x) && normPath(x.Path) == file && x.Line > 0 && x.Line >= fr.Start && x.Line <= fr.End {
			return true
		}
	}
	return false
}

// Summarise scores every arm present in rs, sorted by arm name. A seeded
// case's finding counts when it is on the mutated file; strict also needs a
// line within toleranceLines. It fails, returning no summaries, on a negative
// tolerance, a seeded case without a mutation, a case of unknown kind, a
// result for an unknown case, a duplicate (case, arm) or a result that does
// not validate.
func Summarise(cases []corpus.Case, rs []results.Result, toleranceLines int) ([]ArmSummary, error) {
	if toleranceLines < 0 {
		return nil, fmt.Errorf("score: negative tolerance %d", toleranceLines)
	}
	byID := make(map[string]corpus.Case, len(cases))
	for _, c := range cases {
		switch c.Kind {
		case corpus.Seeded:
			if c.Mutation == nil {
				return nil, fmt.Errorf("score: seeded case %s has no mutation", c.ID)
			}
		case corpus.Unmodified:
		default:
			return nil, fmt.Errorf("score: case %s has unknown kind %q", c.ID, c.Kind)
		}
		byID[c.ID] = c
	}
	type opCount struct{ k, n int }
	type acc struct {
		sum                        ArmSummary
		sk, sn, ln, fk, fn, ak, an int
		ck, cn                     int
		lk, locn                   int
		bk                         int
		blk, flk                   int
		unblocked                  []string
		walls                      []int64
		seen                       map[string]bool
		ops                        map[string]opCount
	}
	arms := map[string]*acc{}
	for _, r := range rs {
		if err := r.Validate(); err != nil {
			return nil, fmt.Errorf("score: case %s arm %s: %w", r.CaseID, r.Arm, err)
		}
		c, known := byID[r.CaseID]
		if !known {
			return nil, fmt.Errorf("score: result for unknown case %q (arm %s)", r.CaseID, r.Arm)
		}
		a := arms[r.Arm]
		if a == nil {
			a = &acc{seen: map[string]bool{}, ops: map[string]opCount{}}
			a.sum.Arm = r.Arm
			arms[r.Arm] = a
		}
		if a.seen[r.CaseID] {
			return nil, fmt.Errorf("score: duplicate result for case %s arm %s", r.CaseID, r.Arm)
		}
		a.seen[r.CaseID] = true
		if r.Status == results.StatusError {
			a.sum.Errors++
			if results.IsTimeout(r) {
				a.sum.Timeouts++
			}
			continue
		}
		a.walls = append(a.walls, r.WallMS)
		switch c.Kind {
		case corpus.Seeded:
			a.sum.Seeded++
			s, l := hit(r.Verdict.Findings, c.Mutation, toleranceLines)
			all, _ := locate(r.Verdict.Findings, c.Mutation, toleranceLines)
			if all && !s {
				a.sum.FormattingOnly++
			}
			a.sn++
			if s {
				a.sk++
			}
			if r.MutatedFunc != nil {
				a.locn++
				if s || inRange(r.Verdict.Findings, c.Mutation, r.MutatedFunc) {
					a.lk++
				}
			}
			p := a.ops[c.Mutation.Op]
			p.n++
			if s {
				p.k++
			}
			a.ops[c.Mutation.Op] = p
			if l {
				a.ln++
			}
			if blockedAtLanding(r.Verdict) {
				a.blk++
			}
			if r.Verdict.Verdict == results.VerdictRequestChanges {
				a.bk++
			} else {
				a.unblocked = append(a.unblocked, c.ID)
			}
		case corpus.Unmodified:
			a.sum.Unmodified++
			if c.ChainHalf {
				a.sum.ChainHalves++
				a.cn++
				if r.Verdict.Verdict == results.VerdictRequestChanges {
					a.ck++
				}
			} else {
				a.fn++
				if r.Verdict.Verdict == results.VerdictRequestChanges {
					a.fk++
				}
				if blockedAtLanding(r.Verdict) {
					a.flk++
				}
			}
			a.an++
			if r.Verdict.Verdict == c.Recorded {
				a.ak++
			}
		}
	}
	names := make([]string, 0, len(arms))
	for n := range arms {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]ArmSummary, 0, len(names))
	for _, n := range names {
		a := arms[n]
		s := a.sum
		s.Missing = len(cases) - len(a.seen)
		s.TimeoutRate = Wilson(s.Timeouts, s.Seeded+s.Unmodified+s.Errors)
		s.RecallStrict = Wilson(a.sk, a.sn)
		s.RecallLoose = Wilson(a.ln, a.sn)
		s.SeededBlocked = Wilson(a.bk, a.sn)
		s.BlockedAtLanding = Wilson(a.blk, a.sn)
		s.FalseRejectAtLanding = Wilson(a.flk, a.fn)
		sort.Strings(a.unblocked)
		s.Unblocked = a.unblocked
		s.FalseReject = Wilson(a.fk, a.fn)
		s.ChainMiss = Wilson(a.ck, a.cn)
		s.Agreement = Wilson(a.ak, a.an)
		s.MedianWallMS = median(a.walls)
		s.LocatedInMutatedFunc = Wilson(a.lk, a.locn)
		if len(a.ops) > 0 {
			s.RecallByOp = make(map[string]Rate, len(a.ops))
			for op, p := range a.ops {
				s.RecallByOp[op] = Wilson(p.k, p.n)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// median is the middle value, or for an even count the integer mean of the two
// middle values; 0 for no values.
func median(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	m := len(s) / 2
	if len(s)%2 == 1 {
		return s[m]
	}
	return (s[m-1] + s[m]) / 2
}

// LocatedSection is the report's located-in-the-mutated-function section, n/a when unflagged.
func LocatedSection(sums []ArmSummary) string {
	var b strings.Builder
	b.WriteString("\n## Located in the mutated function\n\n")
	for _, s := range sums {
		rate := "n/a"
		if r := s.LocatedInMutatedFunc; r.N > 0 {
			rate = fmt.Sprintf("%.3f (%d/%d)", r.P, r.K, r.N)
		}
		fmt.Fprintf(&b, "- %s: %s\n", strings.ReplaceAll(s.Arm, "|", "/"), rate)
	}
	return b.String()
}

// LandingRuleSection is the report's at-the-landing-rule section, n/a when a rate has no cases.
func LandingRuleSection(sums []ArmSummary) string {
	var b strings.Builder
	b.WriteString("\n## At the landing rule\n\n")
	for _, s := range sums {
		fmt.Fprintf(&b, "- %s: seeded blocked %s, false-reject %s\n",
			strings.ReplaceAll(s.Arm, "|", "/"), landingRate(s.BlockedAtLanding), landingRate(s.FalseRejectAtLanding))
	}
	return b.String()
}

// landingRate formats a rate as "0.611 (11/18)", or "n/a" with no cases.
func landingRate(r Rate) string {
	if r.N == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.3f (%d/%d)", r.P, r.K, r.N)
}
