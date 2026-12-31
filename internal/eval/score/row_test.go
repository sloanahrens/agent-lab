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

// columnIndex returns the position of the header cell name, failing the test
// when the header has no such column.
func columnIndex(t *testing.T, name string) int {
	t.Helper()
	for i, h := range cells(t, strings.SplitN(TableHeader, "\n", 2)[0]) {
		if h == name {
			return i
		}
	}
	t.Fatalf("TableHeader has no column %q", name)
	return -1
}

// TestMultiArmRowCells checks every header cell's value. Its Seeded blocked
// assertion was added during rework, after ArmRow already had the column, so
// it was not seen failing before the code; it does fail when ArmRow's
// SeededBlocked and False-reject arguments are swapped.
func TestMultiArmRowCells(t *testing.T) {
	s := ArmSummary{Arm: "flash", Seeded: 7, Unmodified: 3, Errors: 2, Missing: 1,
		RecallStrict: Wilson(8, 10), RecallLoose: Wilson(9, 10), SeededBlocked: Wilson(1, 2), FalseReject: Wilson(1, 5), Agreement: Wilson(4, 5),
		MedianWallMS: 1234}
	got := cells(t, ArmRow(s, "recommend", "0.0123"))
	if header := cells(t, strings.SplitN(TableHeader, "\n", 2)[0]); len(got) != len(header) {
		t.Fatalf("row has %d cells; header has %d", len(got), len(header))
	}
	want := map[string]string{
		"Arm": "flash", "Recall (strict)": pct(s.RecallStrict), "Recall (loose)": pct(s.RecallLoose),
		"Seeded blocked":                pct(s.SeededBlocked),
		"False-reject (ordinary cases)": pct(s.FalseReject), "Chain-half rejects": "n/a", "Agreement": pct(s.Agreement), "Scored (seeded / unmodified)": "7 / 3",
		"Errors": "2", "Timed out": "n/a", "Missing": "1", "Median wall (ms)": "1234", "Cost per review (USD)": "0.0123", "Against baseline": "recommend",
	}
	for name, text := range want {
		i := columnIndex(t, name)
		if got[i] != text {
			t.Errorf("column %q = %q; want %q", name, got[i], text)
		}
	}
}

func TestMultiArmRowTimeoutAndChainHalfCells(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		summary ArmSummary
		column  string
		want    string
	}{
		{"timeout rate", ArmSummary{TimeoutRate: Wilson(3, 11)}, "Timed out", pct(Wilson(3, 11))},
		{"chain-half rate", ArmSummary{ChainMiss: Wilson(1, 2)}, "Chain-half rejects", pct(Wilson(1, 2))},
		{"zero timeout rate", ArmSummary{}, "Timed out", "n/a"},
		{"zero chain-half rate", ArmSummary{}, "Chain-half rejects", "n/a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := cells(t, ArmRow(tc.summary, "", ""))
			if header := cells(t, strings.SplitN(TableHeader, "\n", 2)[0]); len(got) != len(header) {
				t.Fatalf("row has %d cells; header has %d", len(got), len(header))
			}
			if i := columnIndex(t, tc.column); got[i] != tc.want {
				t.Errorf("column %q = %q; want %q", tc.column, got[i], tc.want)
			}
		})
	}
}

func TestMultiArmRowEscapes(t *testing.T) {
	cases := []struct {
		name, arm, against, cost string
		column                   string
		want                     string
	}{
		{"empty against", "flash", "", "0.01", "Against baseline", "n/a"},
		{"empty cost", "flash", "recommend", "", "Cost per review (USD)", "n/a"},
		{"pipe in arm", "a|b", "recommend", "0.01", "Arm", "a/b"},
		{"pipe in against", "flash", "re|commend", "0.01", "Against baseline", "re/commend"},
		{"pipe in cost", "flash", "recommend", "0.0|1", "Cost per review (USD)", "0.0/1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cells(t, ArmRow(ArmSummary{Arm: tc.arm}, tc.against, tc.cost))
			if header := cells(t, strings.SplitN(TableHeader, "\n", 2)[0]); len(got) != len(header) {
				t.Fatalf("row has %d cells; header has %d", len(got), len(header))
			}
			i := columnIndex(t, tc.column)
			if got[i] != tc.want {
				t.Errorf("column %q = %q; want %q", tc.column, got[i], tc.want)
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
	if len(header) < 11 {
		t.Fatalf("header has %d columns; want at least 11", len(header))
	}
	if len(sep) != len(header) || len(row) != len(header) {
		t.Fatalf("header %d columns, %d separators, row %d cells; want %d each", len(header), len(sep), len(row), len(header))
	}
}
