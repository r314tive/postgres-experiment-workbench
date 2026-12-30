package benchmarkab

import (
	"bytes"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
)

func TestSevenUnitSensitivity(t *testing.T) {
	var units []benchmarkcompare.CounterbalanceUnit
	for _, v := range []float64{96, 101, 102, 103, 104, 105, 106} {
		b := benchmarkcompare.PairedBlock{Valid: true, Baseline: 100, Candidate: v}
		units = append(units, benchmarkcompare.CounterbalanceUnit{AB: b, BA: b})
	}
	threshold := 3.0
	a := benchmarkcompare.AnalyzePaired(units, benchmarkcompare.PairedOptions{Direction: "higher", RegressionThresholdPct: &threshold, MinUnits: 5, BootstrapResamples: 10000, ConfidenceLevel: .95, Seed: 42})
	t.Logf("%s [%g,%g]", a.Decision, a.CILowPct, a.CIHighPct)
	if a.Decision != "improved" {
		t.Fatal(a.Decision)
	}

	var out bytes.Buffer
	if err := Render(&out, Result{Status: a.Status, Decision: a.Decision, Analysis: a}); err != nil || !strings.Contains(out.String(), "decision=improved") || !strings.Contains(out.String(), "inconclusive (different classification)") {
		t.Fatal(out.String(), err)
	}
	t.Log(out.String())
}

// The probability of resampling at least eight of the four adverse units
// in fifteen draws is 0.0254503754, close to the lower percentile cutoff.
func TestSensitivityAcrossBootstrapSeeds(t *testing.T) {
	units := make([]benchmarkcompare.CounterbalanceUnit, 15)
	for i := range units {
		candidate := 102.
		if i < 4 {
			candidate = 96
		}
		b := benchmarkcompare.PairedBlock{Valid: true, Baseline: 100, Candidate: candidate}
		units[i] = benchmarkcompare.CounterbalanceUnit{AB: b, BA: b}
	}
	threshold := 3.
	for seed, want := range map[uint64]string{1: "inconclusive", 2: "improved"} {
		a := benchmarkcompare.AnalyzePaired(units, benchmarkcompare.PairedOptions{Direction: "higher", RegressionThresholdPct: &threshold, MinUnits: 5, BootstrapResamples: 10000, ConfidenceLevel: .95, Seed: seed})
		if a.Decision != want || !strings.Contains(a.MedianSensitivity(), "central ranks 4..12 of 15 at >=95% nominal coverage, inconclusive") {
			t.Errorf("seed %d: %s, %s", seed, a.Decision, a.MedianSensitivity())
		}
	}
}
