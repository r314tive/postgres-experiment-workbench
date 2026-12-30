package benchmarkcompare

import (
	"math"
	"math/big"
)

// medianMass counts ordered resamples, not distinct values. The input is
// ordered worst to best, but contains the ORIGINAL log ratios. hit is true
// on a prefix. Equal values are separate equiprobable observations.
func medianMass(values []float64, hit func(float64) bool) float64 {
	n := len(values)
	m := 0
	for m < n && hit(values[m]) {
		m++
	}
	if m == 0 || m == n {
		return float64(m) / float64(n)
	}

	power := func(x, k int) *big.Int {
		return new(big.Int).Exp(big.NewInt(int64(x)), big.NewInt(int64(k)), nil)
	}
	h := n / 2
	var count big.Int
	// A strict majority puts the median on the same side of the cut.
	for k := h + 1; k <= n; k++ {
		term := new(big.Int).Binomial(int64(n), int64(k))
		term.Mul(term, power(m, k))
		term.Mul(term, power(n-m, n-k))
		count.Add(&count, term)
	}
	if n%2 == 0 {
		// In an h:h split the middle observations are the maximum of h
		// left ranks and minimum of h right ranks. Do not assume the
		// rounded midpoint is monotone in either operand.
		delta := make([]big.Int, max(m, n-m)+1)
		for i := 1; i < len(delta); i++ {
			delta[i].Sub(power(i, h), power(i-1, h))
		}
		var ties big.Int
		for i, x := range values[:m] {
			var right big.Int
			for j, y := range values[m:] {
				lo, hi := min(x, y), max(x, y)
				if hit(separate.madd(0.5, hi-lo, lo)) {
					right.Add(&right, &delta[n-m-j])
				}
			}
			ties.Add(&ties, right.Mul(&right, &delta[i+1]))
		}
		count.Add(&count, ties.Mul(&ties, new(big.Int).Binomial(int64(n), int64(h))))
	}
	p, _ := new(big.Rat).SetFrac(&count, power(n, n)).Float64()
	return p
}

type riskRange struct{ low, high float64 }

func (r riskRange) complement() riskRange {
	return riskRange{1 - r.high, 1 - r.low}
}

// With odd n, both adjacent bootstrap medians are observed log ratios.
// If every pair straddling the cut interpolates to the same side, the
// otherwise ambiguous count has a known outcome. Keep both bounds for
// even n, whose support also contains pairwise midpoints.
func resolveCrossing(r riskRange, values []float64, hit func(float64) bool, b int, q float64) riskRange {
	if len(values)%2 == 0 || r.low == r.high {
		return r
	}
	// Match the 4.1 percentile, including its rounding barrier. Fusing
	// the product and subtraction can put a tie across the cut on arm64.
	n := float64(b - 1)
	fraction := separate.madd(q, n, -math.Floor(float64(q*n)))
	yes, no := false, false
	for _, x := range values {
		if !hit(x) {
			break
		}
		for i := len(values) - 1; i >= 0 && !hit(values[i]); i-- {
			lo, hi := min(x, values[i]), max(x, values[i])
			if hit(separate.madd(fraction, hi-lo, lo)) {
				yes = true
			} else {
				no = true
			}
			if yes && no {
				return r
			}
		}
	}
	if yes {
		r.low = r.high
	} else if no {
		r.high = r.low
	}
	return r
}

// endpointRisk brackets P(the interpolated endpoint meets the cut).
// For X ~ Binomial(b,p), a zero-based order statistic i meets the cut
// iff X>i. If interpolation straddles the cut, keep both possibilities.
// For decreasing effects, reflect the actual RAW ranks, not q.
func endpointRisk(b int, p, q float64, reverse bool) riskRange {
	pos := float64(float64(b-1) * q)
	i, j := int(math.Floor(pos)), int(math.Ceil(pos))
	if reverse {
		i, j = b-1-j, b-1-i
	}
	if p == 0 || p == 1 {
		return riskRange{p, p}
	}
	// Start at the mode to avoid underflow in p^b or (1-p)^b.
	// Each successive weight is smaller; stop once it rounds to zero.
	mode := int(float64(b+1) * p)
	var total, lo, hi float64
	add := func(k int, w float64) {
		total += w
		if k > j {
			lo += w
		}
		if k > i {
			hi += w
		}
	}
	add(mode, 1)
	w := 1.0
	for k := mode; k > 0 && w > 0; k-- {
		w *= (float64(k) * (1 - p)) / (float64(b-k+1) * p)
		add(k-1, w)
	}
	w = 1
	for k := mode; k < b && w > 0; k++ {
		w *= (float64(b-k) * p) / (float64(k+1) * (1 - p))
		add(k+1, w)
	}
	return riskRange{lo / total, hi / total}
}
