package benchmarkcompare

import (
	"bytes"
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestPositionOnly(t *testing.T) {
	units := repeatedPairedUnits(10, PairedBlock{true, 100, 120}, PairedBlock{true, 120, 100})
	options := validPairedOptions("lower")
	options.BootstrapResamples, options.Seed = 10000, 42
	*options.RegressionThresholdPct = 1
	legacy := ReplayPairedV3(units, options, "amd64")
	if legacy.Decision != "regressed" {
		t.Fatalf("v3 no longer reproduces the PGW-001 control: %+v", legacy)
	}
	assertPairedClose(t, legacy.MedianEffectPct, -5.0/3)
	for _, direction := range []string{"higher", "lower"} {
		options.Direction = direction
		got := AnalyzePaired(units, options)
		if got.Decision != "equivalent-within-threshold" || got.MedianEffectPct != 0 || got.CILowPct != 0 || got.CIHighPct != 0 {
			t.Fatalf("position-only control: %+v", got)
		}
		assertPairedEffect(t, got.UnitEffects[0].LogRatio, 0)
		data, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var decoded PairedAnalysis
		if err := json.Unmarshal(data, &decoded); err != nil || !reflect.DeepEqual(got, decoded) {
			t.Fatalf("zero estimates did not round-trip: %v: %s", err, data)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"median_effect_pct", "ci_low_pct", "ci_high_pct"} {
			if string(fields[name]) != "0" {
				t.Fatalf("missing measured zero: %s in %s", name, data)
			}
		}
		delete(fields, "median_effect_pct")
		missing, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(missing, &decoded); err == nil {
			t.Fatal("omitted estimate was treated as a measured zero")
		}
	}
}

func TestPairedLogMedianAndPercentileInterpolation(t *testing.T) {
	// Six distinct effects, with a different second-position multiplier p
	// in every unit. The median for even n interpolates logs, not percents.
	var units []CounterbalanceUnit
	for i, ratio := range []float64{0.5, 0.6, 0.75, 1, 1.25, 1.5} {
		p := float64(i + 1)
		units = append(units, pairedUnit(100, 100*p*ratio, 100*p, 100*ratio))
	}
	options := validPairedOptions("higher")
	options.BootstrapResamples, options.Seed, options.ConfidenceLevel = 1000, 42, 0.93
	got := AnalyzePaired(units, options)
	if got.BootstrapMethod != PairedBootstrapMethod || got.Decision != "inconclusive" {
		t.Fatalf("unexpected result: %+v", got)
	}
	assertPairedEffect(t, got.UnitEffects[2].LogRatio, math.Log(0.75))
	assertPairedClose(t, got.MedianEffectPct, 100*(math.Sqrt(.75)-1))
	// SplitMix64 seed 42: type-7 positions 34.965 and 964.035.
	// The latter falls between 1.25 and sqrt(1.25*1.5) on the ratio scale.
	assertPairedClose(t, got.CILowPct, 100*(math.Sqrt(.5*.6)-1))
	assertPairedClose(t, got.CIHighPct, 100*(1.25*math.Pow(1.2, .035/2)-1))
	options.Direction = "lower"
	lower := AnalyzePaired(units, options)
	assertPairedClose(t, lower.MedianEffectPct, -got.MedianEffectPct)
	assertPairedClose(t, lower.CILowPct, -got.CIHighPct)
	assertPairedClose(t, lower.CIHighPct, -got.CILowPct)
}

func TestPairedBoundaryAndUnequalPositionEffects(t *testing.T) {
	for _, tt := range []struct {
		direction string
		candidate float64
		want      string
	}{
		{"higher", 97, "equivalent-within-threshold"},
		{"higher", 96.999999, "regressed"},
		{"lower", 103, "equivalent-within-threshold"},
		{"lower", 103.000001, "regressed"},
	} {
		options := validPairedOptions(tt.direction)
		*options.RegressionThresholdPct = 3
		block := PairedBlock{true, 100, tt.candidate}
		got := AnalyzePaired(repeatedPairedUnits(5, block, block), options)
		if got.Decision != tt.want {
			t.Fatalf("%+v: %+v", tt, got)
		}
	}
	// The estimator cannot remove different multipliers in the two orders.
	// Do not suppress a residual simply because the two effects oppose.
	units := repeatedPairedUnits(5, PairedBlock{true, 100, 120}, PairedBlock{true, 110, 100})
	got := AnalyzePaired(units, validPairedOptions("higher"))
	assertPairedClose(t, got.MedianEffectPct, 100*(math.Sqrt(1.2/1.1)-1))
}

func TestPairedThresholdWithPositionMultiplier(t *testing.T) {
	// B/A = 0.99 and the second-position multiplier is 1.17. Cancellation
	// of the much larger order effects must not cross the closed boundary.
	units := repeatedPairedUnits(5, PairedBlock{true, 10000, 11583}, PairedBlock{true, 11700, 9900})
	options := validPairedOptions("higher")
	*options.RegressionThresholdPct = 1
	got := AnalyzePaired(units, options)
	if got.Decision != "equivalent-within-threshold" || got.MedianEffectPct != -1 || got.CILowPct != -1 || got.CIHighPct != -1 {
		t.Fatalf("exact 1%% regression at the predeclared boundary: %+v", got)
	}
}

func TestPairedNearTotalLoss(t *testing.T) {
	// Eight representable steps in percent can span an order of magnitude
	// in B/A. A 1e-16 ratio is below the roughly 1e-15 minimum.
	o := validPairedOptions("higher")
	*o.RegressionThresholdPct = 99.9999999999999
	for _, tc := range []struct {
		ratio float64
		want  string
	}{{1e-16, "regressed"}, {1e-14, "equivalent-within-threshold"}} {
		block := PairedBlock{true, 1, tc.ratio}
		got := AnalyzePaired(repeatedPairedUnits(5, block, block), o)
		if got.Decision != tc.want {
			t.Errorf("B/A=%g: got %s, want %s", tc.ratio, got.Decision, tc.want)
		}
	}
}

func TestLegacyAnalysisRejectsNullLogContrast(t *testing.T) {
	a := ReplayPairedV3(repeatedPairedUnits(5, PairedBlock{true, 100, 120}, PairedBlock{true, 120, 100}), validPairedOptions("lower"), "amd64")
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Replace(data, []byte(`"unit_index":1`), []byte(`"unit_index":1,"log_ratio":null`), 1)
	var decoded PairedAnalysis
	if err := json.Unmarshal(bad, &decoded); err == nil {
		t.Fatal("unexpected legacy log field accepted")
	}
}
