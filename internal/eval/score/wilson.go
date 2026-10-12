package score

import "math"

const z95 = 1.96

// Rate is a proportion K/N with its 95% Wilson score interval. With N == 0 the
// rate is undefined: P is 0 and the interval is the whole of [0,1].
type Rate struct {
	K, N      int
	P, Lo, Hi float64
}

// Wilson returns k/n with its 95% Wilson interval. k is clamped to [0,n] and a
// negative n is treated as 0, so it never panics.
func Wilson(k, n int) Rate {
	if n <= 0 {
		return Rate{Lo: 0, Hi: 1}
	}
	if k < 0 {
		k = 0
	}
	if k > n {
		k = n
	}
	nf := float64(n)
	p := float64(k) / nf
	z2 := z95 * z95
	denom := 1 + z2/nf
	centre := (p + z2/(2*nf)) / denom
	half := z95 * math.Sqrt(p*(1-p)/nf+z2/(4*nf*nf)) / denom
	return Rate{K: k, N: n, P: p, Lo: clamp01(centre - half), Hi: clamp01(centre + half)}
}

func clamp01(x float64) float64 {
	return math.Max(0, math.Min(1, x))
}
