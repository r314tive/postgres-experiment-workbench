package benchmarkcompare

import (
	"fmt"
	"math/big"
	"sort"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
)

// MedianSensitivity is a display-only cross-check of the v4 median.
// It never changes a predeclared gate or the bytes of a stored result.
func (a PairedAnalysis) MedianSensitivity() string {
	if a.BootstrapMethod != PairedBootstrapMethod || !a.HasEstimate() || a.RegressionThresholdPct == nil {
		return ""
	}
	n := a.UnitsN
	// Bound exact integer work even when showing an unverified assertion.
	if n > 4096 || n > len(a.UnitEffects) || !(a.ConfidenceLevel > 0.5 && a.ConfidenceLevel < 1) {
		return "unavailable"
	}
	points := make([]float64, 0, n)
	for _, u := range a.UnitEffects {
		if !u.Eligible {
			continue
		}
		if u.LogRatio == nil {
			return "unavailable"
		}
		p, err := benchmarkeffect.DirectedPoints(*u.LogRatio, a.Direction)
		if err != nil {
			return "unavailable"
		}
		points = append(points, p)
	}
	if len(points) != n {
		return "unavailable"
	}
	k := centralRank(n, a.ConfidenceLevel)
	if k == 0 {
		return fmt.Sprintf("insufficient units for a bounded %.6g%% interval (n=%d)", 100*a.ConfidenceLevel, n)
	}
	sort.Float64s(points)
	low, high := points[k-1], points[n-k]
	adverse, favorable := pairedLogBounds(*a.RegressionThresholdPct, a.Direction)
	snap := func(v float64) float64 {
		if v < 0 {
			return benchmarkeffect.SnapBoundary(v, -adverse)
		}
		return benchmarkeffect.SnapBoundary(v, favorable)
	}
	_, decision, _ := decideBetween(snap(low), snap(high), adverse, favorable)
	label := "same classification"
	if decision != a.Decision {
		label = "different classification"
	}
	return fmt.Sprintf("central ranks %d..%d of %d at >=%.6g%% nominal coverage, %s (%s)", k, n-k+1, n, 100*a.ConfidenceLevel, decision, label)
}

// Largest one-based k with 2*P(Binomial(n, 1/2) < k) <= 1-confidence.
// Compare integer tail counts to avoid rounding near attainable levels.
func centralRank(n int, confidence float64) int {
	c := new(big.Rat).SetFloat64(confidence)
	limit := new(big.Int).Sub(c.Denom(), c.Num())
	limit.Lsh(limit, uint(n-1))
	limit.Quo(limit, c.Denom())
	term := big.NewInt(1)
	for i := 0; i < n/2; i++ {
		if term.Cmp(limit) > 0 {
			return i
		}
		limit.Sub(limit, term)
		term.Mul(term, big.NewInt(int64(n-i)))
		term.Quo(term, big.NewInt(int64(i+1)))
	}
	return n / 2
}
