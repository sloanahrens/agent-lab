package score

// Bar is the decision threshold, as fractions. Recall is the macro average
// over the mutation kinds both arms scored. The candidate is recommended when
// it is within RecallMargin of the baseline's recall and within
// FalseRejectMargin of its false-reject rate; it is ruled out when it falls
// behind by more than StayRecallGap or StayFalseRejectGap. MaxTimeoutRate is
// the highest timeout rate a candidate may have and still be recommended; 0
// refuses any candidate that timed out.
type Bar struct {
	RecallMargin, FalseRejectMargin, StayRecallGap, StayFalseRejectGap float64
	MaxTimeoutRate                                                     float64
}

// DefaultBar is the bar fixed before the eval ran: 10 and 5 points to
// recommend, 20 and 10 points to stay. It adds the 5% timeout ceiling of the
// 12-10 ruling (al-0o7).
func DefaultBar() Bar {
	return Bar{RecallMargin: 0.10, FalseRejectMargin: 0.05, StayRecallGap: 0.20, StayFalseRejectGap: 0.10, MaxTimeoutRate: 0.05}
}

// Recommendation is the eval's outcome.
type Recommendation string

const (
	// Recommended means the candidate arm is good enough to switch to.
	Recommended Recommendation = "recommend"
	// Stay means the candidate is clearly worse; keep the baseline.
	Stay Recommendation = "stay"
	// Inconclusive means the data neither clears nor fails the bar.
	Inconclusive Recommendation = "inconclusive"
)

// epsilon absorbs float error so a gap of exactly 10 points counts as 10.
const epsilon = 1e-9

// Decide compares the baseline arm with the candidate arm by the macro average
// of strict recall over the mutation kinds both arms scored. The baseline is
// whichever arm `config/eval.json` names; `report` compares every other arm
// with it. A candidate whose timeout rate exceeds bar.MaxTimeoutRate is Stay
// before any other check; a candidate with no timeout data is not refused, and
// the baseline's timeouts are never judged. Next, either arm whose non-timeout
// errors plus missing cases exceed bar.MaxTimeoutRate of its cases makes the
// result Inconclusive. An arm with no scored unmodified case, or no mutation
// kind in common with the other, makes the result Inconclusive.
func Decide(baseline, candidate ArmSummary, bar Bar) Recommendation {
	if candidate.TimeoutRate.N > 0 && candidate.TimeoutRate.P > bar.MaxTimeoutRate+epsilon {
		return Stay
	}
	for _, a := range []ArmSummary{baseline, candidate} {
		unscored := a.Errors - a.Timeouts + a.Missing
		total := a.Seeded + a.Unmodified + a.Errors + a.Missing
		if total > 0 && float64(unscored)/float64(total) > bar.MaxTimeoutRate+epsilon {
			return Inconclusive
		}
	}
	if baseline.FalseReject.N == 0 || candidate.FalseReject.N == 0 {
		return Inconclusive
	}
	recallGap, ok := macroRecallGap(baseline, candidate)
	if !ok {
		return Inconclusive
	}
	frGap := candidate.FalseReject.P - baseline.FalseReject.P
	if recallGap > bar.StayRecallGap+epsilon || frGap > bar.StayFalseRejectGap+epsilon {
		return Stay
	}
	if recallGap <= bar.RecallMargin+epsilon && frGap <= bar.FalseRejectMargin+epsilon {
		return Recommended
	}
	return Inconclusive
}

// macroRecallGap is the mean of base.P minus arm.P over the operations both
// arms scored with a nonzero N. ok is false when no operation is common.
func macroRecallGap(base, arm ArmSummary) (gap float64, ok bool) {
	sum, n := 0.0, 0
	for op, b := range base.RecallByOp {
		a, common := arm.RecallByOp[op]
		if !common || b.N == 0 || a.N == 0 {
			continue
		}
		sum += b.P - a.P
		n++
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}
