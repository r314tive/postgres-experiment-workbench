package benchmarkdesign

import (
	"math"
	"testing"
)

func TestStudentTKernelNullTailAndMonotonicity(t *testing.T) {
	for _, confidence := range []float64{0.8, 0.9, 0.95, 0.99} {
		previousPower := 0.0
		previousCritical := math.Inf(1)
		for units := MinimumUnits; units <= MaximumUnits; units++ {
			critical, err := studentTCritical(confidence, units)
			if err != nil || critical <= 0 || critical >= previousCritical {
				t.Fatalf("confidence=%g units=%d critical=%g previous=%g err=%v", confidence, units, critical, previousCritical, err)
			}
			previousCritical = critical
			nullPower, err := studentTPower(confidence, 0, 1, units)
			if err != nil || math.Abs(nullPower-(1-confidence)/2) > 2e-12 {
				t.Fatalf("confidence=%g units=%d null power=%g err=%v", confidence, units, nullPower, err)
			}
			power, err := studentTPower(confidence, 0.5, 1, units)
			if err != nil || power <= previousPower || power <= nullPower || power >= 1 {
				t.Fatalf("confidence=%g units=%d power=%g previous=%g err=%v", confidence, units, power, previousPower, err)
			}
			previousPower = power
			rescaled, err := studentTPower(confidence, 5, 10, units)
			if err != nil || power != rescaled {
				t.Fatalf("scale invariance: %g != %g: %v", power, rescaled, err)
			}
		}
	}
}

func TestStudentTKernelSigmaBoundScaling(t *testing.T) {
	previousMultiplier := math.Inf(1)
	for units := MinimumUnits; units <= MaximumUnits; units++ {
		quantile, upper, err := upperSigmaBound(1, units, 0.95)
		if err != nil || quantile <= 0 || upper <= 1 || upper >= previousMultiplier {
			t.Fatalf("units=%d quantile=%g upper=%g previous=%g err=%v", units, quantile, upper, previousMultiplier, err)
		}
		previousMultiplier = upper
		zeroQuantile, zero, err := upperSigmaBound(0, units, 0.95)
		if err != nil || zeroQuantile != quantile || zero != 0 {
			t.Fatalf("zero scale: quantile=%g upper=%g err=%v", zeroQuantile, zero, err)
		}
		scaleQuantile, scaled, err := upperSigmaBound(2, units, 0.95)
		if err != nil || scaleQuantile != quantile || scaled != 2*upper {
			t.Fatalf("sigma bound scale invariance: quantile=%g upper=%g err=%v", scaleQuantile, scaled, err)
		}
	}
}

func TestStudentTKernelDenseConfidenceAndExtremeEffectRange(t *testing.T) {
	for step := 0; step <= 38; step++ {
		confidence := math.Min(0.99, 0.80+float64(step)*0.005)
		for _, units := range []int{MinimumUnits, MaximumUnits} {
			previous := 0.0
			for _, standardizedEffect := range []float64{0, 1e-300, 1e-10, 0.01, 0.1, 0.5, 1, 2, 5, 10, 100, 1e150, 1e300} {
				power, err := studentTPower(confidence, standardizedEffect, 1, units)
				if err != nil || !finite(power) || power < previous-2e-12 || power < (1-confidence)/2-2e-12 || power > 1 {
					t.Fatalf("confidence=%g units=%d effect=%g power=%g previous=%g err=%v", confidence, units, standardizedEffect, power, previous, err)
				}
				if standardizedEffect >= 100 && power < 1-2e-12 {
					t.Fatalf("large-effect probability did not approach one: confidence=%g units=%d effect=%g power=%g", confidence, units, standardizedEffect, power)
				}
				previous = power
			}
		}
	}
}

func TestAnalyzeUnitCentersUsesCompletePairs(t *testing.T) {
	units := make([]NoiseUnit, 5)
	for index := range units {
		center := float64(index - 2)
		units[index] = NoiseUnit{Unit: index + 1, ABEffectPct: center + 10, BAEffectPct: center - 10, CenterEffectPct: center}
	}
	result, err := AnalyzeUnitCenters(units, 0.95)
	if err != nil {
		t.Fatal(err)
	}
	if result.UnitsN != 5 || result.MeanEffectPct != 0 || result.SampleStddevPct != math.Sqrt(2.5) || math.Abs(result.SEPct-math.Sqrt(0.5)) > 1e-15 || result.CILowPct != -result.CIHighPct {
		t.Fatalf("unexpected mean analysis: %+v", result)
	}
	for index := range units {
		units[index].ABEffectPct = units[index].CenterEffectPct
		units[index].BAEffectPct = units[index].CenterEffectPct
	}
	withoutOffset, err := AnalyzeUnitCenters(units, 0.95)
	if err != nil || result != withoutOffset {
		t.Fatalf("cancelling order effect changed analysis: %+v vs %+v; %v", result, withoutOffset, err)
	}
	units[2].CenterEffectPct = 1
	if _, err := AnalyzeUnitCenters(units, 0.95); err == nil {
		t.Fatal("accepted a center inconsistent with its source blocks")
	}
}

func TestStudentTKernelRejectsInvalidAndUnrepresentableInputs(t *testing.T) {
	for _, confidence := range []float64{0, 0.7999999, 0.9900001, 1, math.NaN(), math.Inf(1)} {
		if _, err := studentTCritical(confidence, 5); err == nil {
			t.Fatalf("accepted confidence %g", confidence)
		}
	}
	for _, units := range []int{0, 4, 51} {
		if _, err := studentTCritical(0.95, units); err == nil {
			t.Fatalf("accepted units %d", units)
		}
	}
	for _, pair := range [][2]float64{
		{-1, 1}, {math.NaN(), 1}, {math.Inf(1), 1}, {1, 0}, {1, -1},
		{1, math.NaN()}, {1, math.Inf(1)}, {math.MaxFloat64, 1},
		{math.SmallestNonzeroFloat64, math.MaxFloat64},
	} {
		if _, err := studentTPower(0.95, pair[0], pair[1], 5); err == nil {
			t.Fatalf("accepted separation=%g sigma=%g", pair[0], pair[1])
		}
	}
	for _, sd := range []float64{-1, math.NaN(), math.Inf(1), math.MaxFloat64} {
		if _, _, err := upperSigmaBound(sd, 5, 0.95); err == nil {
			t.Fatalf("accepted sigma=%g", sd)
		}
	}
	if _, _, err := upperSigmaBound(1, 5, 0.9); err == nil {
		t.Fatal("accepted an unsupported sigma-bound coverage")
	}
	units := make([]NoiseUnit, 5)
	for index := range units {
		units[index] = NoiseUnit{Unit: index + 1}
	}
	if _, err := AnalyzeUnitCenters(units, 0.95); err == nil {
		t.Fatal("accepted a zero-dispersion t interval")
	}
	units[0] = NoiseUnit{Unit: 1, ABEffectPct: math.MaxFloat64, BAEffectPct: math.MaxFloat64, CenterEffectPct: math.MaxFloat64}
	units[1] = NoiseUnit{Unit: 2, ABEffectPct: -math.MaxFloat64, BAEffectPct: -math.MaxFloat64, CenterEffectPct: -math.MaxFloat64}
	if _, err := AnalyzeUnitCenters(units, 0.95); err == nil {
		t.Fatal("accepted an unrepresentable t interval")
	}
}

func TestStudentTIntegrationFailsClosed(t *testing.T) {
	if _, err := integrateStudentTPower(func(float64) float64 { return math.NaN() }, 0, 1, 0, 0, 0, 0, 1e-12, 1); err == nil {
		t.Fatal("accepted a non-finite integrand")
	}
	if _, err := integrateStudentTPower(func(x float64) float64 { return x * x * x * x }, 0, 1, 0, 0.0625, 1, 5.0/24, 1e-20, 0); err == nil {
		t.Fatal("accepted an unconverged integral")
	}
}
