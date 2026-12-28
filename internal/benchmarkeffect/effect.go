// Package benchmarkeffect defines the common positive-ratio scale for
// counterbalanced inference. Direction is applied once, not to each period.
package benchmarkeffect

import (
	"fmt"
	"math"
)

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// LogCenter is (log(Bab/Aab) + log(Bba/Aba))/2. A common second-position
// multiplier cancels. Adding opposing rounded logs can move an exact
// threshold across the decision boundary. Instead subtract the products
// before taking log1p, keeping the rounding errors of both products.
func LogCenter(abBaseline, abCandidate, baBaseline, baCandidate float64) (float64, error) {
	for _, x := range [...]float64{abBaseline, abCandidate, baBaseline, baCandidate} {
		if !finite(x) || x <= 0 {
			return 0, fmt.Errorf("log ratio requires finite positive primary values")
		}
	}
	a, ae := math.Frexp(abBaseline)
	b, be := math.Frexp(baBaseline)
	c, ce := math.Frexp(abCandidate)
	d, de := math.Frexp(baCandidate)
	shift := ce + de - ae - be
	// Both unscaled products lie in [1/4,1). Outside this range of
	// shifts no cancellation is possible, even for subnormal observations.
	if shift > 2 || shift < -2 {
		return (math.Log(c*d) - math.Log(a*b) + float64(shift)*math.Ln2) / 2, nil
	}
	c = math.Ldexp(c, shift)
	x, y := a*b, c*d
	diff := (y - x) + (math.FMA(c, d, -y) - math.FMA(a, b, -x))
	if diff < 0 {
		return -math.Log1p(-diff/y) / 2, nil
	}
	return math.Log1p(diff/x) / 2, nil
}

// DirectedPoints expresses a log ratio in log points (not ordinary percent).
// Positive is better. One log point is 0.01 natural log units.
func DirectedPoints(logRatio float64, direction string) (float64, error) {
	value := 100 * logRatio
	if !finite(value) {
		return 0, fmt.Errorf("effect is not finite")
	}
	switch direction {
	case "higher":
	case "lower":
		value = -value
	default:
		return 0, fmt.Errorf("direction must be higher or lower")
	}
	if value == 0 {
		return 0, nil
	}
	return value, nil
}

// Percent maps an undirected log ratio back to ordinary signed improvement.
func Percent(logRatio float64, direction string) (float64, error) {
	if !finite(logRatio) {
		return 0, fmt.Errorf("log ratio is not finite")
	}
	return DirectedPoints(math.Expm1(logRatio), direction)
}

// Interval reverses endpoints for a decreasing transformation.
func Interval(low, high float64, direction string) (float64, float64, error) {
	if low > high {
		return 0, 0, fmt.Errorf("reversed log interval")
	}
	a, err := Percent(low, direction)
	if err != nil {
		return 0, 0, err
	}
	b, err := Percent(high, direction)
	if err != nil {
		return 0, 0, err
	}
	if direction == "lower" {
		return b, a, nil
	}
	return a, b, nil
}

// RegressionPoints is the magnitude of an adverse change in log points.
func RegressionPoints(pct float64, direction string) (float64, error) {
	if !finite(pct) || pct < 0 {
		return 0, fmt.Errorf("regression percent must be finite and non-negative")
	}
	switch direction {
	case "higher":
		if pct >= 100 {
			return 0, fmt.Errorf("higher-is-better regression must be below 100 percent")
		}
		// Near total loss, dividing first discards significant bits of
		// the remaining ratio. Subtraction is exact on [50, 100).
		if pct >= 50 {
			return -100 * math.Log((100-pct)/100), nil
		}
		return -100 * math.Log1p(-pct/100), nil
	case "lower":
		return 100 * math.Log1p(pct/100), nil
	default:
		return 0, fmt.Errorf("direction must be higher or lower")
	}
}

// SnapBoundary preserves a closed boundary after a log/expm1 round trip.
// There is no fixed epsilon that can swallow arbitrary small thresholds.
func SnapBoundary(value, threshold float64) float64 {
	if threshold > 0 && finite(threshold) && finite(value) && value != 0 {
		ulp := threshold - math.Nextafter(threshold, 0)
		if math.Abs(math.Abs(value)-threshold) <= 8*ulp {
			return math.Copysign(threshold, value)
		}
	}
	return value
}
