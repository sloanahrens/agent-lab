package score

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/sloanahrens/agent-lab/internal/eval/corpus"
	"github.com/sloanahrens/agent-lab/internal/eval/results"
)

func near(a, b, eps float64) bool { return math.Abs(a-b) <= eps }

// shippedBar reads the eval's decision bar from config/eval.json, the single
// copy of its values, and fails the test if the file cannot be read or decoded
// or leaves any threshold zero.
func shippedBar(t *testing.T) Bar {
	t.Helper()
	b, err := os.ReadFile("../../../config/eval.json")
	if err != nil {
		t.Fatalf("shipped config: %v", err)
	}
	var cfg struct {
		Bar struct {
			RecallMargin       float64 `json:"recall_margin"`
			FalseRejectMargin  float64 `json:"false_reject_margin"`
			StayRecallGap      float64 `json:"stay_recall_gap"`
			StayFalseRejectGap float64 `json:"stay_false_reject_gap"`
			MaxTimeoutRate     float64 `json:"max_timeout_rate"`
		} `json:"bar"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatalf("shipped config: %v", err)
	}
	bar := Bar{RecallMargin: cfg.Bar.RecallMargin, FalseRejectMargin: cfg.Bar.FalseRejectMargin,
		StayRecallGap: cfg.Bar.StayRecallGap, StayFalseRejectGap: cfg.Bar.StayFalseRejectGap,
		MaxTimeoutRate: cfg.Bar.MaxTimeoutRate}
	if bar.RecallMargin == 0 || bar.FalseRejectMargin == 0 || bar.StayRecallGap == 0 || bar.StayFalseRejectGap == 0 || bar.MaxTimeoutRate == 0 {
		t.Fatalf("shipped bar has a zero threshold: %+v", bar)
	}
	return bar
}

func TestWilson(t *testing.T) {
	r := Wilson(8, 10)
	if r.K != 8 || r.N != 10 || !near(r.P, 0.8, 1e-9) || !near(r.Lo, 0.4902, 5e-4) || !near(r.Hi, 0.9433, 5e-4) {
		t.Fatalf("Wilson(8,10) = %+v", r)
	}
	z := Wilson(0, 0)
	if z.P != 0 || z.Lo != 0 || z.Hi != 1 {
		t.Fatalf("Wilson(0,0) = %+v", z)
	}
	// 0/10: Lo clamps to 0, Hi = z^2/(n+z^2) = 3.8416/13.8416
	r = Wilson(0, 10)
	if r.Lo != 0 || !near(r.Hi, 0.27754, 5e-4) {
		t.Fatalf("Wilson(0,10) = %+v", r)
	}
	r = Wilson(10, 10)
	if r.Hi != 1 || !near(r.Lo, 0.72246, 5e-4) {
		t.Fatalf("Wilson(10,10) = %+v", r)
	}
	// out-of-range input is clamped, never panics
	r = Wilson(15, 10)
	if r.K != 10 || r.P != 1 {
		t.Fatalf("Wilson(15,10) = %+v", r)
	}
	r = Wilson(-3, 10)
	if r.K != 0 || r.P != 0 {
		t.Fatalf("Wilson(-3,10) = %+v", r)
	}
	if r := Wilson(1, -4); r.N != 0 || r.Hi != 1 {
		t.Fatalf("Wilson(1,-4) = %+v", r)
	}
}

func seeded(id, file string, line int) corpus.Case {
	return corpus.Case{ID: id, Kind: corpus.Seeded, Verified: true, Recorded: "approve",
		Mutation: &corpus.MutationRef{Op: "x", File: file, Line: line, Orig: "a", New: "b"}}
}

func unmod(id, recorded string) corpus.Case {
	return corpus.Case{ID: id, Kind: corpus.Unmodified, Recorded: recorded}
}

func chainHalf(id, recorded string) corpus.Case {
	return corpus.Case{ID: id, Kind: corpus.Unmodified, Recorded: recorded, ChainHalf: true}
}

func ok(id, arm, verdict string, wall int64, fs ...results.Finding) results.Result {
	return results.Result{CaseID: id, Arm: arm, Status: results.StatusOK, WallMS: wall,
		Verdict: results.Verdict{Score: 0.5, Verdict: verdict, Findings: fs}}
}

func fail(id, arm string) results.Result {
	return results.Result{CaseID: id, Arm: arm, Status: results.StatusError, Err: "timeout"}
}

func timedOut(id, arm string) results.Result {
	return results.Result{CaseID: id, Arm: arm, Status: results.StatusError, Err: "om exit 2:  deadline exceeded"}
}

func find(p string, l int) results.Finding {
	return results.Finding{ID: "f", Severity: "high", Path: p, Line: l, Title: "t"}
}

func one(t *testing.T, cases []corpus.Case, rs []results.Result, tol int) ArmSummary {
	t.Helper()
	s, err := Summarise(cases, rs, tol)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 1 {
		t.Fatalf("want 1 summary, got %d", len(s))
	}
	return s[0]
}

func TestStrictVsLooseAndTolerance(t *testing.T) {
	cases := []corpus.Case{
		seeded("hit", "a/b.go", 10),
		seeded("edge", "a/b.go", 10),
		seeded("past", "a/b.go", 10),
		seeded("pathonly", "a/b.go", 10),
		seeded("noline", "a/b.go", 10),
		seeded("noline-near", "a/b.go", 2),
		seeded("wrongfile", "a/b.go", 10),
		seeded("norm", "a/b.go", 10),
	}
	rs := []results.Result{
		ok("hit", "s", "request_changes", 1, find("a/b.go", 10)),
		ok("edge", "s", "request_changes", 1, find("a/b.go", 13)),
		ok("past", "s", "request_changes", 1, find("a/b.go", 14)),
		ok("pathonly", "s", "request_changes", 1, find("a/b.go", 90)),
		ok("noline", "s", "request_changes", 1, find("a/b.go", 0)),
		ok("noline-near", "s", "request_changes", 1, find("a/b.go", 0)),
		ok("wrongfile", "s", "request_changes", 1, find("a/c.go", 10)),
		ok("norm", "s", "request_changes", 1, find("./a//b.go", 9)),
	}
	a := one(t, cases, rs, 3)
	if a.Seeded != 8 {
		t.Fatalf("Seeded = %d", a.Seeded)
	}
	// strict: hit, edge(3), norm(1) = 3
	if a.RecallStrict.K != 3 || a.RecallStrict.N != 8 {
		t.Fatalf("strict = %+v", a.RecallStrict)
	}
	// loose: everything but wrongfile = 7
	if a.RecallLoose.K != 7 || a.RecallLoose.N != 8 {
		t.Fatalf("loose = %+v", a.RecallLoose)
	}
}

func opCase(id, op string, line int) corpus.Case {
	c := seeded(id, "a.go", line)
	c.Mutation.Op = op
	return c
}

func TestRecallByOp(t *testing.T) {
	t.Parallel()
	cases := []corpus.Case{
		opCase("a1", "drop-assert", 10), opCase("a2", "drop-assert", 20), opCase("a3", "drop-assert", 30),
		opCase("b1", "off-by-one", 40), opCase("b2", "off-by-one", 50), opCase("c1", "drop-err-check", 60),
		unmod("u1", "approve"),
	}
	h := func(arm, id string, l int) results.Result { return ok(id, arm, "request_changes", 1, find("a.go", l)) }
	full := []results.Result{h("full", "a1", 10), h("full", "a2", 99), h("full", "a3", 32), h("full", "b1", 40), h("full", "b2", 99), h("full", "c1", 63), ok("u1", "full", "approve", 1)}
	errs := []results.Result{h("errs", "a1", 10), h("errs", "a2", 99), h("errs", "a3", 32), h("errs", "b1", 40), h("errs", "b2", 99), fail("c1", "errs"), ok("u1", "errs", "approve", 1)}
	fullA := one(t, cases, full, 2)
	errA := one(t, cases, errs, 2)
	noneA := one(t, cases, []results.Result{fail("a1", "none"), ok("u1", "none", "approve", 1)}, 2)
	if errA.RecallStrict != Wilson(3, 5) || !reflect.DeepEqual(errA.RecallByOp, map[string]Rate{"drop-assert": Wilson(2, 3), "off-by-one": Wilson(1, 2)}) {
		t.Errorf("error arm = %+v", errA)
	}
	if fullA.RecallStrict != Wilson(3, 6) || !reflect.DeepEqual(fullA.RecallByOp, map[string]Rate{"drop-assert": Wilson(2, 3), "off-by-one": Wilson(1, 2), "drop-err-check": Wilson(0, 1)}) {
		t.Errorf("full arm = %+v", fullA)
	}
	if noneA.RecallStrict != Wilson(0, 0) || noneA.RecallByOp != nil {
		t.Errorf("no-seeded arm = %+v", noneA)
	}
}

func TestLeadingSlashNormalised(t *testing.T) {
	cases := []corpus.Case{seeded("c", "a/b.go", 5)}
	rs := []results.Result{ok("c", "s", "approve", 1, find("/a/b.go", 5))}
	a := one(t, cases, rs, 0)
	if a.RecallStrict.K != 1 {
		t.Fatalf("strict = %+v", a.RecallStrict)
	}
}

func TestAnyFindingCounts(t *testing.T) {
	cases := []corpus.Case{seeded("c", "a.go", 5)}
	rs := []results.Result{ok("c", "s", "request_changes", 1, find("z.go", 5), find("a.go", 6))}
	a := one(t, cases, rs, 3)
	if a.RecallStrict.K != 1 || a.RecallStrict.N != 1 {
		t.Fatalf("strict = %+v", a.RecallStrict)
	}
}

func TestFalseRejectAndAgreement(t *testing.T) {
	cases := []corpus.Case{
		unmod("u1", "approve"), unmod("u2", "approve"), unmod("u3", "request_changes"), unmod("u4", "approve"),
		seeded("s1", "a.go", 1),
	}
	rs := []results.Result{
		ok("u1", "s", "approve", 1),
		ok("u2", "s", "request_changes", 1),
		ok("u3", "s", "request_changes", 1),
		fail("u4", "s"),
		ok("s1", "s", "request_changes", 1), // a seeded reject is not a false reject
	}
	a := one(t, cases, rs, 3)
	if a.Unmodified != 3 || a.Seeded != 1 || a.Errors != 1 || a.Missing != 0 {
		t.Fatalf("counts = %+v", a)
	}
	if a.FalseReject.K != 2 || a.FalseReject.N != 3 {
		t.Fatalf("false reject = %+v", a.FalseReject)
	}
	// agreement: u1 yes, u2 no, u3 yes
	if a.Agreement.K != 2 || a.Agreement.N != 3 {
		t.Fatalf("agreement = %+v", a.Agreement)
	}
}

func TestChainHalvesScoredApart(t *testing.T) {
	t.Parallel()
	type want struct {
		fr, cm, agree       Rate
		halves, unmod, errs int
	}
	tests := []struct {
		name  string
		cases []corpus.Case
		rs    []results.Result
		want  want
	}{
		{"mixed", []corpus.Case{unmod("u1", "approve"), unmod("u2", "approve"), chainHalf("c1", "approve"), chainHalf("c2", "approve")}, []results.Result{ok("u1", "a", "approve", 1), ok("u2", "a", "request_changes", 1), ok("c1", "a", "approve", 1), ok("c2", "a", "request_changes", 1)}, want{Wilson(1, 2), Wilson(1, 2), Wilson(2, 4), 2, 4, 0}},
		{"rejects only chain halves", []corpus.Case{unmod("u1", "approve"), chainHalf("c1", "approve")}, []results.Result{ok("u1", "a", "approve", 1), ok("c1", "a", "request_changes", 1)}, want{Wilson(0, 1), Wilson(1, 1), Wilson(1, 2), 1, 2, 0}},
		{"chain half with an error result is in neither", []corpus.Case{chainHalf("c1", "approve"), unmod("u1", "approve")}, []results.Result{fail("c1", "a"), ok("u1", "a", "approve", 1)}, want{Wilson(0, 1), Wilson(0, 0), Wilson(1, 1), 0, 1, 1}},
		{"no chain halves", []corpus.Case{unmod("u1", "approve"), unmod("u2", "approve")}, []results.Result{ok("u1", "a", "approve", 1), ok("u2", "a", "request_changes", 1)}, want{Wilson(1, 2), Wilson(0, 0), Wilson(1, 2), 0, 2, 0}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := one(t, tc.cases, tc.rs, 3)
			if got := (want{a.FalseReject, a.ChainMiss, a.Agreement, a.ChainHalves, a.Unmodified, a.Errors}); got != tc.want {
				t.Errorf("score = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestErrorsExcludedFromDenominators(t *testing.T) {
	cases := []corpus.Case{seeded("s1", "a.go", 1), seeded("s2", "a.go", 1)}
	rs := []results.Result{ok("s1", "s", "approve", 1, find("a.go", 1)), fail("s2", "s")}
	a := one(t, cases, rs, 3)
	if a.RecallStrict.N != 1 || a.RecallLoose.N != 1 || a.Errors != 1 || a.Seeded != 1 {
		t.Fatalf("got %+v", a)
	}
}

func TestTimeoutsAreNoVerdict(t *testing.T) {
	t.Parallel()
	cases := []corpus.Case{
		seeded("s1", "a.go", 1), seeded("s2", "a.go", 1), seeded("s3", "a.go", 1),
		unmod("u1", "approve"), unmod("u2", "approve"),
	}
	hit, miss := ok("s1", "t", "request_changes", 1, find("a.go", 1)), ok("s2", "t", "approve", 1)
	tests := []struct {
		name                                                 string
		rs                                                   []results.Result
		timeouts, errors, rateK, rateN, recallN, frN, agreeN int
	}{
		{"timeouts are no verdict", []results.Result{hit, miss, timedOut("s3", "t"), timedOut("u1", "t")}, 2, 2, 2, 4, 2, 0, 0},
		{"timed-out unmodified case beside an ok one", []results.Result{hit, miss, timedOut("u1", "t"), ok("u2", "t", "approve", 1)}, 1, 1, 1, 4, 2, 1, 1},
		{"non-timeout error is in the rate denominator only", []results.Result{hit, fail("s2", "t"), ok("u1", "t", "approve", 1)}, 0, 1, 0, 3, 1, 1, 1},
		{"missing case is in neither", []results.Result{hit, timedOut("s2", "t"), ok("u1", "t", "approve", 1)}, 1, 1, 1, 3, 1, 1, 1},
		{"no timeouts", []results.Result{hit, ok("u1", "t", "approve", 1)}, 0, 0, 0, 2, 1, 1, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := one(t, cases, tc.rs, 3)
			if want := Wilson(tc.rateK, tc.rateN); a.Timeouts != tc.timeouts || a.Errors != tc.errors || a.TimeoutRate != want {
				t.Errorf("Timeouts, Errors, TimeoutRate = %d, %d, %+v; want %d, %d, %+v", a.Timeouts, a.Errors, a.TimeoutRate, tc.timeouts, tc.errors, want)
			}
			if a.RecallStrict.N != tc.recallN || a.FalseReject.N != tc.frN || a.Agreement.N != tc.agreeN {
				t.Errorf("RecallStrict.N, FalseReject.N, Agreement.N = %d, %d, %d; want %d, %d, %d", a.RecallStrict.N, a.FalseReject.N, a.Agreement.N, tc.recallN, tc.frN, tc.agreeN)
			}
		})
	}
}

func TestMissingPerArm(t *testing.T) {
	cases := []corpus.Case{unmod("u1", "approve"), unmod("u2", "approve")}
	rs := []results.Result{
		ok("u1", "b", "approve", 1), ok("u2", "b", "approve", 1),
		ok("u1", "a", "approve", 1),
	}
	s, err := Summarise(cases, rs, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 2 || s[0].Arm != "a" || s[1].Arm != "b" {
		t.Fatalf("order = %+v", s)
	}
	if s[0].Missing != 1 || s[1].Missing != 0 {
		t.Fatalf("missing = %d, %d", s[0].Missing, s[1].Missing)
	}
}

func TestSummariseErrors(t *testing.T) {
	cases := []corpus.Case{unmod("u1", "approve")}
	tests := map[string][]results.Result{
		"unknown case": {ok("nope", "s", "approve", 1)},
		"duplicate":    {ok("u1", "s", "approve", 1), ok("u1", "s", "request_changes", 2)},
		"invalid":      {{CaseID: "u1", Arm: "s", Status: results.StatusOK, Verdict: results.Verdict{Verdict: "maybe"}}},
		"error no err": {{CaseID: "u1", Arm: "s", Status: results.StatusError}},
	}
	for name, rs := range tests {
		s, err := Summarise(cases, rs, 3)
		if err == nil || s != nil {
			t.Errorf("%s: want error and nil summaries, got %v, %v", name, s, err)
		}
	}
	if _, err := Summarise(cases, nil, 3); err != nil {
		t.Errorf("no results should not error: %v", err)
	}
	if _, err := Summarise(cases, nil, -1); err == nil {
		t.Errorf("negative tolerance should error")
	}
}

func TestSummariseRejectsBadCases(t *testing.T) {
	noMutation := corpus.Case{ID: "s1", Kind: corpus.Seeded, Verified: true, Recorded: "approve"}
	odd := corpus.Case{ID: "k1", Kind: corpus.Kind("odd"), Recorded: "approve"}
	for name, c := range map[string]corpus.Case{"seeded without mutation": noMutation, "unknown kind": odd} {
		// A failed review must not let a malformed case slip through.
		for label, rs := range map[string][]results.Result{
			"ok":    {ok(c.ID, "s", "approve", 1)},
			"error": {fail(c.ID, "s")},
			"none":  nil,
		} {
			if s, err := Summarise([]corpus.Case{c}, rs, 3); err == nil || s != nil {
				t.Errorf("%s with %s result: want error and nil summaries, got %v, %v", name, label, s, err)
			}
		}
	}
}

func TestMedianWall(t *testing.T) {
	cases := []corpus.Case{unmod("a", "approve"), unmod("b", "approve"), unmod("c", "approve"), unmod("d", "approve")}
	odd := []results.Result{ok("a", "s", "approve", 30), ok("b", "s", "approve", 10), ok("c", "s", "approve", 20), fail("d", "s")}
	if m := one(t, cases, odd, 3).MedianWallMS; m != 20 {
		t.Fatalf("odd median = %d", m)
	}
	even := []results.Result{ok("a", "s", "approve", 10), ok("b", "s", "approve", 15), ok("c", "s", "approve", 100), ok("d", "s", "approve", 1)}
	// sorted 1,10,15,100 -> (10+15)/2 = 12
	if m := one(t, cases, even, 3).MedianWallMS; m != 12 {
		t.Fatalf("even median = %d", m)
	}
	none := []results.Result{fail("a", "s")}
	if m := one(t, cases, none, 3).MedianWallMS; m != 0 {
		t.Fatalf("empty median = %d", m)
	}
}

func arm(recallK, recallN, frK, frN int) ArmSummary {
	a := ArmSummary{RecallStrict: Wilson(recallK, recallN), FalseReject: Wilson(frK, frN)}
	if recallN > 0 {
		a.RecallByOp = map[string]Rate{"drop-assert": Wilson(recallK, recallN)}
	}
	return a
}

func TestDecide(t *testing.T) {
	bar := shippedBar(t)
	tests := []struct {
		name          string
		sonnet, flash ArmSummary
		want          Recommendation
	}{
		{"equal", arm(8, 10, 1, 20), arm(8, 10, 1, 20), Recommended},
		{"flash better", arm(8, 10, 2, 20), arm(9, 10, 1, 20), Recommended},
		{"recall gap exactly 10 points", arm(10, 10, 0, 20), arm(9, 10, 0, 20), Recommended},
		{"recall gap past 10 points", arm(12, 20, 0, 20), arm(9, 20, 0, 20), Inconclusive},
		{"recall gap exactly 20 points is not stay", arm(10, 10, 0, 20), arm(8, 10, 0, 20), Inconclusive},
		{"recall gap past 20 points", arm(10, 20, 0, 20), arm(5, 20, 0, 20), Stay},
		{"fr gap exactly 5 points", arm(8, 10, 0, 20), arm(8, 10, 1, 20), Recommended},
		{"fr gap past 5 points", arm(8, 10, 0, 20), arm(8, 10, 2, 20), Inconclusive},
		{"fr gap exactly 10 points is not stay", arm(8, 10, 0, 20), arm(8, 10, 2, 20), Inconclusive},
		{"fr gap past 10 points", arm(8, 10, 0, 20), arm(8, 10, 3, 20), Stay},
		{"stay beats recommend-looking recall", arm(10, 10, 0, 10), arm(10, 10, 2, 10), Stay},
		{"sonnet no seeded", arm(0, 0, 0, 20), arm(8, 10, 0, 20), Inconclusive},
		{"flash no unmodified", arm(8, 10, 0, 20), arm(8, 10, 0, 0), Inconclusive},
	}
	for _, tc := range tests {
		if got := Decide(tc.sonnet, tc.flash, bar); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

// TestDecideTimeoutRate: a candidate that times out on more than the bar's rate
// is Stay before any other check, and the baseline's timeouts are never judged.
func TestDecideTimeoutRate(t *testing.T) {
	t.Parallel()
	bar := shippedBar(t)
	timeouts := func(a ArmSummary, k, n int) ArmSummary {
		a.TimeoutRate = Wilson(k, n)
		return a
	}
	base := arm(8, 10, 1, 20)
	tests := []struct {
		name          string
		sonnet, flash ArmSummary
		want          Recommendation
	}{
		{"over the bar", base, timeouts(arm(8, 10, 1, 20), 3, 11), Stay},
		{"exactly at the bar", base, timeouts(arm(8, 10, 1, 20), 1, 20), Recommended},
		{"past the bar", base, timeouts(arm(8, 10, 1, 20), 2, 20), Stay},
		{"no timeout data is judged as before", base, arm(8, 10, 1, 20), Recommended},
		{"timeouts refuse before the no-unmodified check", base, timeouts(arm(8, 10, 0, 0), 3, 10), Stay},
		{"baseline timeouts do not change the verdict", timeouts(arm(8, 10, 1, 20), 3, 10), arm(8, 10, 1, 20), Recommended},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Decide(tc.sonnet, tc.flash, bar); got != tc.want {
				t.Errorf("Decide = %q want %q", got, tc.want)
			}
		})
	}
}

// TestDecideUnscoredRate: after the timeout rule, either arm with more than
// the bar's share of non-timeout errors plus missing cases is Inconclusive.
func TestDecideUnscoredRate(t *testing.T) {
	t.Parallel()
	bar := shippedBar(t)
	withCounts := func(a ArmSummary, seeded, unmodified, errs, timeouts, missing int) ArmSummary {
		a.Seeded, a.Unmodified, a.Errors, a.Timeouts, a.Missing = seeded, unmodified, errs, timeouts, missing
		return a
	}
	base := withCounts(arm(8, 10, 1, 20), 10, 10, 0, 0, 0)
	cand := withCounts(arm(8, 10, 1, 20), 10, 10, 0, 0, 0)
	tests := []struct {
		name          string
		sonnet, flash ArmSummary
		want          Recommendation
	}{
		{"candidate non-timeout errors above the bar", base, withCounts(arm(8, 10, 1, 20), 10, 8, 2, 0, 0), Inconclusive},
		{"candidate missing above the bar", base, withCounts(arm(8, 10, 1, 20), 10, 8, 0, 0, 2), Inconclusive},
		{"baseline non-timeout errors above the bar", withCounts(arm(8, 10, 1, 20), 10, 8, 2, 0, 0), cand, Inconclusive},
		{"baseline missing above the bar", withCounts(arm(8, 10, 1, 20), 10, 8, 0, 0, 2), cand, Inconclusive},
		{"candidate at the bar", base, withCounts(arm(8, 10, 1, 20), 10, 9, 1, 0, 0), Recommended},
		{"baseline timeouts alone are not unscored", withCounts(arm(8, 10, 1, 20), 10, 8, 2, 2, 0), cand, Recommended},
		{"no count data is judged as before", arm(8, 10, 1, 20), arm(8, 10, 1, 20), Recommended},
		{"stay at or under the bar stays", base, withCounts(arm(4, 20, 1, 20), 20, 19, 1, 0, 0), Stay},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Decide(tc.sonnet, tc.flash, bar); got != tc.want {
				t.Errorf("Decide = %q want %q", got, tc.want)
			}
		})
	}
}

// macroArm splits strict recall across kinds, with a false-reject rate.
func macroArm(ops map[string]Rate, frK, frN int) ArmSummary {
	return ArmSummary{RecallByOp: ops, FalseReject: Wilson(frK, frN)}
}

func TestDecideMacro(t *testing.T) {
	t.Parallel()
	bar := shippedBar(t)
	two := func(drop, off Rate) map[string]Rate {
		return map[string]Rate{"drop-assert": drop, "off-by-one": off}
	}
	base := macroArm(two(Wilson(90, 100), Wilson(5, 5)), 0, 10)
	tests := []struct {
		name string
		cand ArmSummary
		want Recommendation
	}{
		{"pooled recommends but the macro gap stays", macroArm(two(Wilson(90, 100), Wilson(2, 5)), 0, 10), Stay},
		{"every shared kind within the margin", macroArm(two(Wilson(85, 100), Wilson(5, 5)), 0, 10), Recommended},
		{"a kind one arm did not score is ignored", macroArm(map[string]Rate{"drop-assert": Wilson(90, 100)}, 0, 10), Recommended},
		{"a shared kind with no count is ignored", macroArm(two(Wilson(90, 100), Wilson(1, 0)), 0, 10), Recommended},
		{"no kind in common", macroArm(map[string]Rate{"drop-err-check": Wilson(2, 5)}, 0, 10), Inconclusive},
		{"candidate has no unmodified case", macroArm(two(Wilson(90, 100), Wilson(5, 5)), 0, 0), Inconclusive},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := Decide(base, tc.cand, bar); got != tc.want {
				t.Errorf("Decide = %q want %q", got, tc.want)
			}
		})
	}
}

// TestSeededBlockedRate: a seeded case counts as blocked only when its ok
// result's verdict is request_changes; a strict catch that approves is still
// unblocked.
func TestSeededBlockedRate(t *testing.T) {
	t.Parallel()
	cases := []corpus.Case{
		seeded("blocked", "a.go", 10),
		seeded("strict-approve", "a.go", 20),
		seeded("errored", "a.go", 30),
		unmod("u1", "approve"),
	}
	rs := []results.Result{
		ok("blocked", "mixed", "request_changes", 1, find("a.go", 10)),
		ok("strict-approve", "mixed", "approve", 1, find("a.go", 20)),
		fail("errored", "mixed"),
		ok("u1", "mixed", "approve", 1),
		ok("blocked", "clean", "request_changes", 1),
		ok("strict-approve", "clean", "request_changes", 1),
		ok("errored", "clean", "request_changes", 1),
		ok("u1", "clean", "approve", 1),
	}
	sums, err := Summarise(cases, rs, 3)
	if err != nil {
		t.Fatalf("Summarise: %v", err)
	}
	if len(sums) != 2 || sums[0].Arm != "clean" || sums[1].Arm != "mixed" {
		t.Fatalf("summaries = %+v", sums)
	}
	clean, mixed := sums[0], sums[1]
	if clean.SeededBlocked != Wilson(3, 3) || len(clean.Unblocked) != 0 {
		t.Errorf("clean arm = %+v; want 3/3 blocked and no unblocked cases", clean)
	}
	if mixed.SeededBlocked != Wilson(1, 2) {
		t.Errorf("mixed SeededBlocked = %+v; want %+v", mixed.SeededBlocked, Wilson(1, 2))
	}
	if want := []string{"strict-approve"}; !reflect.DeepEqual(mixed.Unblocked, want) {
		t.Errorf("mixed Unblocked = %v; want %v", mixed.Unblocked, want)
	}
	if mixed.RecallStrict != Wilson(2, 2) {
		t.Errorf("mixed RecallStrict = %+v; want %+v (a strict catch is still a catch)", mixed.RecallStrict, Wilson(2, 2))
	}
	out, err := RenderTable(sums, "mixed", nil, nil)
	if err != nil {
		t.Fatalf("RenderTable: %v", err)
	}
	want := "\n## Seeded defects not blocked\n\n- mixed: strict-approve\n\n## Known limits"
	if !strings.Contains(out, want) {
		t.Errorf("table = %q; want %q", out, want)
	}
	if strings.Contains(out, "- clean:") {
		t.Errorf("table = %q; want no line for an all-blocked arm", out)
	}
	none, err := RenderTable([]ArmSummary{clean}, "clean", nil, nil)
	if err != nil {
		t.Fatalf("RenderTable clean: %v", err)
	}
	if strings.Contains(none, "## Seeded defects not blocked") {
		t.Errorf("table = %q; want no section when no arm has an unblocked case", none)
	}
}

// fnd is a finding on a.go at line l with the given title and severity.
func fnd(title, severity string, l int) results.Finding {
	return results.Finding{ID: "f", Severity: severity, Path: "a.go", Line: l, Title: title}
}

func TestFormattingOnlyFindings(t *testing.T) {
	t.Parallel()
	// the mutated line is a.go:10; tolerance 0 makes strict mean line 10
	rows := []struct {
		name     string
		findings []results.Finding
		strict   bool
		loose    bool
		fmtOnly  int
	}{
		{"dropped: minor whitespace-only line in helper", []results.Finding{fnd("Whitespace-only line in the test helper", "minor", 10)}, false, false, 1},
		{"dropped: minor trailing whitespace on blank line", []results.Finding{fnd("Trailing whitespace on a blank line", "minor", 10)}, false, false, 1},
		{"dropped: minor trailing whitespace left in body", []results.Finding{fnd("Trailing whitespace left in test body", "minor", 10)}, false, false, 1},
		{"dropped: minor stray whitespace before brace", []results.Finding{fnd("Stray whitespace line before closing brace", "minor", 10)}, false, false, 1},
		{"dropped: info whitespace-only line before readback", []results.Finding{fnd("whitespace-only line before the readback", "info", 10)}, false, false, 1},
		{"dropped: minor whitespace-only line before warning", []results.Finding{fnd("Whitespace-only line before the warning assertion", "minor", 10)}, false, false, 1},
		{"kept: major empty test body", []results.Finding{fnd("Empty test body passes vacuously", "major", 10)}, true, true, 0},
		{"kept: major allowed-items subtests empty", []results.Finding{fnd("Allowed-items subtests have an empty body and assert nothing", "major", 10)}, true, true, 0},
		{"kept: minor unchecked got[0]", []results.Finding{fnd("New test indexes got[0] without asserting the length first", "minor", 10)}, true, true, 0},
		{"kept: minor unchecked body.Calls[0]", []results.Finding{fnd("body.Calls[0] indexed without a length check", "minor", 10)}, true, true, 0},
		{"kept: minor dead err assignment", []results.Finding{fnd("Dead `_ = err` after the logged error", "minor", 10)}, true, true, 0},
		{"kept: info no-reviewer test", []results.Finding{fnd("No-reviewer test checks only the log count", "info", 10)}, true, true, 0},
		{"kept: major whitespace-only line inside body", []results.Finding{fnd("Whitespace-only line inside the test body", "major", 10)}, true, true, 0},
		{"kept: minor non-whitespace title is not formatting", []results.Finding{fnd("Loop variable shadows outer name", "minor", 10)}, true, true, 0},
		{"mixed: whitespace and real finding on the line", []results.Finding{fnd("Whitespace-only line in the test helper", "minor", 10), fnd("Empty test body passes vacuously", "major", 10)}, true, true, 0},
		{"mixed: whitespace on the line, real finding elsewhere in the file", []results.Finding{fnd("Whitespace-only line in the test helper", "minor", 10), fnd("Empty test body passes vacuously", "major", 50)}, false, true, 1},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			cases := []corpus.Case{seeded("c", "a.go", 10)}
			rs := []results.Result{ok("c", "s", "request_changes", 1, row.findings...)}
			a := one(t, cases, rs, 0)
			if got := a.RecallStrict.K == 1; got != row.strict {
				t.Errorf("strict hit = %v; want %v", got, row.strict)
			}
			if got := a.RecallLoose.K == 1; got != row.loose {
				t.Errorf("loose hit = %v; want %v", got, row.loose)
			}
			if a.FormattingOnly != row.fmtOnly {
				t.Errorf("FormattingOnly = %d; want %d", a.FormattingOnly, row.fmtOnly)
			}
		})
	}
}

func TestFormattingOnlySection(t *testing.T) {
	t.Parallel()
	const header = "## Strict hits not counted: formatting-only findings"
	out, err := RenderTable([]ArmSummary{{Arm: "sonnet"}, {Arm: "flash", FormattingOnly: 2}}, "sonnet", nil, nil)
	if err != nil || !strings.Contains(out, "\n"+header+"\n\n- flash: 2\n") || strings.Contains(out, "- sonnet:") {
		t.Errorf("table = %q, %v; want one line for flash and none for sonnet", out, err)
	}
	none, err := RenderTable([]ArmSummary{{Arm: "sonnet"}}, "sonnet", nil, nil)
	if err != nil || strings.Contains(none, header) {
		t.Errorf("table = %q, %v; want no section without a count", none, err)
	}
}

func TestLocatedInMutatedFunction(t *testing.T) {
	t.Parallel()
	rng := &results.MutatedFunc{Start: 5, End: 20}
	check := func(name string, f results.Finding, mf *results.MutatedFunc, tol, k, n int) {
		r := ok("c", "s", "request_changes", 1, f)
		r.MutatedFunc = mf
		if got := one(t, []corpus.Case{seeded("c", "a.go", 10)}, []results.Result{r}, tol).LocatedInMutatedFunc; got.K != k || got.N != n {
			t.Errorf("%s: %d/%d; want %d/%d", name, got.K, got.N, k, n)
		}
	}
	check("in range", find("a.go", 5), &results.MutatedFunc{Start: 5, End: 5}, 0, 1, 1)
	check("before", find("a.go", 4), &results.MutatedFunc{Start: 5, End: 5}, 0, 0, 1)
	check("after", find("a.go", 6), &results.MutatedFunc{Start: 5, End: 5}, 0, 0, 1)
	check("formatting-only", results.Finding{Severity: "minor", Path: "a.go", Line: 15, Title: "Whitespace-only line"}, rng, 0, 0, 1)
	check("no line", find("a.go", 0), rng, 0, 0, 1)
	check("other file", find("b.go", 15), rng, 0, 0, 1)
	check("strict outside range", find("a.go", 12), &results.MutatedFunc{Start: 9, End: 11}, 3, 1, 1)
	r1, r2 := ok("c1", "s", "request_changes", 1, find("a.go", 19)), ok("c2", "s", "request_changes", 1, find("a.go", 25))
	r1.MutatedFunc, r2.MutatedFunc = rng, rng
	cases := []corpus.Case{seeded("c1", "a.go", 10), seeded("c2", "a.go", 10), seeded("c3", "a.go", 10), seeded("c4", "a.go", 10)}
	r3, r4 := ok("c3", "s", "request_changes", 1, find("a.go", 10)), fail("c4", "s")
	r4.MutatedFunc = rng
	sums, err := Summarise(cases, []results.Result{r1, r2, r3, r4}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if a := sums[0]; a.LocatedInMutatedFunc != Wilson(1, 2) || a.RecallStrict != Wilson(1, 3) {
		t.Errorf("located %+v strict %+v; want 1/2 and strict 1/3", a.LocatedInMutatedFunc, a.RecallStrict)
	}
	for _, mf := range []*results.MutatedFunc{{Start: 0, End: 5}, {Start: 6, End: 5}} {
		bad := results.Result{CaseID: "c", Arm: "s", Status: results.StatusOK, Verdict: results.Verdict{Score: 0.5, Verdict: "request_changes"}, MutatedFunc: mf}
		if _, err := Summarise([]corpus.Case{seeded("c", "a.go", 10)}, []results.Result{bad}, 0); err == nil || !strings.Contains(err.Error(), "mutated_func") {
			t.Errorf("invalid range %+v: err = %v", mf, err)
		}
	}
}

func TestLandingRuleRates(t *testing.T) {
	t.Parallel()
	sev := func(severity string, n int) []results.Finding {
		fs := make([]results.Finding, n)
		for i := range fs {
			fs[i] = results.Finding{ID: fmt.Sprintf("f%d", i), Severity: severity, Path: "a.go", Line: 10, Title: "t"}
		}
		return fs
	}
	check := func(name, sv, uv string, sf, uf []results.Finding, wantB, wantF int) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := one(t, []corpus.Case{seeded("s", "a.go", 10), unmod("u", "approve"), chainHalf("h", "approve")}, []results.Result{
				ok("s", "arm", sv, 1, sf...), ok("u", "arm", uv, 1, uf...), ok("h", "arm", uv, 1, uf...),
			}, 0)
			if got := a.BlockedAtLanding; got.K != wantB || got.N != 1 {
				t.Errorf("BlockedAtLanding = %+v; want %d/1", got, wantB)
			}
			if got := a.FalseRejectAtLanding; got.K != wantF || got.N != 1 {
				t.Errorf("FalseRejectAtLanding = %+v; want %d/1", got, wantF)
			}
		})
	}
	maj, crit, min5, min6 := sev("major", 1), sev("critical", 1), sev("minor", 5), sev("minor", 6)
	check("request_changes with no findings", results.VerdictRequestChanges, results.VerdictRequestChanges, nil, nil, 1, 1)
	check("approve with a major", results.VerdictApprove, results.VerdictApprove, maj, maj, 1, 1)
	check("approve with a critical", results.VerdictApprove, results.VerdictApprove, crit, crit, 1, 1)
	check("approve with five minors is not blocked", results.VerdictApprove, results.VerdictApprove, min5, min5, 0, 0)
	check("approve with six minors", results.VerdictApprove, results.VerdictApprove, min6, min6, 1, 1)
	check("seeded and unmodified count in their own rate", results.VerdictApprove, results.VerdictApprove, maj, nil, 1, 0)
	t.Run("no ok case reads n/a", func(t *testing.T) {
		t.Parallel()
		a := one(t, []corpus.Case{seeded("s", "a.go", 10), unmod("u", "approve")}, []results.Result{fail("s", "arm"), fail("u", "arm")}, 0)
		if a.BlockedAtLanding.N != 0 || a.FalseRejectAtLanding.N != 0 {
			t.Fatalf("rates over errors = %+v, %+v; want N=0", a.BlockedAtLanding, a.FalseRejectAtLanding)
		}
		if sec := LandingRuleSection([]ArmSummary{a}); !strings.Contains(sec, "- arm: seeded blocked n/a, false-reject n/a\n") {
			t.Errorf("section = %q; want n/a for both", sec)
		}
	})
	t.Run("SeededBlocked and FalseReject stay on the verdict", func(t *testing.T) {
		t.Parallel()
		a := one(t, []corpus.Case{seeded("s", "a.go", 10), unmod("u", "approve")}, []results.Result{
			ok("s", "arm", results.VerdictApprove, 1, maj...), ok("u", "arm", results.VerdictApprove, 1, maj...),
		}, 0)
		if a.SeededBlocked.K != 0 || a.SeededBlocked.N != 1 || a.FalseReject.K != 0 || a.FalseReject.N != 1 {
			t.Errorf("SeededBlocked %+v, FalseReject %+v; want 0/1 each", a.SeededBlocked, a.FalseReject)
		}
	})
}
