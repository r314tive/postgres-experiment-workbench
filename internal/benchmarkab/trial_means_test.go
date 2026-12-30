package benchmarkab

import (
	"bytes"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
)

func TestTrialMeanWarning(t *testing.T) {
	for _, tc := range []struct {
		direction    string
		common, rare float64
		want         string
		warn         bool
	}{
		{"lower", 98, 118, "improved", true},
		{"lower", 100, 118, "equivalent-within-threshold", true},
		{"higher", 102, 82, "improved", true},
		{"lower", 98, 98, "improved", false},
		{"higher", 102, 102, "improved", false},
	} {
		var blocks []Block
		for i := 0; i < 27; i++ {
			x, y := 100., tc.common
			if i*5%27 < 8 {
				y = tc.rare
			}
			b := Block{Status: "passed", BaselineValue: &x, CandidateValue: &y}
			blocks = append(blocks, b, b)
		}
		threshold := 3.
		a := benchmarkcompare.AnalyzePaired(pairedUnits(blocks), benchmarkcompare.PairedOptions{Direction: tc.direction, MinUnits: 27, RegressionThresholdPct: &threshold, ConfidenceLevel: .95, Seed: 42, BootstrapResamples: 10000})
		if a.Decision != tc.want {
			t.Fatalf("%+v: %s", tc, a.Decision)
		}
		r := Result{SchemaVersion: RunSchemaVersion, Status: a.Status, Decision: a.Decision, Analysis: a, Blocks: blocks}
		var buf bytes.Buffer
		if err := RenderReport(&buf, r); err != nil || !strings.Contains(buf.String(), "54 trials per arm") || strings.Contains(buf.String(), "WARNING") != tc.warn {
			t.Fatalf("%+v: %s %v", tc, buf.String(), err)
		}
	}
}

func TestTrialMeanBoundaryAndEligibility(t *testing.T) {
	x, y := 100., 103.
	b := Block{Status: "passed", BaselineValue: &x, CandidateValue: &y}
	threshold := 3.
	a := benchmarkcompare.PairedAnalysis{Status: "passed", UnitsN: 5, MinUnits: 5, RegressionThresholdPct: &threshold, Direction: "lower"}
	r := Result{SchemaVersion: RunSchemaVersion, Status: "passed", Analysis: a}
	for i := 0; i < 5; i++ {
		r.Blocks = append(r.Blocks, b, b)
		r.Analysis.UnitEffects = append(r.Analysis.UnitEffects, benchmarkcompare.PairedUnitEffect{Eligible: true})
	}
	r.Blocks = append(r.Blocks, Block{}, b)
	r.Analysis.UnitEffects = append(r.Analysis.UnitEffects, benchmarkcompare.PairedUnitEffect{})
	var buf bytes.Buffer
	if err := RenderReport(&buf, r); err != nil || strings.Contains(buf.String(), "WARNING") || !strings.Contains(buf.String(), "10 trials per arm, positive is better): -3%") {
		t.Fatal(buf.String(), err)
	}
	r.Status = "invalid"
	buf.Reset()
	if err := RenderReport(&buf, r); err != nil || strings.Contains(buf.String(), "trial") {
		t.Fatal(buf.String(), err)
	}
}
