package score

import "fmt"

// Comparison is one arm judged against the baseline. RecallGap is the macro
// average of the baseline's strict recall minus the arm's, over the kinds both
// scored; FalseRejectGap is the arm's false-reject rate minus the baseline's.
// Positive means the arm is worse.
type Comparison struct {
	Arm                       string
	Rec                       Recommendation
	RecallGap, FalseRejectGap float64
}

// Compare judges every summary other than baseline against it, in the order
// of sums, with the baseline in Decide's first position. It returns an error
// and no comparisons for an empty baseline, an unnamed baseline or a
// duplicate arm name. A baseline that is the only summary yields an empty
// slice.
func Compare(sums []ArmSummary, baseline string, bar Bar) ([]Comparison, error) {
	if baseline == "" {
		return nil, fmt.Errorf("score: empty baseline arm")
	}
	seen := make(map[string]bool, len(sums))
	var base *ArmSummary
	for i := range sums {
		if seen[sums[i].Arm] {
			return nil, fmt.Errorf("score: duplicate arm %q", sums[i].Arm)
		}
		seen[sums[i].Arm] = true
		if sums[i].Arm == baseline {
			base = &sums[i]
		}
	}
	if base == nil {
		return nil, fmt.Errorf("score: baseline arm %q is not in the summaries", baseline)
	}
	out := make([]Comparison, 0, len(sums)-1)
	for _, s := range sums {
		if s.Arm == baseline {
			continue
		}
		recallGap, _ := macroRecallGap(*base, s)
		out = append(out, Comparison{
			Arm:            s.Arm,
			Rec:            Decide(*base, s, bar),
			RecallGap:      recallGap,
			FalseRejectGap: s.FalseReject.P - base.FalseReject.P,
		})
	}
	return out, nil
}
