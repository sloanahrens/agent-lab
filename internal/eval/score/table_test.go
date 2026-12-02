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
		"- Unmodified diffs are not known-clean, so false-reject can overstate real false rejects.\n" +
		"- Agreement favours the production reviewer, whose verdicts are the recorded ones.\n" +
		"- Cost is a provider balance difference entered by hand; arms with no entry show n/a.\n"
	if !strings.HasSuffix(out, want) {
		t.Errorf("out = %q; want suffix %q", out, want)
	}
}
