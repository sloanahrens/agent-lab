package score

import (
	"strings"
	"testing"
)

func cells(t *testing.T, line string) []string {
	t.Helper()
	parts := strings.Split(strings.TrimSuffix(line, "\n"), "|")
	parts = parts[1 : len(parts)-1]
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func TestMultiArmRowCells(t *testing.T) {
	s := ArmSummary{Arm: "flash", Seeded: 7, Unmodified: 3, Errors: 2, Missing: 1,
		RecallStrict: Wilson(8, 10), RecallLoose: Wilson(9, 10), FalseReject: Wilson(1, 5), Agreement: Wilson(4, 5),
		MedianWallMS: 1234}
	want := "| flash | " + pct(s.RecallStrict) + " | " + pct(s.RecallLoose) + " | " + pct(s.FalseReject) + " | " + pct(s.Agreement) + " | 7 / 3 | 2 | 1 | 1234 | 0.0123 | recommend |\n"
	if got := ArmRow(s, "recommend", "0.0123"); got != want {
		t.Errorf("ArmRow = %q; want %q", got, want)
	}
}

func TestMultiArmRowEscapes(t *testing.T) {
	cases := []struct {
		name, arm, against, cost string
		cell                     int
		want                     string
	}{
		{"empty against", "flash", "", "0.01", 10, "n/a"},
		{"empty cost", "flash", "recommend", "", 9, "n/a"},
		{"pipe in arm", "a|b", "recommend", "0.01", 0, "a/b"},
		{"pipe in against", "flash", "re|commend", "0.01", 10, "re/commend"},
		{"pipe in cost", "flash", "recommend", "0.0|1", 9, "0.0/1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cells(t, ArmRow(ArmSummary{Arm: tc.arm}, tc.against, tc.cost))
			if len(got) != 11 {
				t.Fatalf("row = %q; want 11 cells", got)
			}
			if got[tc.cell] != tc.want {
				t.Errorf("cell %d = %q; want %q", tc.cell, got[tc.cell], tc.want)
			}
		})
	}
}

func TestMultiArmRowHeader(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(TableHeader, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("TableHeader = %q; want 2 lines", TableHeader)
	}
	header, sep := cells(t, lines[0]), cells(t, lines[1])
	row := cells(t, ArmRow(ArmSummary{Arm: "arm"}, "baseline", "0.01"))
	if len(header) != 11 || len(sep) != 11 || len(row) != len(header) {
		t.Fatalf("header %d columns, %d separators, row %d cells; want 11 each", len(header), len(sep), len(row))
	}
}
