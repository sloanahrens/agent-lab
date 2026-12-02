package score

import (
	"fmt"
	"math"
)

// CostCells turns each arm's total cost into a "cost per review" cell for the
// comparison table. Reviews run is Seeded + Unmodified + Errors; a cell is the
// cost divided by that count to four decimals, or "n/a" when it is zero. A
// summary with no cost entry gets no cell. It fails, returning no cells, on a
// cost key naming no summary or a cost that is negative, NaN or infinite.
func CostCells(sums []ArmSummary, costs map[string]float64) (map[string]string, error) {
	known := make(map[string]bool, len(sums))
	for _, s := range sums {
		known[s.Arm] = true
	}
	for arm, c := range costs {
		if !known[arm] {
			return nil, fmt.Errorf("score: cost for unknown arm %q", arm)
		}
		if math.IsNaN(c) || math.IsInf(c, 0) {
			return nil, fmt.Errorf("score: cost for arm %s is not finite", arm)
		}
		if c < 0 {
			return nil, fmt.Errorf("score: cost for arm %s is negative", arm)
		}
	}
	cells := make(map[string]string, len(costs))
	for _, s := range sums {
		c, ok := costs[s.Arm]
		if !ok {
			continue
		}
		n := s.Seeded + s.Unmodified + s.Errors
		if n == 0 {
			cells[s.Arm] = "n/a"
			continue
		}
		cells[s.Arm] = fmt.Sprintf("%.4f", c/float64(n))
	}
	return cells, nil
}
