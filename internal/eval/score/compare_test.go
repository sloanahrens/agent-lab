package score

import "testing"

// sumArm has k of n strict recalls and k of n false-rejects, so Decide has
// scored cases to compare.
func sumArm(arm string, recallK, frK, n int) ArmSummary {
	s := ArmSummary{Arm: arm, RecallStrict: Wilson(recallK, n), FalseReject: Wilson(frK, n)}
	if n > 0 {
		s.RecallByOp = map[string]Rate{"drop-assert": Wilson(recallK, n)}
	}
	return s
}

func TestMultiArmCompareRows(t *testing.T) {
	bar := DefaultBar()
	sonnet := sumArm("sonnet", 9, 1, 10)
	flash := sumArm("flash", 8, 0, 10)
	haiku := sumArm("haiku", 5, 3, 10)
	// The baseline sits in the middle: output skips it and keeps input order.
	got, err := Compare([]ArmSummary{flash, sonnet, haiku}, "sonnet", bar)
	if err != nil || len(got) != 2 {
		t.Fatalf("Compare = %+v, %v; want 2 comparisons and no error", got, err)
	}
	want := []struct {
		arm           ArmSummary
		rec           Recommendation
		recall, frGap float64
	}{
		{flash, Recommended, 0.1, -0.1},
		{haiku, Stay, 0.4, 0.2},
	}
	for i, w := range want {
		c := got[i]
		if c.Arm != w.arm.Arm || c.Rec != w.rec || !near(c.RecallGap, w.recall, 1e-9) || !near(c.FalseRejectGap, w.frGap, 1e-9) {
			t.Errorf("comparison %d = %+v; want arm %s, rec %s, gaps %v and %v", i, c, w.arm.Arm, w.rec, w.recall, w.frGap)
		}
		if d := Decide(sonnet, w.arm, bar); c.Rec != d {
			t.Errorf("comparison %d (%s): Rec = %q, Decide gives %q", i, c.Arm, c.Rec, d)
		}
	}
}

func TestMultiArmCompareRefusals(t *testing.T) {
	bar := DefaultBar()
	sonnet := sumArm("sonnet", 9, 1, 10)
	flash := sumArm("flash", 8, 0, 10)
	blank := sumArm("", 9, 1, 10)
	cases := []struct {
		name     string
		sums     []ArmSummary
		baseline string
	}{
		// The blank summary matches an empty baseline name, so only the
		// empty-baseline guard makes this row an error.
		{"empty baseline", []ArmSummary{blank, flash}, ""},
		{"unknown baseline", []ArmSummary{sonnet, flash}, "opus"},
		{"duplicate arm name", []ArmSummary{sonnet, flash, flash}, "sonnet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Compare(tc.sums, tc.baseline, bar)
			if err == nil || len(got) != 0 {
				t.Fatalf("Compare = %+v, %v; want no comparisons and an error", got, err)
			}
		})
	}
}

func TestMultiArmCompareBaselineOnly(t *testing.T) {
	got, err := Compare([]ArmSummary{sumArm("sonnet", 9, 1, 10)}, "sonnet", DefaultBar())
	if err != nil || len(got) != 0 {
		t.Fatalf("Compare = %+v, %v; want an empty slice and no error", got, err)
	}
}
