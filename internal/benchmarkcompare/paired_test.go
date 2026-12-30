package benchmarkcompare

import (
	"encoding/json"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// Captured from the pre-M2.1 baseline 207d6a764680028ecdd46ab0d04ee3849e6d8c99.
// The shared diagnostic core must not alter the existing A/B v3 analysis wire
// result while A/A reuses its paired calculations.
const preM21PairedAnalysisGolden = `{"design":"paired-counterbalanced-ab-ba","direction":"higher","bootstrap_method":"percentile-cluster-bootstrap-of-block-median","bootstrap_resamples":2000,"bootstrap_seed":24301,"confidence_level":0.95,"regression_threshold_pct":5,"min_units":5,"total_units":6,"units_n":6,"blocks_n":12,"unit_effects":[{"unit_index":1,"eligible":true,"ab_effect_pct":2.0000000000000018,"ba_effect_pct":-2.0000000000000018},{"unit_index":2,"eligible":true,"ab_effect_pct":5.000000000000004,"ba_effect_pct":-1.0000000000000009},{"unit_index":3,"eligible":true,"ab_effect_pct":1.0000000000000009,"ba_effect_pct":4.0000000000000036},{"unit_index":4,"eligible":true,"ab_effect_pct":-3.0000000000000027,"ba_effect_pct":3.0000000000000027},{"unit_index":5,"eligible":true,"ab_effect_pct":6.000000000000005,"ba_effect_pct":0},{"unit_index":6,"eligible":true,"ab_effect_pct":-1.0000000000000009,"ba_effect_pct":7.000000000000006}],"median_effect_pct":1.5000000000000013,"ci_low_pct":0.5000000000000004,"ci_high_pct":2.500000000000002,"status":"passed","decision":"improved","reasons":[]}`

func TestAnalyzePairedMatchesPreM21WireGolden(t *testing.T) {
	units := []CounterbalanceUnit{
		pairedUnit(100, 102, 100, 98),
		pairedUnit(100, 105, 100, 99),
		pairedUnit(100, 101, 100, 104),
		pairedUnit(100, 97, 100, 103),
		pairedUnit(100, 106, 100, 100),
		pairedUnit(100, 99, 100, 107),
	}
	content, err := json.Marshal(ReplayPairedV3(units, validPairedOptions("higher"), "amd64"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != preM21PairedAnalysisGolden {
		t.Fatalf("A/B v3 paired analysis encoding changed\ngot:  %s\nwant: %s", content, preM21PairedAnalysisGolden)
	}
}

func TestAnalyzePairedDiagnosticsSharesCalculationWithoutDecisionFields(t *testing.T) {
	units := []CounterbalanceUnit{
		pairedUnit(100, 102, 100, 98),
		pairedUnit(100, 105, 100, 99),
		pairedUnit(100, 101, 100, 104),
		pairedUnit(100, 97, 100, 103),
		pairedUnit(100, 106, 100, 100),
		pairedUnit(100, 99, 100, 107),
	}
	options := validPairedOptions("higher")
	diagnostics := AnalyzePairedDiagnostics(units, PairedDiagnosticOptions{
		Direction:          options.Direction,
		MinUnits:           options.MinUnits,
		BootstrapResamples: options.BootstrapResamples,
		ConfidenceLevel:    options.ConfidenceLevel,
		Seed:               options.Seed,
	})
	analysis := ReplayPairedV3(units, options, runtime.GOARCH)
	if diagnostics.Status != "complete" || diagnostics.AlgorithmVersion != PairedDiagnosticsVersion {
		t.Fatalf("unexpected decision-free diagnostics: %#v", diagnostics)
	}
	if diagnostics.MedianEffectPct == nil || diagnostics.CILowPct == nil || diagnostics.CIHighPct == nil {
		t.Fatalf("complete diagnostics omitted estimates: %#v", diagnostics)
	}
	if *diagnostics.MedianEffectPct != analysis.MedianEffectPct || *diagnostics.CILowPct != analysis.CILowPct || *diagnostics.CIHighPct != analysis.CIHighPct || !reflect.DeepEqual(diagnostics.UnitEffects, analysis.UnitEffects) {
		t.Fatalf("diagnostics diverged from A/B paired calculation:\ndiagnostics=%#v\nanalysis=%#v", diagnostics, analysis)
	}
	encoded, err := json.Marshal(diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"\"decision\"", "regression_threshold_pct"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("decision-only field %q leaked into diagnostics: %s", forbidden, encoded)
		}
	}
}

func TestAnalyzePairedDiagnosticsRetainsExactZero(t *testing.T) {
	units := repeatedPairedUnits(5,
		PairedBlock{Valid: true, Baseline: 100, Candidate: 100},
		PairedBlock{Valid: true, Baseline: 100, Candidate: 100},
	)
	diagnostics := AnalyzePairedDiagnostics(units, PairedDiagnosticOptions{
		Direction:          "higher",
		MinUnits:           MinimumPairedUnits,
		BootstrapResamples: 1000,
		ConfidenceLevel:    0.95,
		Seed:               42,
	})
	if diagnostics.Status != "complete" || diagnostics.MedianEffectPct == nil || diagnostics.CILowPct == nil || diagnostics.CIHighPct == nil || *diagnostics.MedianEffectPct != 0 || *diagnostics.CILowPct != 0 || *diagnostics.CIHighPct != 0 {
		t.Fatalf("exact-zero diagnostics were not retained: %#v", diagnostics)
	}
	encoded, err := json.Marshal(diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\"median_effect_pct\":0", "\"ci_low_pct\":0", "\"ci_high_pct\":0"} {
		if !strings.Contains(string(encoded), want) {
			t.Fatalf("exact-zero field %q was omitted: %s", want, encoded)
		}
	}
}

func TestAnalyzePairedDiagnosticsUsesIncompleteAndInvalidStates(t *testing.T) {
	units := repeatedPairedUnits(5,
		PairedBlock{Valid: true, Baseline: 100, Candidate: 100},
		PairedBlock{Valid: true, Baseline: 100, Candidate: 100},
	)
	options := PairedDiagnosticOptions{Direction: "higher", MinUnits: 5, BootstrapResamples: 1000, ConfidenceLevel: 0.95, Seed: 42}
	units[0].BA.Valid = false
	if got := AnalyzePairedDiagnostics(units, options); got.Status != "incomplete" || got.UnitsN != 4 || !pairedReasonContains(got.Reasons, "at least 5 complete") {
		t.Fatalf("incomplete population was not diagnostic-only: %#v", got)
	}
	options.Direction = "sideways"
	if got := AnalyzePairedDiagnostics(units, options); got.Status != "invalid" || !pairedReasonContains(got.Reasons, "direction must") {
		t.Fatalf("invalid contract was not rejected: %#v", got)
	}
}

func TestAnalyzePairedNormalizesHigherAndLowerEffects(t *testing.T) {
	tests := []struct {
		name         string
		direction    string
		abCandidate  float64
		baCandidate  float64
		wantMedian   float64
		wantStatus   string
		wantDecision string
	}{
		{
			name:         "higher is better",
			direction:    "higher",
			abCandidate:  110,
			baCandidate:  120,
			wantMedian:   100 * (math.Sqrt(1.1*1.2) - 1),
			wantStatus:   "passed",
			wantDecision: "improved",
		},
		{
			name:         "lower is better",
			direction:    "lower",
			abCandidate:  110,
			baCandidate:  120,
			wantMedian:   -100 * (math.Sqrt(1.1*1.2) - 1),
			wantStatus:   "failed",
			wantDecision: "regressed",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			units := repeatedPairedUnits(5, PairedBlock{Valid: true, Baseline: 100, Candidate: test.abCandidate}, PairedBlock{Valid: true, Baseline: 100, Candidate: test.baCandidate})
			options := validPairedOptions(test.direction)

			analysis := AnalyzePaired(units, options)

			if analysis.Status != test.wantStatus || analysis.Decision != test.wantDecision {
				t.Fatalf("unexpected decision: %#v", analysis)
			}
			if analysis.TotalUnits != 5 || analysis.UnitsN != 5 || analysis.BlocksN != 10 {
				t.Fatalf("unexpected population counts: %#v", analysis)
			}
			assertPairedClose(t, analysis.MedianEffectPct, test.wantMedian)
			assertPairedClose(t, analysis.CILowPct, test.wantMedian)
			assertPairedClose(t, analysis.CIHighPct, test.wantMedian)
			if len(analysis.UnitEffects) != 5 || !analysis.UnitEffects[0].Eligible {
				t.Fatalf("unit effects were not retained: %#v", analysis.UnitEffects)
			}
			assertPairedEffect(t, analysis.UnitEffects[0].ABEffectPct, normalizedChange(100, test.abCandidate, test.direction))
			assertPairedEffect(t, analysis.UnitEffects[0].BAEffectPct, normalizedChange(100, test.baCandidate, test.direction))
		})
	}
}

func TestAnalyzePairedBootstrapResamplesWholeCounterbalanceUnits(t *testing.T) {
	// Every unit contains the same opposing pair. A cluster bootstrap must keep
	// the pair together, making every resampled median exactly zero. Sampling
	// flattened blocks independently would produce a non-zero interval.
	units := repeatedPairedUnits(5,
		PairedBlock{Valid: true, Baseline: 1, Candidate: 0.5},
		PairedBlock{Valid: true, Baseline: 1, Candidate: 2},
	)
	options := validPairedOptions("higher")
	threshold := 60.0
	options.RegressionThresholdPct = &threshold

	analysis := AnalyzePaired(units, options)

	if analysis.Status != "passed" || analysis.Decision != "equivalent-within-threshold" {
		t.Fatalf("unexpected paired decision: %#v", analysis)
	}
	if analysis.MedianEffectPct != 0 || analysis.CILowPct != 0 || analysis.CIHighPct != 0 {
		t.Fatalf("bootstrap did not preserve whole units: %#v", analysis)
	}
}

func TestAnalyzePairedExcludesWholeUnitWhenEitherBlockIsInvalid(t *testing.T) {
	units := repeatedPairedUnits(6,
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
	)
	units[2].BA = PairedBlock{Valid: false}

	analysis := AnalyzePaired(units, validPairedOptions("higher"))

	if analysis.Status != "passed" || analysis.Decision != "improved" {
		t.Fatalf("an ineligible unit poisoned the complete population: %#v", analysis)
	}
	if analysis.TotalUnits != 6 || analysis.UnitsN != 5 || analysis.BlocksN != 10 {
		t.Fatalf("partial unit entered the statistical population: %#v", analysis)
	}
	if len(analysis.UnitEffects) != 6 || analysis.UnitEffects[2].Eligible || analysis.UnitEffects[2].ABEffectPct == nil || analysis.UnitEffects[2].BAEffectPct != nil {
		t.Fatalf("excluded unit was not represented correctly: %#v", analysis.UnitEffects)
	}
}

func TestAnalyzePairedInsufficientCompleteUnitsIsInconclusive(t *testing.T) {
	units := repeatedPairedUnits(5,
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
	)
	units[4].AB = PairedBlock{Valid: false}

	analysis := AnalyzePaired(units, validPairedOptions("higher"))

	if analysis.Status != "inconclusive" || analysis.Decision != "inconclusive" || analysis.UnitsN != 4 || analysis.BlocksN != 8 {
		t.Fatalf("insufficient complete units did not fail closed: %#v", analysis)
	}
	if !pairedReasonContains(analysis.Reasons, "at least 5 complete valid AB/BA units are required") || !pairedReasonContains(analysis.Reasons, "1 counterbalance units were excluded") {
		t.Fatalf("population failure reasons are incomplete: %v", analysis.Reasons)
	}
}

func TestAnalyzePairedRejectsMalformedBlockValues(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func(*CounterbalanceUnit)
		wantReason string
	}{
		{"zero baseline", func(unit *CounterbalanceUnit) { unit.AB.Baseline = 0 }, "baseline must be finite and non-zero"},
		{"zero candidate", func(unit *CounterbalanceUnit) { unit.AB.Candidate = 0 }, "candidate must be finite and non-zero"},
		{"negative baseline", func(unit *CounterbalanceUnit) { unit.BA.Baseline = -1 }, "must be positive"},
		{"negative candidate in partial unit", func(unit *CounterbalanceUnit) { unit.AB.Valid = false; unit.BA.Candidate = -1 }, "must be positive"},
		{"nan baseline", func(unit *CounterbalanceUnit) { unit.BA.Baseline = math.NaN() }, "baseline must be finite and non-zero"},
		{"infinite candidate", func(unit *CounterbalanceUnit) { unit.BA.Candidate = math.Inf(1) }, "candidate must be finite and non-zero"},
		{"overflowing effect", func(unit *CounterbalanceUnit) {
			unit.AB.Baseline = math.SmallestNonzeroFloat64
			unit.AB.Candidate = math.MaxFloat64
		}, "normalized effect overflowed"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			units := repeatedPairedUnits(5,
				PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
				PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
			)
			test.mutate(&units[0])

			analysis := AnalyzePaired(units, validPairedOptions("higher"))

			if analysis.Status != "invalid" || analysis.Decision != "invalid" || !pairedReasonContains(analysis.Reasons, test.wantReason) {
				t.Fatalf("malformed block did not fail closed: %#v", analysis)
			}
		})
	}
}

func TestAnalyzePairedRejectsInvalidStatisticalContract(t *testing.T) {
	negativeThreshold := -1.0
	nanThreshold := math.NaN()
	tests := []struct {
		name       string
		mutate     func(*PairedOptions)
		wantReason string
	}{
		{"direction", func(options *PairedOptions) { options.Direction = "sideways" }, "direction must be higher or lower"},
		{"min units", func(options *PairedOptions) { options.MinUnits = MinimumPairedUnits - 1 }, "min units must be at least 5"},
		{"too few resamples", func(options *PairedOptions) { options.BootstrapResamples = 999 }, "bootstrap resamples must be between"},
		{"too many resamples", func(options *PairedOptions) { options.BootstrapResamples = 1000001 }, "bootstrap resamples must be between"},
		{"low confidence", func(options *PairedOptions) { options.ConfidenceLevel = 0.5 }, "confidence level must be finite"},
		{"high confidence", func(options *PairedOptions) { options.ConfidenceLevel = 1 }, "confidence level must be finite"},
		{"nan confidence", func(options *PairedOptions) { options.ConfidenceLevel = math.NaN() }, "confidence level must be finite"},
		{"negative threshold", func(options *PairedOptions) { options.RegressionThresholdPct = &negativeThreshold }, "regression threshold must be finite and non-negative"},
		{"nan threshold", func(options *PairedOptions) { options.RegressionThresholdPct = &nanThreshold }, "regression threshold must be finite and non-negative"},
	}
	units := repeatedPairedUnits(5,
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
	)

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := validPairedOptions("higher")
			test.mutate(&options)

			analysis := AnalyzePaired(units, options)

			if analysis.Status != "invalid" || analysis.Decision != "invalid" || !pairedReasonContains(analysis.Reasons, test.wantReason) {
				t.Fatalf("invalid analysis contract did not fail closed: %#v", analysis)
			}
		})
	}
}

func TestAnalyzePairedRequiresPredeclaredThresholdForVerdict(t *testing.T) {
	units := repeatedPairedUnits(5,
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
		PairedBlock{Valid: true, Baseline: 100, Candidate: 110},
	)
	options := validPairedOptions("higher")
	options.RegressionThresholdPct = nil

	analysis := AnalyzePaired(units, options)

	if analysis.Status != "inconclusive" || analysis.Decision != "inconclusive" || !pairedReasonContains(analysis.Reasons, "predeclared regression threshold") {
		t.Fatalf("missing predeclared threshold produced a verdict: %#v", analysis)
	}
	assertPairedClose(t, analysis.MedianEffectPct, 10)
	assertPairedClose(t, analysis.CILowPct, 10)
	assertPairedClose(t, analysis.CIHighPct, 10)
}

func TestAnalyzePairedSeededBootstrapIsDeterministic(t *testing.T) {
	units := []CounterbalanceUnit{
		pairedUnit(100, 102, 100, 98),
		pairedUnit(100, 105, 100, 99),
		pairedUnit(100, 101, 100, 104),
		pairedUnit(100, 97, 100, 103),
		pairedUnit(100, 106, 100, 100),
		pairedUnit(100, 99, 100, 107),
	}
	options := validPairedOptions("higher")
	options.Seed = 0x123456789abcdef0

	first := AnalyzePaired(units, options)
	second := AnalyzePaired(units, options)

	if !reflect.DeepEqual(first, second) {
		t.Fatalf("seeded paired bootstrap is not deterministic:\nfirst=%#v\nsecond=%#v", first, second)
	}
}

func validPairedOptions(direction string) PairedOptions {
	threshold := 5.0
	return PairedOptions{
		Direction:              direction,
		RegressionThresholdPct: &threshold,
		MinUnits:               MinimumPairedUnits,
		BootstrapResamples:     2000,
		ConfidenceLevel:        0.95,
		Seed:                   0x5eed,
	}
}

func repeatedPairedUnits(count int, ab, ba PairedBlock) []CounterbalanceUnit {
	units := make([]CounterbalanceUnit, count)
	for index := range units {
		units[index] = CounterbalanceUnit{AB: ab, BA: ba}
	}
	return units
}

func pairedUnit(abBaseline, abCandidate, baBaseline, baCandidate float64) CounterbalanceUnit {
	return CounterbalanceUnit{
		AB: PairedBlock{Valid: true, Baseline: abBaseline, Candidate: abCandidate},
		BA: PairedBlock{Valid: true, Baseline: baBaseline, Candidate: baCandidate},
	}
}

func pairedReasonContains(reasons []string, want string) bool {
	for _, reason := range reasons {
		if strings.Contains(reason, want) {
			return true
		}
	}
	return false
}

func assertPairedClose(t *testing.T, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("got %g, want %g", got, want)
	}
}

func assertPairedEffect(t *testing.T, got *float64, want float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("missing block effect; want %g", want)
	}
	assertPairedClose(t, *got, want)
}
