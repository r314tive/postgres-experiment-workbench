package benchmarkcompare

import (
	"strings"
	"testing"
)

func TestCentralRanks(t *testing.T) {
	for _, tc := range []struct {
		n int
		c float64
		k int
	}{{5, .95, 0}, {5, .9375, 1}, {6, .95, 1}, {7, .95, 1}, {7, .875, 2}, {10, .95, 2}, {100, .95, 40}} {
		if got := centralRank(tc.n, tc.c); got != tc.k {
			t.Errorf("%+v: got %d", tc, got)
		}
	}
}

func TestSensitivityDirectionAndResolution(t *testing.T) {
	threshold := 3.
	z := .05
	a := PairedAnalysis{BootstrapMethod: PairedBootstrapMethod, MinUnits: 5, UnitsN: 5, ConfidenceLevel: .95, Direction: "lower", RegressionThresholdPct: &threshold, Status: "failed", Decision: "regressed"}
	for i := 0; i < 6; i++ {
		a.UnitEffects = append(a.UnitEffects, PairedUnitEffect{Eligible: true, LogRatio: &z})
	}
	a.UnitEffects[0].Eligible = false
	if !strings.Contains(a.MedianSensitivity(), "insufficient units") {
		t.Fatal(a.MedianSensitivity())
	}
	a.UnitEffects[0].Eligible = true
	a.UnitsN++
	if !strings.Contains(a.MedianSensitivity(), "regressed (same classification)") {
		t.Fatal(a.MedianSensitivity())
	}
	a.BootstrapMethod = PairedBootstrapMethodV3
	if a.MedianSensitivity() != "" {
		t.Fatal("legacy estimator")
	}
}
