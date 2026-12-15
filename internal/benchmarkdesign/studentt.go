package benchmarkdesign

import (
	"fmt"
	"math"
)

// The v2 model is limited to these confidence levels. It uses a two-sided
// Student t interval for the mean of independent, identically distributed
// normal unit centers, with unknown positive population standard deviation.
const (
	studentTMinimumConfidence = 0.80
	studentTMaximumConfidence = 0.99
	studentTSigmaCoverage     = 0.95
	studentTIntegrationError  = 2e-13
	studentTTailBound         = 1e-14
)

// UnitMeanAnalysis describes the estimator and interval promised by a v2 design.
// Effects retain the source convention: positive is improvement. Consequently,
// a future regression decision would compare CIHighPct to a negative threshold.
// This function does not consume a design, schedule runs, or make that decision.
type UnitMeanAnalysis struct {
	UnitsN          int     `json:"units_n"`
	MeanEffectPct   float64 `json:"mean_effect_pct"`
	SampleStddevPct float64 `json:"sample_stddev_pct"`
	SEPct           float64 `json:"se_pct"`
	CriticalT       float64 `json:"critical_t"`
	CILowPct        float64 `json:"ci_low_pct"`
	CIHighPct       float64 `json:"ci_high_pct"`
}

// AnalyzeUnitCenters computes a finite-sample Student t interval under the v2
// model. Completing the AB/BA pair is required before a unit can enter analysis;
// the separate blocks are never flattened into a different estimator.
func AnalyzeUnitCenters(units []NoiseUnit, confidence float64) (UnitMeanAnalysis, error) {
	critical, err := studentTCritical(confidence, len(units))
	if err != nil {
		return UnitMeanAnalysis{}, err
	}
	var mean, m2 float64
	for index, unit := range units {
		if unit.Unit != index+1 || !finite(unit.ABEffectPct) || !finite(unit.BAEffectPct) || !finite(unit.CenterEffectPct) || unit.CenterEffectPct != stableMidpoint(unit.ABEffectPct, unit.BAEffectPct) {
			return UnitMeanAnalysis{}, fmt.Errorf("unit mean analysis requires ordered, complete, finite AB/BA unit centers")
		}
		delta := unit.CenterEffectPct - mean
		mean += delta / float64(index+1)
		m2 += delta * (unit.CenterEffectPct - mean)
	}
	sd := math.Sqrt(m2 / float64(len(units)-1))
	se := sd / math.Sqrt(float64(len(units)))
	margin := critical * se
	result := UnitMeanAnalysis{
		UnitsN: len(units), MeanEffectPct: mean, SampleStddevPct: sd, SEPct: se,
		CriticalT: critical, CILowPct: mean - margin, CIHighPct: mean + margin,
	}
	if sd <= 0 || se <= 0 || !finite(mean) || !finite(sd) || !finite(se) || !finite(margin) || !finite(result.CILowPct) || !finite(result.CIHighPct) {
		return UnitMeanAnalysis{}, fmt.Errorf("unit mean analysis requires a representable positive observed standard deviation and interval")
	}
	return result, nil
}

// studentTCritical returns t_((1+confidence)/2, units-1). The central-t survival
// function is evaluated with the regularized incomplete beta function, then
// inverted by a bracketed search. No normal approximation is used.
func studentTCritical(confidence float64, units int) (float64, error) {
	if err := validateStudentTParameters(confidence, units); err != nil {
		return 0, err
	}
	df := float64(units - 1)
	target := (1 - confidence) / 2
	low, high := 0.0, 16.0
	for iteration := 0; iteration < 100; iteration++ {
		middle := (low + high) / 2
		beta, err := regularizedBeta(df/(df+middle*middle), df/2, 0.5)
		if err != nil {
			return 0, err
		}
		if beta/2 > target {
			low = middle
		} else {
			high = middle
		}
		if high-low <= 4e-15*math.Max(1, high) {
			return (low + high) / 2, nil
		}
	}
	return 0, fmt.Errorf("Student t critical value did not converge")
}

// studentTPower is the probability of a regression-direction rejection at an
// effect separated from the practical boundary by separation. A two-sided CI
// supplies the critical value, but only the regression tail counts as power.
// By symmetry the probability is P((Z+lambda)/sqrt(V/df)>critical), with
// lambda=separation*sqrt(units)/sigma, Z standard normal, and V chi-square(df).
// This is the noncentral-t probability, numerically integrated directly from
// those independent distributions; it is not a large-sample approximation.
func studentTPower(confidence, separation, sigma float64, units int) (float64, error) {
	critical, err := studentTCritical(confidence, units)
	if err != nil {
		return 0, err
	}
	if !finite(separation) || separation < 0 || !finite(sigma) || sigma <= 0 {
		return 0, fmt.Errorf("Student t power requires finite non-negative separation and positive sigma")
	}
	ncp := (separation / sigma) * math.Sqrt(float64(units))
	if !finite(ncp) || separation > 0 && ncp == 0 {
		return 0, fmt.Errorf("Student t noncentrality is unrepresentable")
	}
	df := float64(units - 1)
	shape := df / 2
	lgamma, _ := math.Lgamma(shape)
	logCoefficient := math.Log(2) + shape*math.Log(shape) - lgamma
	// The chi-square Chernoff bound gives
	// P(V > df + 2*sqrt(df*x) + 2*x) <= exp(-x).
	// Since the conditional normal probability lies in [0,1], truncating here
	// omits at most studentTTailBound from the power integral.
	x := -math.Log(studentTTailBound)
	limit := math.Sqrt((df + 2*math.Sqrt(df*x) + 2*x) / df)
	integrand := func(y float64) float64 {
		if y == 0 {
			return 0
		}
		density := math.Exp(logCoefficient + (df-1)*math.Log(y) - shape*y*y)
		conditional := 0.5 * math.Erfc((critical*y-ncp)/math.Sqrt2)
		return density * conditional
	}
	// Initial panels keep each portion of the chi density visible to the
	// adaptive rule. Summing local error estimates avoids cancellation between
	// panels disguising unconverged integration.
	const panels = 16
	var probability float64
	for panel := 0; panel < panels; panel++ {
		low := limit * float64(panel) / panels
		high := limit * float64(panel+1) / panels
		middle := (low + high) / 2
		left, center, right := integrand(low), integrand(middle), integrand(high)
		coarse := (high - low) * (left + 4*center + right) / 6
		value, err := integrateStudentTPower(integrand, low, high, left, center, right, coarse, studentTIntegrationError/panels, 24)
		if err != nil {
			return 0, err
		}
		probability += value
	}
	if !finite(probability) || probability < -studentTIntegrationError || probability > 1+studentTIntegrationError {
		return 0, fmt.Errorf("Student t power integration produced an invalid probability")
	}
	return math.Max(0, math.Min(1, probability)), nil
}

// upperSigmaBound returns the one-sided confidence bound for the normal
// population sigma: s*sqrt((m-1)/chiSquareQuantile(1-coverage,m-1)). The fixed
// coverage is independent of the study CI confidence and requested power.
// A zero sample SD is retained as zero so that the producer can apply its
// separately declared minimum scale or reject zero-noise planning.
func upperSigmaBound(sampleSD float64, calibrationUnits int, coverage float64) (quantile, upper float64, err error) {
	if calibrationUnits < MinimumUnits || calibrationUnits > MaximumUnits || !finite(sampleSD) || sampleSD < 0 || coverage != studentTSigmaCoverage {
		return 0, 0, fmt.Errorf("sigma bound requires 5 to 50 calibration units, non-negative finite SD, and coverage 0.95")
	}
	df := float64(calibrationUnits - 1)
	target := 1 - coverage
	low, high := 0.0, df
	converged := false
	for iteration := 0; iteration < 100; iteration++ {
		middle := (low + high) / 2
		cdf, gammaErr := regularizedGammaP(df/2, middle/2)
		if gammaErr != nil {
			return 0, 0, gammaErr
		}
		if cdf < target {
			low = middle
		} else {
			high = middle
		}
		if high-low <= 4e-15*math.Max(1, high) {
			converged = true
			break
		}
	}
	if !converged {
		return 0, 0, fmt.Errorf("calibration chi-square quantile did not converge")
	}
	quantile = (low + high) / 2
	upper = sampleSD * math.Sqrt(df/quantile)
	if quantile <= 0 || !finite(quantile) || !finite(upper) || sampleSD > 0 && upper <= 0 {
		return 0, 0, fmt.Errorf("calibration sigma bound is unrepresentable")
	}
	return quantile, upper, nil
}

func validateStudentTParameters(confidence float64, units int) error {
	if !finite(confidence) || confidence < studentTMinimumConfidence || confidence > studentTMaximumConfidence || units < MinimumUnits || units > MaximumUnits {
		return fmt.Errorf("Student t method requires confidence in [0.80,0.99] and 5 to 50 complete units")
	}
	return nil
}

func integrateStudentTPower(f func(float64) float64, low, high, left, center, right, coarse, tolerance float64, remaining int) (float64, error) {
	middle := (low + high) / 2
	leftCenter := f((low + middle) / 2)
	rightCenter := f((middle + high) / 2)
	leftIntegral := (middle - low) * (left + 4*leftCenter + center) / 6
	rightIntegral := (high - middle) * (center + 4*rightCenter + right) / 6
	refined := leftIntegral + rightIntegral
	delta := refined - coarse
	if !finite(refined) || !finite(delta) {
		return 0, fmt.Errorf("Student t power integration is non-finite")
	}
	if math.Abs(delta) <= 15*tolerance {
		return refined + delta/15, nil
	}
	if remaining == 0 {
		return 0, fmt.Errorf("Student t power integration did not converge")
	}
	lower, err := integrateStudentTPower(f, low, middle, left, leftCenter, center, leftIntegral, tolerance/2, remaining-1)
	if err != nil {
		return 0, err
	}
	upper, err := integrateStudentTPower(f, middle, high, center, rightCenter, right, rightIntegral, tolerance/2, remaining-1)
	if err != nil {
		return 0, err
	}
	return lower + upper, nil
}

// regularizedBeta uses the beta continued fraction in the smaller-tail
// orientation. All callers have a,b>0 and x in [0,1].
func regularizedBeta(x, a, b float64) (float64, error) {
	if x == 0 || x == 1 {
		return x, nil
	}
	if x < 0 || x > 1 || a <= 0 || b <= 0 || !finite(x) || !finite(a) || !finite(b) {
		return 0, fmt.Errorf("invalid incomplete-beta argument")
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	factor := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log1p(-x))
	if x < (a+1)/(a+b+2) {
		fraction, err := betaFraction(x, a, b)
		return factor * fraction / a, err
	}
	fraction, err := betaFraction(1-x, b, a)
	return 1 - factor*fraction/b, err
}

func betaFraction(x, a, b float64) (float64, error) {
	const tiny = 1e-300
	protect := func(value float64) float64 {
		if math.Abs(value) < tiny {
			return math.Copysign(tiny, value)
		}
		return value
	}
	c := 1.0
	d := 1 / protect(1-(a+b)*x/(a+1))
	product := d
	for iteration := 1; iteration <= 1000; iteration++ {
		m := float64(iteration)
		m2 := 2 * m
		coefficient := m * (b - m) * x / ((a + m2 - 1) * (a + m2))
		d = 1 / protect(1+coefficient*d)
		c = protect(1 + coefficient/c)
		product *= d * c
		coefficient = -(a + m) * (a + b + m) * x / ((a + m2) * (a + m2 + 1))
		d = 1 / protect(1+coefficient*d)
		c = protect(1 + coefficient/c)
		change := d * c
		product *= change
		if !finite(product) {
			return 0, fmt.Errorf("incomplete-beta continued fraction is non-finite")
		}
		if math.Abs(change-1) <= 3e-15 {
			return product, nil
		}
	}
	return 0, fmt.Errorf("incomplete-beta continued fraction did not converge")
}

// regularizedGammaP evaluates the convergent lower-gamma series. The v2
// chi-square inversion only calls it for x<=a, where this series is stable.
func regularizedGammaP(a, x float64) (float64, error) {
	if !finite(a) || !finite(x) || a <= 0 || x < 0 || x > a {
		return 0, fmt.Errorf("invalid lower-gamma series argument")
	}
	if x == 0 {
		return 0, nil
	}
	term := 1 / a
	sum := term
	for iteration := 1; iteration <= 1000; iteration++ {
		term *= x / (a + float64(iteration))
		sum += term
		if math.Abs(term) <= 3e-15*math.Abs(sum) {
			lgamma, _ := math.Lgamma(a)
			result := math.Exp(a*math.Log(x)-x-lgamma) * sum
			if !finite(result) || result < 0 || result > 1 {
				return 0, fmt.Errorf("lower-gamma series produced an invalid probability")
			}
			return result, nil
		}
	}
	return 0, fmt.Errorf("lower-gamma series did not converge")
}
