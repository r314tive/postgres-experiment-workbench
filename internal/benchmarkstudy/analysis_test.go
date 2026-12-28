package benchmarkstudy

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkphase"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

// The numerical reference is the independent Python quadrature fixture, not
// output from AnalyzeUnitCenters. Symmetric arithmetic sequences have mean -20
// and sample variance n(n+1)/12, giving independent closed-form CI expectations.
func TestStudyAnalysisIndependentIntervals(t *testing.T) {
	data, err := os.ReadFile("../benchmarkdesign/testdata/student-t-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Critical [][3]float64 `json:"t_critical"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Critical) < 138 {
		t.Fatal("independent reference is incomplete")
	}
	for _, row := range fixture.Critical {
		n, confidence, critical := int(row[0]), row[1], row[2]
		centers := make([]float64, n)
		for i := range centers {
			centers[i] = float64(i) - float64(n-1)/2 - 20
		}
		analysis, _ := analyzeLegacyBlocks(studyTestBlocks(centers, 10, true), n, confidence, 5)
		if analysis.Status != "complete" || analysis.Estimate == nil {
			t.Fatalf("n=%d confidence=%g: %+v", n, confidence, analysis)
		}
		got := analysis.Estimate
		sd := math.Sqrt(float64(n*(n+1)) / 12)
		se := math.Sqrt(float64(n+1) / 12)
		studyAssertNear(t, "mean", got.MeanEffectPct, -20, 1e-12)
		studyAssertNear(t, "sample SD", got.SampleStddevPct, sd, 1e-12)
		studyAssertNear(t, "SE", got.SEPct, se, 1e-12)
		studyAssertNear(t, "critical", got.CriticalT, critical, 2e-10)
		studyAssertNear(t, "CI low", got.CILowPct, -20-critical*se, 1e-9)
		studyAssertNear(t, "CI high", got.CIHighPct, -20+critical*se, 1e-9)
		if analysis.Method != benchmarkdesign.AnalysisMethodV2 || analysis.Scope != legacyAnalysisScope || analysis.ExpectedUnits != n || analysis.CompleteUnits != n {
			t.Fatalf("contract fields: %+v", analysis)
		}
	}
}

func TestStudyAnalysisUsesActualOrdersAndCancelsOffsets(t *testing.T) {
	centers := []float64{-2, -1, 0, 1, 2}
	forward := studyTestBlocks(centers, 10, false)
	reversed := studyTestBlocks(centers, 10, true)
	a, diag := analyzeLegacyBlocks(forward, 5, .95, 5)
	b, other := analyzeLegacyBlocks(reversed, 5, .95, 5)
	plain, control := analyzeLegacyBlocks(studyTestBlocks(centers, 0, true), 5, .95, 5)
	if a.Status != "complete" || !reflect.DeepEqual(a, b) || !reflect.DeepEqual(a.Estimate, plain.Estimate) {
		t.Fatalf("orientation or cancelling order offset changed unit-mean analysis: %+v %+v %+v", a, b, plain)
	}
	if a.Units[0].ABEffectPct != 8 || a.Units[0].BAEffectPct != -12 || a.Units[0].CenterEffectPct != -2 {
		t.Fatalf("AB/BA were assigned by slice parity: %+v", a.Units)
	}
	if diag.OrderEffectPct == nil || other.OrderEffectPct == nil || *diag.OrderEffectPct != 20 || *other.OrderEffectPct != 20 || control.OrderEffectPct == nil || *control.OrderEffectPct != 0 {
		t.Fatalf("descriptive order contrast was lost: %+v %+v %+v", diag, other, control)
	}
	if diag.UnitTrendPctPerUnit == nil || *diag.UnitTrendPctPerUnit != 1 || a.Decision != "regression-not-established" {
		t.Fatalf("unit trend changed the inference gate: %+v %+v", a, diag)
	}
	if diag.Scope != StudyDiagnosticsScope || diag.Status != "complete" {
		t.Fatalf("diagnostic contract: %+v", diag)
	}
}

func TestStudyAnalysisRegressionBoundaryAndNoAdditionalClaims(t *testing.T) {
	blocks := studyTestBlocks([]float64{-12, -11, -10, -9, -8}, 0, true)
	base, _ := analyzeLegacyBlocks(blocks, 5, .95, 5)
	if base.Estimate == nil || base.Decision != "regressed" {
		t.Fatalf("strong regression: %+v", base)
	}
	boundary := -base.Estimate.CIHighPct
	for _, test := range []struct {
		threshold float64
		want      string
	}{
		{math.Nextafter(boundary, 0), "regressed"},
		{boundary, "regression-not-established"},
		{math.Nextafter(boundary, math.Inf(1)), "regression-not-established"},
	} {
		a, _ := analyzeLegacyBlocks(blocks, 5, .95, test.threshold)
		if a.Decision != test.want {
			t.Fatalf("threshold %.17g decision %q want %q", test.threshold, a.Decision, test.want)
		}
	}
	for _, center := range []float64{0, 20, -5} {
		a, _ := analyzeLegacyBlocks(studyTestBlocks([]float64{center - 2, center - 1, center, center + 1, center + 2}, 0, false), 5, .95, 5)
		if a.Decision != "regression-not-established" {
			t.Fatalf("unplanned equivalence/improvement/no-regression claim: %+v", a)
		}
	}
}

func TestStudyAnalysisRejectsIncompleteAndChangedPopulation(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func([]Block) []Block
	}{
		{"missing block", func(b []Block) []Block { return b[:len(b)-1] }},
		{"missing unit", func(b []Block) []Block { return b[:len(b)-2] }},
		{"extra block", func(b []Block) []Block { return append(b, b[0]) }},
		{"extra unit", func(b []Block) []Block { return append(b, b[0], b[1]) }},
		{"duplicate AB", func(b []Block) []Block { b[0].PlannedOrder = "AB"; b[1].PlannedOrder = "AB"; return b }},
		{"duplicate BA", func(b []Block) []Block { b[0].PlannedOrder = "BA"; b[1].PlannedOrder = "BA"; return b }},
		{"unsupported order", func(b []Block) []Block { b[0].PlannedOrder = "AA"; return b }},
		{"wrong block number", func(b []Block) []Block { b[1].Number = 1; return b }},
		{"wrong unit number", func(b []Block) []Block { b[1].Unit = 2; return b }},
		{"failed block", func(b []Block) []Block { b[1].Status = "failed"; return b }},
		{"unresolved reason", func(b []Block) []Block { b[1].Reasons = []string{"unresolved"}; return b }},
		{"missing baseline", func(b []Block) []Block { b[1].BaselineValue = nil; return b }},
		{"missing candidate", func(b []Block) []Block { b[1].CandidateValue = nil; return b }},
		{"missing effect", func(b []Block) []Block { b[1].EffectPct = nil; return b }},
		{"nonfinite effect", func(b []Block) []Block { b[1].EffectPct = studyTestFloat(math.NaN()); return b }},
		{"infinite baseline", func(b []Block) []Block { b[1].BaselineValue = studyTestFloat(math.Inf(1)); return b }},
		{"zero candidate", func(b []Block) []Block { b[1].CandidateValue = studyTestFloat(0); return b }},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, _ := analyzeLegacyBlocks(test.mutate(studyTestBlocks([]float64{-12, -11, -10, -9, -8}, 0, true)), 5, .95, 5)
			if a.Status != "invalid" || a.Decision != "inconclusive" || a.Estimate != nil || len(a.Reasons) == 0 {
				t.Fatalf("invalid study issued inference: %+v", a)
			}
		})
	}
	for _, n := range []int{-1, 0, 4, 6, 51, int(^uint(0) >> 1)} {
		a, _ := analyzeLegacyBlocks(studyTestBlocks([]float64{-2, -1, 0, 1, 2}, 0, false), n, .95, 5)
		if a.Estimate != nil || a.Status != "invalid" {
			t.Fatalf("invalid expected N=%d: %+v", n, a)
		}
	}
	for _, c := range []float64{0, .79, 1, math.NaN(), math.Inf(1)} {
		a, _ := analyzeLegacyBlocks(studyTestBlocks([]float64{-2, -1, 0, 1, 2}, 0, false), 5, c, 5)
		if a.Estimate != nil || a.Status != "invalid" {
			t.Fatalf("invalid confidence %g", c)
		}
	}
	for _, threshold := range []float64{-1, math.NaN(), math.Inf(1)} {
		a, _ := analyzeLegacyBlocks(studyTestBlocks([]float64{-2, -1, 0, 1, 2}, 0, false), 5, .95, threshold)
		if a.Estimate != nil || a.Status != "invalid" {
			t.Fatalf("invalid threshold %g", threshold)
		}
	}
	zero, diag := analyzeLegacyBlocks(studyTestBlocks([]float64{0, 0, 0, 0, 0}, 0, false), 5, .95, 5)
	if zero.Status != "invalid" || zero.Estimate != nil || !strings.Contains(strings.Join(zero.Reasons, " "), "positive observed standard deviation") || diag.Status != "complete" {
		t.Fatalf("zero-SD replaced with a floor or suppressed descriptive zeros: %+v %+v", zero, diag)
	}
}

func TestStudyAnalysisDescriptiveSecularDriftAndMissingness(t *testing.T) {
	blocks := studyTestBlocks([]float64{-2, -1, 0, 1, 2}, 0, true)
	for i := range blocks {
		value := 100 + 10*float64(i)
		blocks[i].BaselineValue = studyTestFloat(value)
		blocks[i].CandidateValue = studyTestFloat(value)
		blocks[i].EffectPct = studyTestFloat(0)
	}
	a, d := analyzeLegacyBlocks(blocks, 5, .95, 5)
	if a.Estimate != nil || d.TimeTrendPctPerBlock == nil || d.OrderEffectPct == nil || *d.OrderEffectPct != 0 || d.UnitTrendPctPerUnit == nil || *d.UnitTrendPctPerUnit != 0 {
		t.Fatalf("shared drift diagnostics: %+v %+v", a, d)
	}
	studyAssertNear(t, "raw secular trend", *d.TimeTrendPctPerBlock, 100*10.0/145, 1e-12)
	// BA first: missing baseline is second-position missingness, not first.
	blocks[0].BaselineValue = nil
	// AB next: missing candidate is again second-position missingness.
	blocks[1].CandidateValue = nil
	a, d = analyzeLegacyBlocks(blocks, 5, .95, 5)
	m := d.Missingness
	if a.Status != "invalid" || a.CompleteUnits != 4 || m.CompleteBlocks != 8 || m.BaselineMissingBlocks != 1 || m.CandidateMissingBlocks != 1 || m.FirstMissingBlocks != 0 || m.SecondMissingBlocks != 2 || m.ABIncompleteBlocks != 1 || m.BAIncompleteBlocks != 1 || m.BaselineMissingRate != .1 || m.RoleAsymmetryRate != 0 || m.PositionAsymmetryRate != -.2 {
		t.Fatalf("role/position missingness: %+v %+v", a, m)
	}
	if len(a.Units) != 4 || a.Units[0].Unit != 2 {
		t.Fatalf("partial diagnostics renumbered remaining units: %+v", a.Units)
	}
}

func TestStudyDeriveBlocksReplaysDeclaredRolesAndDirections(t *testing.T) {
	schedule, baseline, candidate := studyTestSeries()
	before, _ := json.Marshal([]benchmarkrun.Series{baseline, candidate})
	blocks := DeriveBlocks(schedule, "higher", baseline, candidate)
	if len(blocks) != 10 {
		t.Fatalf("block count: %d", len(blocks))
	}
	for i, block := range blocks {
		first, second := "baseline", "candidate"
		if block.PlannedOrder == "BA" {
			first, second = second, first
		}
		if block.Number != i+1 || block.Unit != i/2+1 || block.Status != "passed" || len(block.Executions) != 2 || block.Executions[0].Role != first || block.Executions[1].Role != second || block.Executions[0].Position != 1 || block.Executions[1].Position != 2 || block.Executions[0].Trial != i+1 || block.Executions[1].Trial != i+1 {
			t.Fatalf("wrong schedule reconstruction: %+v", block)
		}
		for _, e := range block.Executions {
			if e.TrialRunID != fmt.Sprintf("%s-%d", e.Role, i+1) || e.SeriesRunID != e.Role || e.PhaseDigest != "sha256:"+strings.Repeat("a", 64) {
				t.Fatalf("unbound execution evidence: %+v", e)
			}
		}
	}
	lower := DeriveBlocks(schedule, "lower", baseline, candidate)
	for i := range blocks {
		if *lower[i].EffectPct != -*blocks[i].EffectPct {
			t.Fatalf("direction changed denominator or roles: %+v %+v", blocks[i], lower[i])
		}
	}
	a, d := analyzeLegacyBlocks(blocks, 5, .95, 5)
	if a.Status != "complete" || a.CompleteUnits != 5 || d.Status != "complete" {
		t.Fatalf("derived complete study: %+v %+v", a, d)
	}
	for i, unit := range a.Units {
		studyAssertNear(t, "unit center", unit.CenterEffectPct, float64(i)-2, 1e-12)
		studyAssertNear(t, "AB", unit.ABEffectPct, float64(i)+8, 1e-12)
		studyAssertNear(t, "BA", unit.BAEffectPct, float64(i)-12, 1e-12)
	}
	after, _ := json.Marshal([]benchmarkrun.Series{baseline, candidate})
	if string(before) != string(after) {
		t.Fatal("block reconstruction mutated retained series")
	}
	*blocks[0].BaselineValue = 200
	if *baseline.Trials[0].PrimaryValue != 100 {
		t.Fatal("derived metric aliases a series pointer")
	}
}

func TestStudyDeriveBlocksMissingFailedAndExtraTrialsCloseInference(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*[]Unit, *benchmarkrun.Series, *benchmarkrun.Series)
	}{
		{"first baseline missing", func(_ *[]Unit, b, c *benchmarkrun.Series) { b.Trials[0].PrimaryValue = nil }},
		{"first candidate failed", func(_ *[]Unit, b, c *benchmarkrun.Series) { c.Trials[0].Status = "failed" }},
		{"candidate unexecuted tail", func(_ *[]Unit, b, c *benchmarkrun.Series) { c.Trials = c.Trials[:1] }},
		{"both unexecuted", func(_ *[]Unit, b, c *benchmarkrun.Series) { b.Trials = nil; c.Trials = nil }},
		{"wrong trial number", func(_ *[]Unit, b, c *benchmarkrun.Series) { b.Trials[0].Trial = 2 }},
		{"same run across arms", func(_ *[]Unit, b, c *benchmarkrun.Series) { c.Trials[0].RunID = b.Trials[0].RunID }},
		{"same run within arm", func(_ *[]Unit, b, c *benchmarkrun.Series) { b.Trials[1].RunID = b.Trials[0].RunID }},
		{"empty run", func(_ *[]Unit, b, c *benchmarkrun.Series) { b.Trials[0].RunID = "" }},
		{"extra baseline trial", func(_ *[]Unit, b, c *benchmarkrun.Series) { b.Trials = append(b.Trials, b.Trials[0]) }},
		{"extra candidate trial", func(_ *[]Unit, b, c *benchmarkrun.Series) { c.Trials = append(c.Trials, c.Trials[0]) }},
		{"nonfinite metric", func(_ *[]Unit, b, c *benchmarkrun.Series) { c.Trials[0].PrimaryValue = studyTestFloat(math.Inf(1)) }},
		{"zero baseline", func(_ *[]Unit, b, c *benchmarkrun.Series) { b.Trials[0].PrimaryValue = studyTestFloat(0) }},
		{"effect overflow", func(_ *[]Unit, b, c *benchmarkrun.Series) {
			b.Trials[0].PrimaryValue = studyTestFloat(math.SmallestNonzeroFloat64)
			c.Trials[0].PrimaryValue = studyTestFloat(math.MaxFloat64)
		}},
		{"unknown order", func(s *[]Unit, b, c *benchmarkrun.Series) { (*s)[0].Orders[0] = "AA" }},
		{"wrong unit", func(s *[]Unit, b, c *benchmarkrun.Series) { (*s)[0].Index = 2 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, b, c := studyTestSeries()
			test.mutate(&s, &b, &c)
			blocks := DeriveBlocks(s, "higher", b, c)
			a, _ := analyzeLegacyBlocks(blocks, 5, .95, 5)
			if len(blocks) != 10 || a.Status != "invalid" || a.Estimate != nil || a.Decision != "inconclusive" {
				t.Fatalf("failed study issued inference or lost planned tail: %+v %+v", blocks, a)
			}
			if test.name == "first candidate failed" && blocks[0].CandidateValue != nil {
				t.Fatal("failed trial metric entered observations")
			}
		})
	}
	s, b, c := studyTestSeries()
	a, _ := analyzeLegacyBlocks(DeriveBlocks(s, "unknown", b, c), 5, .95, 5)
	if a.Estimate != nil {
		t.Fatal("unsupported direction produced inference")
	}
}

func TestStudyAnalysisEmptyAndExtremeDiagnosticsFailClosed(t *testing.T) {
	a, d := analyzeLegacyBlocks(nil, 5, .95, 5)
	if a.Estimate != nil || d.Status != "partial" || d.TimeTrendPctPerBlock != nil || d.OrderEffectPct != nil || d.UnitTrendPctPerUnit != nil {
		t.Fatalf("empty data invented estimates: %+v %+v", a, d)
	}
	blocks := studyTestBlocks([]float64{-2, -1, 0, 1, 2}, 0, false)
	for i := range blocks {
		blocks[i].BaselineValue = studyTestFloat(math.MaxFloat64)
		blocks[i].CandidateValue = studyTestFloat(math.MaxFloat64)
	}
	_, d = analyzeLegacyBlocks(blocks, 5, .95, 5)
	if d.TimeTrendPctPerBlock == nil || *d.TimeTrendPctPerBlock != 0 {
		t.Fatalf("finite raw metric overflow: %+v", d)
	}
	for i := range blocks {
		blocks[i].EffectPct = studyTestFloat(math.MaxFloat64)
		if i >= 2 {
			blocks[i].EffectPct = studyTestFloat(-math.MaxFloat64)
		}
	}
	a, _ = analyzeLegacyBlocks(blocks, 5, .95, 5)
	if a.Estimate != nil || a.Status != "invalid" {
		t.Fatalf("unrepresentable study SD passed: %+v", a)
	}
}

func studyTestSeries() ([]Unit, benchmarkrun.Series, benchmarkrun.Series) {
	schedule := make([]Unit, 5)
	baseline := benchmarkrun.Series{RunID: "baseline"}
	candidate := benchmarkrun.Series{RunID: "candidate"}
	for i := range schedule {
		orders := [2]string{"BA", "AB"}
		if i%2 != 0 {
			orders = [2]string{"AB", "BA"}
		}
		schedule[i] = Unit{Index: i + 1, Orders: orders}
		for _, order := range orders {
			trial := len(baseline.Trials) + 1
			effect := float64(i) - 2 + 10
			if order == "BA" {
				effect = float64(i) - 2 - 10
			}
			baseline.Trials = append(baseline.Trials, benchmarkrun.Trial{Trial: trial, RunID: fmt.Sprintf("baseline-%d", trial), Status: "passed", PrimaryValue: studyTestFloat(100), PhaseTimeline: &benchmarkphase.Timeline{Digest: "sha256:" + strings.Repeat("a", 64)}})
			candidate.Trials = append(candidate.Trials, benchmarkrun.Trial{Trial: trial, RunID: fmt.Sprintf("candidate-%d", trial), Status: "passed", PrimaryValue: studyTestFloat(100 + effect), PhaseTimeline: &benchmarkphase.Timeline{Digest: "sha256:" + strings.Repeat("a", 64)}})
		}
	}
	return schedule, baseline, candidate
}

func studyTestBlocks(centers []float64, offset float64, reversed bool) []Block {
	blocks := make([]Block, 0, 2*len(centers))
	for i, center := range centers {
		orders := [2]string{"AB", "BA"}
		if reversed {
			orders = [2]string{"BA", "AB"}
		}
		for _, order := range orders {
			effect := center + offset
			if order == "BA" {
				effect = center - offset
			}
			blocks = append(blocks, Block{Number: len(blocks) + 1, Unit: i + 1, PlannedOrder: order, Executions: []BlockExecution{}, Status: "passed", Reasons: []string{}, BaselineValue: studyTestFloat(100), CandidateValue: studyTestFloat(100 + effect), EffectPct: studyTestFloat(effect)})
		}
	}
	return blocks
}
func studyTestFloat(value float64) *float64 { return &value }
func studyAssertNear(t *testing.T, name string, got, want, tolerance float64) {
	t.Helper()
	if math.IsNaN(got) || math.IsInf(got, 0) || math.Abs(got-want) > tolerance {
		t.Fatalf("%s got %.17g want %.17g tolerance %g", name, got, want, tolerance)
	}
}

// The fixture contains just the raw values, orders and analysis from the
// synthetic study produced at 165b9ed. It is not a self-verifying bundle.
func TestLegacyStudyV1AnalysisBytes(t *testing.T) {
	data, err := os.ReadFile("testdata/legacy-study-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Blocks   []Block         `json:"blocks"`
		Analysis json.RawMessage `json:"analysis"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for i := range fixture.Blocks {
		b := &fixture.Blocks[i]
		pct, err := studyNormalizedEffect(*b.BaselineValue, *b.CandidateValue, "higher")
		if err != nil {
			t.Fatal(err)
		}
		b.Status, b.EffectPct = "passed", &pct
	}
	a, _ := analyzeLegacyBlocks(fixture.Blocks, 5, .95, 5)
	got, err := json.MarshalIndent(a, "  ", "  ")
	if err != nil || string(got) != string(fixture.Analysis) {
		t.Fatalf("v1 analysis changed: %v\n%s", err, got)
	}
}
