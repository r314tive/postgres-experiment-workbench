// Package warmup evaluates a predeclared stabilization policy over ordered
// one-second throughput probes and verifies the recorded decision offline.
package warmup

import (
	"fmt"
	"math"
	"math/big"
)

const (
	Warming      = "warming"
	Stable       = "stable"
	Inconclusive = "inconclusive"
)

type Policy struct {
	MinSeconds  int     `json:"min_seconds"`
	MaxSeconds  int     `json:"max_seconds"`
	Window      int     `json:"window"`
	Consecutive int     `json:"consecutive"`
	MaxSlopePct float64 `json:"max_slope_pct"`
	MaxCVPct    float64 `json:"max_cv_pct"`
}

func DefaultPolicy() Policy {
	return Policy{MinSeconds: 5, MaxSeconds: 15, Window: 4, Consecutive: 2, MaxSlopePct: 5, MaxCVPct: 10}
}

func (p Policy) Validate() error {
	switch {
	case p.MinSeconds < 2 || p.MinSeconds > p.MaxSeconds || p.MaxSeconds > 60:
		return fmt.Errorf("warmup requires 2 <= min_seconds <= max_seconds <= 60")
	case p.Window < 2 || p.Window > p.MinSeconds:
		return fmt.Errorf("warmup window must be between 2 and min_seconds")
	case p.Consecutive < 2 || p.Consecutive > p.MaxSeconds-p.MinSeconds+1:
		return fmt.Errorf("warmup consecutive must be at least 2 and fit in the eligible windows")
	case !(p.MaxSlopePct >= 0 && p.MaxSlopePct <= 100):
		return fmt.Errorf("warmup max_slope_pct must be finite and between 0 and 100")
	case !(p.MaxCVPct >= 0 && p.MaxCVPct <= 100):
		return fmt.Errorf("warmup max_cv_pct must be finite and between 0 and 100")
	}
	return nil
}

type Decision struct {
	Status  string   `json:"status"`
	Windows []Window `json:"windows"`
}

type Window struct {
	EndSecond int     `json:"end_second"`
	MeanTPS   float64 `json:"mean_tps"`
	SlopePct  float64 `json:"slope_pct"` // signed percent of mean TPS per second
	CVPct     float64 `json:"cv_pct"`    // population standard deviation as percent of mean
	Stable    bool    `json:"stable"`
	Streak    int     `json:"streak"`
}

// Evaluate accepts any prefix up to and including the first terminal probe.
// Only windows ending at or after MinSeconds contribute to the streak.
func Evaluate(p Policy, tps []float64) (Decision, error) {
	if err := p.Validate(); err != nil {
		return Decision{}, err
	}
	if len(tps) > p.MaxSeconds {
		return Decision{}, fmt.Errorf("warmup samples exceed max_seconds (%d)", p.MaxSeconds)
	}
	out := Decision{Status: Warming, Windows: []Window{}}
	streak := 0
	for i, value := range tps {
		end := i + 1
		if !(value > 0 && value <= 1e9) {
			return Decision{}, fmt.Errorf("warmup second %d: TPS must be finite, positive and at most 1e9", end)
		}
		if end < p.MinSeconds {
			continue
		}
		w := evaluateWindow(p, tps[end-p.Window:end])
		if w.Stable {
			streak++
		} else {
			streak = 0
		}
		w.EndSecond, w.Streak = end, streak
		out.Windows = append(out.Windows, w)
		if streak == p.Consecutive {
			if end != len(tps) {
				return Decision{}, fmt.Errorf("warmup samples continue after stabilization at second %d", end)
			}
			out.Status = Stable
		} else if end == p.MaxSeconds {
			out.Status = Inconclusive
		}
	}
	return out, nil
}

func evaluateWindow(p Policy, samples []float64) Window {
	// With at most 60 samples we can accumulate exact binary input values.
	// In particular, cancellation in n*sum(x²)-sum(x)² must not make a nearly
	// constant window pass a zero CV threshold.
	n := int64(len(samples))
	var sum, squares, weighted big.Rat
	for i, x := range samples {
		v := new(big.Rat).SetFloat64(x)
		sum.Add(&sum, v)
		squares.Add(&squares, new(big.Rat).Mul(v, v))
		weight := big.NewRat(2*int64(i)-(n-1), 1)
		weighted.Add(&weighted, weight.Mul(weight, v))
	}

	// For unit-spaced observations sum((i-mean(i))²) = n*(n²-1)/12.
	// The weights above are twice the centered positions. Divide the OLS
	// slope by mean TPS and convert the ratio to percent per second.
	mean := new(big.Rat).Quo(&sum, big.NewRat(n, 1))
	slope := new(big.Rat).Mul(&weighted, big.NewRat(600, n*n-1))
	slope.Quo(slope, &sum)
	sumSquared := new(big.Rat).Mul(&sum, &sum)
	cvSquared := new(big.Rat).Mul(&squares, big.NewRat(n, 1))
	cvSquared.Sub(cvSquared, sumSquared)
	cvSquared.Quo(cvSquared, sumSquared)
	cvSquared.Mul(cvSquared, big.NewRat(10000, 1))

	var w Window
	w.MeanTPS, _ = mean.Float64()
	w.SlopePct, _ = slope.Float64()
	cv, _ := cvSquared.Float64()
	w.CVPct = math.Sqrt(cv)
	w.Stable = math.Abs(w.SlopePct) <= p.MaxSlopePct && w.CVPct <= p.MaxCVPct
	return w
}
