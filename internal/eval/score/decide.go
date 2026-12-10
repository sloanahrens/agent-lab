package score

// Bar is the decision threshold, as fractions. Recall is the macro average
// over the mutation kinds both arms scored. The candidate is recommended when
// it is within RecallMargin of the baseline's recall and within
// FalseRejectMargin of its false-reject rate; it is ruled out when it falls
// behind by more than StayRecallGap or StayFalseRejectGap.
type Bar struct {
	RecallMargin, FalseRejectMargin, StayRecallGap, StayFalseRejectGap float64
}

// DefaultBar is the bar fixed before the eval ran: 10 and 5 points to
// recommend, 20 and 10 points to stay.
func DefaultBar() Bar {
	return Bar{RecallMargin: 0.10, FalseRejectMargin: 0.05, StayRecallGap: 0.20, StayFalseRejectGap: 0.10}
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

// Decide compares the baseline (sonnet) with the candidate (flash) by the
// macro average of strict recall over the mutation kinds both arms scored. An
// arm with no scored unmodified case, or no mutation kind in common with the
// other, makes the result Inconclusive.
func Decide(sonnet, flash ArmSummary, bar Bar) Recommendation {
	if sonnet.FalseReject.N == 0 || flash.FalseReject.N == 0 {
		return Inconclusive
	}
	recallGap, ok := macroRecallGap(sonnet, flash)
	if !ok {
		return Inconclusive
	}
	frGap := flash.FalseReject.P - sonnet.FalseReject.P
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
