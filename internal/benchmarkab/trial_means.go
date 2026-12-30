package benchmarkab

import (
	"fmt"
	"io"
	"math/big"
)

// RenderReport adds a descriptive comparison without changing the estimator,
// versioned summary, JSON, or exit status. Each trial has equal weight.
func RenderReport(w io.Writer, r Result) error {
	if err := Render(w, r); err != nil {
		return err
	}
	if r.SchemaVersion != RunSchemaVersion || r.Status != "passed" {
		return nil
	}
	gain, n, ok := trialMeanGain(r)
	if !ok {
		return nil
	}
	label := "Descriptive trial comparison"
	threshold := new(big.Rat).SetFloat64(*r.Analysis.RegressionThresholdPct)
	if gain.Cmp(threshold.Neg(threshold)) < 0 {
		label = "WARNING: observed mean is worse by more than the declared threshold"
	}
	value, _ := gain.Float64()
	_, err := fmt.Fprintf(w, "%s. Change in arithmetic means of the primary metric (%d trials per arm, positive is better): %+.6g%% (threshold %g%%)\n", label, n, value, *r.Analysis.RegressionThresholdPct)
	return err
}

// Use sums because eligible arms have equal sizes. Exact ratios avoid
// overflow of the totals and spurious warnings on the closed boundary.
func trialMeanGain(r Result) (*big.Rat, int, bool) {
	a := r.Analysis
	if !a.HasEstimate() || a.RegressionThresholdPct == nil || *a.RegressionThresholdPct < 0 ||
		new(big.Rat).SetFloat64(*a.RegressionThresholdPct) == nil ||
		len(r.Blocks)%2 != 0 || len(r.Blocks)/2 != len(a.UnitEffects) {
		return nil, 0, false
	}
	var baseline, candidate big.Rat
	count := 0
	for i, u := range a.UnitEffects {
		if !u.Eligible {
			continue
		}
		for _, b := range r.Blocks[2*i : 2*i+2] {
			if b.Status != "passed" || b.BaselineValue == nil || b.CandidateValue == nil {
				return nil, 0, false
			}
			x, y := new(big.Rat).SetFloat64(*b.BaselineValue), new(big.Rat).SetFloat64(*b.CandidateValue)
			if x == nil || y == nil || x.Sign() <= 0 || y.Sign() <= 0 {
				return nil, 0, false
			}
			baseline.Add(&baseline, x)
			candidate.Add(&candidate, y)
			count++
		}
	}
	if count == 0 || count/2 != a.UnitsN {
		return nil, 0, false
	}
	change := new(big.Rat).Sub(&candidate, &baseline)
	change.Quo(change, &baseline)
	switch a.Direction {
	case "lower":
		change.Neg(change)
	case "higher":
	default:
		return nil, 0, false
	}
	return change.Mul(change, big.NewRat(100, 1)), count, true
}
