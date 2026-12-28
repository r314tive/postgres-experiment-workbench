package benchmarkstudy

import (
	"math"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
)

// In each quartet the baseline is 100; the second run is multiplied by
// p/100 and the candidate by m. Both multipliers can vary across units.
func logStudyBlocks(ratios []float64, direction string, withPosition, reverse bool) []Block {
	var blocks []Block
	for i, m := range ratios {
		p := 100.
		if withPosition {
			p = float64(118 + i)
		}
		add := func(order string, a, b float64) {
			effect := 100 * (b/a - 1)
			if direction == "lower" {
				effect = -effect
			}
			blocks = append(blocks, Block{Number: len(blocks) + 1, Unit: i + 1, PlannedOrder: order, Status: "passed", BaselineValue: &a, CandidateValue: &b, EffectPct: &effect})
		}
		if reverse {
			add("BA", p, 100*m)
			add("AB", 100, p*m)
		} else {
			add("AB", 100, p*m)
			add("BA", p, 100*m)
		}
	}
	return blocks
}

func TestStudyDirectedLogReference(t *testing.T) {
	// Independently computed from the geometric mean and t(.975,4)=2.776445105198.
	for _, d := range []string{"higher", "lower"} {
		mean, lo, hi := .090626308512, -10.160401446682, 11.511333934607
		if d == "lower" {
			mean, lo, hi = -mean, -hi, -lo
		}
		for _, position := range []bool{false, true} {
			for _, reverse := range []bool{false, true} {
				blocks := logStudyBlocks([]float64{.91, .96, .99, 1.01, 1.15}, d, position, reverse)
				a, diag := AnalyzeBlocks(blocks, 5, .95, 1, d)
				x := a.LogEstimate
				if a.Status != "complete" || diag.Status != "complete" || x == nil || a.Estimate != nil || a.Method != benchmarkdesign.AnalysisMethodV3 || a.Scope != AnalysisScope || a.Decision != "regression-not-established" {
					t.Fatalf("%s: %+v", d, a)
				}
				if math.Abs(x.MeanEffectPct-mean) > 1e-10 || math.Abs(x.CILowPct-lo) > 1e-10 || math.Abs(x.CIHighPct-hi) > 1e-10 || math.Abs(x.Model.SampleStddevLogPoints-8.7020479666) > 1e-9 {
					t.Fatalf("%s: %+v", d, x)
				}
			}
		}
	}
}

func TestStudyPositionOnlyAndMeasuredRegression(t *testing.T) {
	for _, d := range []string{"higher", "lower"} {
		for _, m := range []float64{1, .96} {
			blocks := logStudyBlocks([]float64{m, m, m, m, m}, d, true, false)
			a, _ := AnalyzeBlocks(blocks, 5, .95, 1, d)
			if a.Status != "invalid" || a.Decision != "inconclusive" || a.LogEstimate != nil || len(a.Units) != 5 {
				t.Fatalf("spurious precision: %+v", a)
			}
			if m == 1 {
				for _, u := range a.Units {
					if u.CenterEffectPct != 0 {
						t.Fatal("position bias", u)
					}
				}
				legacy, _ := analyzeLegacyBlocks(blocks, 5, .95, 1)
				if d == "lower" && legacy.Decision != "regressed" {
					t.Fatal("legacy control did not reproduce PGW-001", legacy)
				}
			}
		}
		m := .97
		if d == "lower" {
			m = 1.03
		}
		ratios := []float64{m * math.Exp(-.002), m * math.Exp(-.001), m, m * math.Exp(.001), m * math.Exp(.002)}
		blocks := logStudyBlocks(ratios, d, true, true)
		a, _ := AnalyzeBlocks(blocks, 5, .95, 1, d)
		x := a.LogEstimate
		if x == nil || math.Abs(x.MeanEffectPct+3) > 1e-10 || a.Decision != "regressed" {
			t.Fatalf("known regression: %+v", a)
		}
		for _, delta := range []float64{0, 1e-6, -1e-6} {
			b, _ := AnalyzeBlocks(blocks, 5, .95, -x.CIHighPct+delta, d)
			if b.Status != "complete" || (b.Decision == "regressed") != (delta < 0) {
				t.Fatalf("strict boundary: %+v", b)
			}
		}
	}
}

func TestStudyLogInvalidPopulation(t *testing.T) {
	for _, mutate := range []func([]Block){
		func(b []Block) {
			v := -1.
			b[0].BaselineValue = &v
			*b[0].EffectPct = 100 * (*b[0].CandidateValue/v - 1)
		},
		func(b []Block) { b[1].CandidateValue = nil },
		func(b []Block) { b[3].PlannedOrder = "AB" },
		func(b []Block) { *b[4].EffectPct += 1 },
	} {
		blocks := logStudyBlocks([]float64{.76, .81, .82, .83, .84}, "higher", true, false)
		mutate(blocks)
		a, _ := AnalyzeBlocks(blocks, 5, .95, 1, "higher")
		if a.Status != "invalid" || a.LogEstimate != nil || a.Decision != "inconclusive" || len(a.Reasons) == 0 {
			t.Fatal(a)
		}
	}
}

func TestLogDecisionBeforeLossyPercentConversion(t *testing.T) {
	// Near 100% a few ulps in percent can span an order of magnitude in B/A.
	blocks := logStudyBlocks([]float64{1e-16, 1.01e-16, 1.02e-16, 1.03e-16, 1.04e-16}, "higher", false, false)
	a, _ := AnalyzeBlocks(blocks, 5, .95, 99.9999999999999, "higher")
	if a.Decision != "regressed" {
		t.Fatalf("expected a log-scale regression: %+v", a)
	}
}
