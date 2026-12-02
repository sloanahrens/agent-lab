package score

import (
	"fmt"
)

func pct(r Rate) string {
	if r.N == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%% (%d/%d, 95%% CI %.1f-%.1f%%)", 100*r.P, r.K, r.N, 100*r.Lo, 100*r.Hi)
}
