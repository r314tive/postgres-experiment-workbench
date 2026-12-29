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
