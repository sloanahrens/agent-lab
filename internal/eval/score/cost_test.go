package score

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestMultiArmCostCells(t *testing.T) {
	sums := []ArmSummary{
		{Arm: "a", Seeded: 2, Unmodified: 1, Errors: 1},
		{Arm: "b", Errors: 2},
		{Arm: "c"},
		{Arm: "d", Seeded: 1},
	}
	got, err := CostCells(sums, map[string]float64{"a": 0.40, "b": 1, "c": 9})
	want := map[string]string{"a": "0.1000", "b": "0.5000", "c": "n/a"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("CostCells = %v, %v; want %v", got, err, want)
	}
}

func TestMultiArmCostRefusals(t *testing.T) {
	sums := []ArmSummary{{Arm: "a", Seeded: 1}}
	tests := []struct {
		name  string
		costs map[string]float64
		arm   string
	}{
		{"unknown arm", map[string]float64{"typo": 1}, "typo"},
		{"negative", map[string]float64{"a": -1}, "a"},
		{"nan", map[string]float64{"a": math.NaN()}, "a"},
		{"infinite", map[string]float64{"a": math.Inf(1)}, "a"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := CostCells(sums, tc.costs)
			if err == nil || got != nil || !strings.Contains(err.Error(), tc.arm) {
				t.Fatalf("CostCells(%v) = %v, %v; want nil map and error naming %q", tc.costs, got, err, tc.arm)
			}
		})
	}
}

func TestMultiArmCostNil(t *testing.T) {
	sums := []ArmSummary{{Arm: "a", Seeded: 1}}
	tests := map[string]map[string]float64{"nil": nil, "empty": {}}
	for name, costs := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := CostCells(sums, costs)
			if err != nil || got == nil || len(got) != 0 {
				t.Fatalf("CostCells(%v) = %v, %v; want empty map and nil error", costs, got, err)
			}
		})
	}
}
