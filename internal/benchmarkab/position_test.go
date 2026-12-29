package benchmarkab

import (
	"math"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

func TestPGW001Terminal(t *testing.T) {
	for _, tt := range []struct {
		name, direction                      string
		trials                               int
		threshold, multiplier, first, second float64
		wantEffect                           float64
		want, legacy                         string
	}{
		{"latency position only", "lower", 20, 1, 1, 100, 120, 0, "equivalent-within-threshold", "regressed"},
		{"throughput position only", "higher", 10, 3, 1, 120, 100, 0, "equivalent-within-threshold", "improved"},
		{"hidden throughput regression", "higher", 10, 3, .96, 120, 100, -4, "regressed", "equivalent-within-threshold"},
		{"throughput regression without position", "higher", 10, 3, .96, 120, 120, -4, "regressed", "regressed"},
		{"latency regression", "lower", 20, 1, 1.03, 100, 120, -3, "regressed", "regressed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, b := testPlanPairWithConfigs(t)
			for _, plan := range []*benchmarkplan.Plan{&a, &b} {
				plan.Trials, plan.MinValidTrials = tt.trials, tt.trials
				plan.MaxCVPct = 10
				plan.RegressionThresholdPct = &tt.threshold
				plan.Direction = tt.direction
				if tt.direction == "lower" {
					plan.PrimaryMetric = "pgbench.latency_mean_us"
				}
			}
			options := testOptions()
			options.BootstrapResamples = 10000
			p, err := BuildProtocol("ab-position", "native", "baseline", "candidate", a, b, options)
			if err != nil {
				t.Fatal(err)
			}
			x, y := testSeries("ab-position-a", 0, tt.trials), testSeries("ab-position-b", 0, tt.trials)
			for i, order := range p.Orders {
				left, right := tt.first, tt.second
				if order == "BA" {
					left, right = right, left
				}
				*x.Trials[i].PrimaryValue, *y.Trials[i].PrimaryValue = left, right*tt.multiplier
				x.Trials[i].EffectiveSettings = syntheticEffectiveSettings(t, p, x.Trials[i], "16384", "8kB", "configuration file", "170009", false)
				y.Trials[i].EffectiveSettings = syntheticEffectiveSettings(t, p, y.Trials[i], "32768", "8kB", "configuration file", "170009", false)
			}
			for i, arm := range []*benchmarkrun.Series{&x, &y} {
				arm.TrialsPlanned = tt.trials
				status, _, reasons, err := benchmarkrun.EvaluateSeries([]benchmarkplan.Plan{a, b}[i], *arm)
				if err != nil || status != "passed" {
					t.Fatalf("series: %s %v %v", status, reasons, err)
				}
				arm.Status, arm.Reasons = status, reasons
			}
			blocks := DeriveBlocks(p, x, y)
			analysis := analyzeBlocks(p, blocks, producerArch(x))
			legacy := benchmarkcompare.ReplayPairedV3(pairedUnits(blocks), pairedOptions(p), producerArch(x))
			if legacy.Decision != tt.legacy {
				t.Fatalf("legacy control: %+v", legacy)
			}
			settings := assessEffectiveSettings(p, x, y)
			qual := benchmarkqualify.BookendAssessment{Status: benchmarkqualify.BookendStatusRecordedPolicyPassed}
			status, decision, reasons := deriveTerminal(p, x, y, blocks, qual, settings, analysis)
			if decision != tt.want || (status == "failed") != (decision == "regressed") {
				t.Fatalf("terminal: %s %s %v", status, decision, reasons)
			}
			for _, effect := range []float64{analysis.MedianEffectPct, analysis.CILowPct, analysis.CIHighPct} {
				if math.Abs(effect-tt.wantEffect) > 1e-10 {
					t.Fatalf("got %g%%, want %g%%", effect, tt.wantEffect)
				}
			}
			qual.Status = benchmarkqualify.BookendStatusUnqualified
			qual.Reasons = []string{"synthetic unqualified host"}
			if _, unqualified, _ := deriveTerminal(p, x, y, blocks, qual, settings, analysis); unqualified != "inconclusive" {
				t.Fatalf("unqualified host got a verdict: %s", unqualified)
			}
		})
	}
}
