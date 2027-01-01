package score

import (
	"strings"
	"testing"
)

func TestMultiArmTableRows(t *testing.T) {
	sums := []ArmSummary{{Arm: "sonnet", RecallStrict: Wilson(8, 10)}, {Arm: "flash", RecallStrict: Wilson(8, 10)}, {Arm: "lite", RecallStrict: Wilson(8, 10)}}
	out, err := RenderTable(sums, "sonnet", []Comparison{{Arm: "flash", Rec: Recommended}, {Arm: "lite", Rec: Stay}}, map[string]string{"sonnet": "0.02", "flash": "0.01"})
	if err != nil {
		t.Fatalf("RenderTable: %v", err)
	}
	want := "# om-review eval summary\n\nBaseline: sonnet\n\n" + TableHeader +
		ArmRow(sums[0], "sonnet", "0.02") + ArmRow(sums[1], "recommend", "0.01") + ArmRow(sums[2], "stay", "n/a") + "\n## Known limits"
	if !strings.Contains(out, want) {
		t.Errorf("table = %q; want %q", out, want)
	}
}

func TestMultiArmTableRowsNoComparison(t *testing.T) {
	sums := []ArmSummary{{Arm: "sonnet"}, {Arm: "flash"}}
	out, err := RenderTable(sums, "sonnet", nil, nil)
	if err != nil {
		t.Fatalf("RenderTable without comparisons: %v", err)
	}
	if want := ArmRow(sums[1], "", "") + "\n## Known limits"; !strings.Contains(out, want) {
		t.Errorf("no Comparison, nil costCells: output lacks %q", want)
	}
}

func TestMultiArmTableRefusals(t *testing.T) {
	sums := []ArmSummary{{Arm: "sonnet"}, {Arm: "flash"}}
	check := func(name, baseline string, cmp []Comparison, costs map[string]string) {
		t.Run(name, func(t *testing.T) {
			out, err := RenderTable(sums, baseline, cmp, costs)
			if err == nil || out != "" {
				t.Fatalf("RenderTable = %q, %v; want an error and empty string", out, err)
			}
			if !strings.Contains(err.Error(), `"opus"`) {
				t.Errorf("error %q does not name arm opus", err)
			}
		})
	}
	check("unknown baseline", "opus", nil, nil)
	check("comparison for unknown arm", "sonnet", []Comparison{{Arm: "opus", Rec: Stay}}, nil)
	check("cost for unknown arm", "sonnet", nil, map[string]string{"opus": "0.01"})
}

func TestMultiArmTableLimits(t *testing.T) {
	out, err := RenderTable([]ArmSummary{{Arm: "sonnet"}}, "sonnet", nil, nil)
	if err != nil {
		t.Fatalf("RenderTable: %v", err)
	}
	want := "## Known limits\n\n" +
		"- There is one review per case per arm, so run-to-run noise is not measured.\n" +
		"- Mutants are synthetic and may not resemble real defects.\n" +
		"- Unmodified diffs are not known-clean, so false-reject can overstate real false rejects: in a hand check on 2027-01-01, 3 of 4 changes blocked by all three reviews had a major finding that was true in the code.\n" +
		"- Agreement favours the production reviewer, whose verdicts are the recorded ones.\n" +
		"- Cost is a provider balance difference entered by hand; arms with no entry show n/a.\n" +
		"- A review that timed out (the arm's deadline) has no verdict: it is in no recall, false-reject or agreement rate, so an arm's rates describe the cases it finished; read Timed out beside them, and an arm whose timeout rate passes the bar in `config/eval.json` is ruled out whatever its finished verdicts show.\n" +
		"- False-reject counts the ordinary unmodified cases; a landing marked as the first half of a split chain, whose missing caller is by design, is scored in Chain-half rejects instead.\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("out = %q; want suffix %q", out, want)
	}
}

func TestKindTable(t *testing.T) {
	t.Parallel()
	t.Run("section sits between arm rows and known limits", func(t *testing.T) {
		t.Parallel()
		sums := []ArmSummary{
			{Arm: "sonnet", RecallByOp: map[string]Rate{"off-by-one": Wilson(5, 5), "drop-assert": Wilson(2, 3)}},
			{Arm: "a|b", RecallByOp: map[string]Rate{"drop-assert": Wilson(1, 2)}},
		}
		out, err := RenderTable(sums, "sonnet", nil, nil)
		want := ArmRow(sums[0], "sonnet", "") + ArmRow(sums[1], "", "") + "\n" +
			"## Recall by mutation kind\n\n| Mutation kind | sonnet | a/b |\n|---|---|---|\n" +
			"| drop-assert | " + pct(Wilson(2, 3)) + " | " + pct(Wilson(1, 2)) + " |\n| off-by-one | " + pct(Wilson(5, 5)) + " | n/a |\n" +
			"\nThe recall gap of a comparison is the mean of the per-kind gaps over the kinds both arms scored.\n\n## Known limits"
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("RenderTable = %q, %v; want %q", out, err, want)
		}
	})
	t.Run("no recall by kind writes no section", func(t *testing.T) {
		t.Parallel()
		out, err := RenderTable([]ArmSummary{{Arm: "sonnet"}, {Arm: "flash"}}, "sonnet", nil, nil)
		if err != nil || strings.Contains(out, "## Recall by mutation kind") {
			t.Errorf("RenderTable = %q, %v; want no per-kind section", out, err)
		}
	})
}
