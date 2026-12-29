package benchmarkcompare

import (
	"math"
	"reflect"
	"testing"
)

// Endpoints recorded with the 4.0.0 writer at 0fd12d8 on darwin/arm64
// and darwin/amd64. Same ten latency blocks; the first row is the original
// analysis, then we change resampling only. No rounded display values.
func TestPairedReplayByWriter(t *testing.T) {
	units := []CounterbalanceUnit{
		pairedUnit(505, 209, 262, 242), pairedUnit(351, 216, 263, 215),
		pairedUnit(282, 204, 217, 201), pairedUnit(281, 208, 327, 204),
		pairedUnit(267, 187, 422, 269),
	}
	for _, tc := range []struct {
		draws                      int
		seed                       uint64
		level                      float64
		armLow, armHigh, low, high float64
	}{
		{10000, 0, .95, 18.142459558390588, 38.17210064103001, 18.142459558390588, 38.17210064103001},
		{1000, 81, .90, 28.56239699072496, 38.17210064103001, 28.56239699072497, 38.17210064103001},
		{1001, 0, .90, 29.072496631188354, 33.18329006433156, 29.072496631188354, 33.18329006433158},
	} {
		opts := validPairedOptions("lower")
		opts.BootstrapResamples, opts.Seed, opts.ConfidenceLevel = tc.draws, tc.seed, tc.level
		*opts.RegressionThresholdPct = 3

		current := AnalyzePaired(units, opts)
		if current.CILowPct != tc.low || current.CIHighPct != tc.high || current.MedianEffectPct != 32.04526629894664 || current.Decision != "improved" {
			t.Fatalf("%d resamples: %+v", tc.draws, current)
		}
		if old := ReplayPairedV40(units, opts, "amd64"); !reflect.DeepEqual(old, current) {
			t.Errorf("%d resamples: amd64 changed: %+v", tc.draws, old)
		}
		arm := ReplayPairedV40(units, opts, "arm64")
		if arm.CILowPct != tc.armLow || arm.CIHighPct != tc.armHigh || arm.MedianEffectPct != current.MedianEffectPct || arm.Decision != current.Decision {
			t.Errorf("%d resamples: arm64 changed: %+v", tc.draws, arm)
		}
		opts.Direction = "higher"
		reverse := AnalyzePaired(units, opts)
		if reverse.CILowPct != -tc.high || reverse.CIHighPct != -tc.low || reverse.Decision != "regressed" {
			t.Errorf("%d resamples: reversed direction: %+v", tc.draws, reverse)
		}
	}
}

// The v3 estimator did not take logs but inherited the same interpolation
// issue. Freeze both endpoints independently of the reader's architecture.
func TestPairedV3ReplayByWriter(t *testing.T) {
	var units []CounterbalanceUnit
	for _, b := range []float64{90, 97, 102, 105, 117} {
		units = append(units, pairedUnit(100, b, 100, b))
	}
	opts := validPairedOptions("higher")
	opts.BootstrapResamples, opts.ConfidenceLevel = 1000, .9
	for _, tc := range []struct {
		arch      string
		low, high float64
	}{
		{"arm64", -3.3500000000000805, 5.599999999999471},
		{"amd64", -3.3500000000000822, 5.599999999999458},
	} {
		opts.Seed = 0
		a := ReplayPairedV3(units, opts, tc.arch)
		opts.Seed = 3
		b := ReplayPairedV3(units, opts, tc.arch)
		if a.CILowPct != tc.low || a.Decision != "no-regression" || b.CIHighPct != tc.high || b.Decision != "inconclusive" {
			t.Fatalf("%s: got %g (%s) and %g (%s)", tc.arch, a.CILowPct, a.Decision, b.CIHighPct, b.Decision)
		}
	}
}

func TestPairedLogBoundaryRounding(t *testing.T) {
	threshold := math.Float64frombits(0x403b75cf71831d84)
	lo, hi := pairedLogBounds(threshold, "lower")
	oldLo, oldHi := historicalMath("arm64").pairedLogBounds(threshold, "lower")
	if math.Float64bits(lo) != 0xc038436dd479baf3 || math.Float64bits(oldLo) != 0xc038436dd479baf2 ||
		math.Float64bits(hi) != 0x40400d3eb56a2c7f || hi != oldHi {
		t.Fatalf("new bounds [%g, %g], old arm64 [%g, %g]", lo, hi, oldLo, oldHi)
	}
}

func TestPairedFractionalIdentity(t *testing.T) {
	a := PairedBlock{true, 1.1, 1.1}
	units := repeatedPairedUnits(5, a, a)
	o := validPairedOptions("lower")
	*o.RegressionThresholdPct = 0
	old := ReplayPairedV40(units, o, "arm64")
	if old.Decision != "improved" || old.MedianEffectPct != 3.670158759091429e-16 {
		t.Fatalf("historical false improvement must still replay: %+v", old)
	}
	for _, direction := range []string{"higher", "lower"} {
		o.Direction = direction
		for _, u := range []CounterbalanceUnit{
			pairedUnit(1.1, 1.1, 1.1, 1.1),
			pairedUnit(.3, 1.1, 1.1, .3),
			pairedUnit(.3, .3, 1.1, 1.1),
			pairedUnit(math.SmallestNonzeroFloat64, math.SmallestNonzeroFloat64, math.MaxFloat64, math.MaxFloat64),
		} {
			got := AnalyzePaired(repeatedPairedUnits(5, u.AB, u.BA), o)
			if got.Decision != "equivalent-within-threshold" || got.MedianEffectPct != 0 || got.CILowPct != 0 || got.CIHighPct != 0 || *got.UnitEffects[0].LogRatio != 0 {
				t.Errorf("%s %+v: %+v", direction, u, got)
			}
		}
	}
	// The fix must not discard a real one-ULP difference at zero threshold.
	o.Direction = "higher"
	b := PairedBlock{true, 1.1, math.Nextafter(1.1, 2)}
	if got := AnalyzePaired(repeatedPairedUnits(5, a, b), o); got.Decision != "improved" || got.CILowPct <= 0 {
		t.Fatalf("lost nonzero contrast: %+v", got)
	}
}

// None of these controls requires interpolation. The first differs only
// in expm1, the second in log, the third in log1p but not displayed percent.
func TestPairedV40UnitRounding(t *testing.T) {
	opts := validPairedOptions("lower")
	for _, tc := range []struct {
		unit                         CounterbalanceUnit
		armZ, armPercent, z, percent uint64
	}{
		{pairedUnit(3648, 2131, 2558, 7681), 0x3fd1fb61e329817c, 0xc040387765b444fc, 0x3fd1fb61e329817c, 0xc040387765b444fb},
		{pairedUnit(35, 7111, 8684, 7656), 0x4004c092253a273e, 0xc093596ed26ea9a8, 0x4004c092253a273d, 0xc093596ed26ea9a6},
		{pairedUnit(4724, 1921, 9910, 7944), 0xbfe1ef5c17d1dd65, 0x404573f34059c513, 0xbfe1ef5c17d1dd64, 0x404573f34059c513},
	} {
		units := repeatedPairedUnits(5, tc.unit.AB, tc.unit.BA)
		check := func(got PairedAnalysis, z, pct uint64) {
			t.Helper()
			if !got.HasEstimate() || math.Float64bits(*got.UnitEffects[0].LogRatio) != z || math.Float64bits(got.MedianEffectPct) != pct || got.CILowPct != got.MedianEffectPct || got.CIHighPct != got.MedianEffectPct {
				t.Errorf("%+v: %+v", tc.unit, got)
			}
		}
		check(AnalyzePaired(units, opts), tc.z, tc.percent)
		check(ReplayPairedV40(units, opts, "amd64"), tc.z, tc.percent)
		check(ReplayPairedV40(units, opts, "arm64"), tc.armZ, tc.armPercent)
	}
}
