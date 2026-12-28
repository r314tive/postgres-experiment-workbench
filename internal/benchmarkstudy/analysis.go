package benchmarkstudy

import (
	"fmt"
	"math"
	"sort"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
)

const (
	legacyAnalysisScope     = "conditional-on-design-v2-model"
	AnalysisScope           = "conditional-on-design-v3-model"
	StudyDiagnosticsVersion = "1.0.0"
	StudyDiagnosticsScope   = "descriptive-not-model-validation"
	StudyOrderEffectMethod  = "median-ab-minus-median-ba-block-effect"
	StudyTimeTrendMethod    = "least-squares-slope-of-block-center-relative-to-median-center"
	StudyUnitTrendMethod    = "least-squares-slope-of-unit-center-effect"
)

type BlockExecution struct {
	Position    int    `json:"position"`
	Role        string `json:"role"`
	SeriesRunID string `json:"series_run_id"`
	Trial       int    `json:"trial"`
	TrialRunID  string `json:"trial_run_id"`
	Status      string `json:"status"`
	PhaseDigest string `json:"phase_digest,omitempty"`
}

type Block struct {
	Number         int              `json:"number"`
	Unit           int              `json:"unit"`
	PlannedOrder   string           `json:"planned_order"`
	Executions     []BlockExecution `json:"executions"`
	Status         string           `json:"status"`
	Reasons        []string         `json:"reasons"`
	BaselineValue  *float64         `json:"baseline_value,omitempty"`
	CandidateValue *float64         `json:"candidate_value,omitempty"`
	EffectPct      *float64         `json:"effect_pct,omitempty"`
}

// Analysis is conditional on the frozen protocol model, not evidence that its
// assumptions hold. The caller must separately gate host, source, settings and
// chronology evidence before promoting the statistical decision to a result.
type Analysis struct {
	Method                          string                            `json:"method"`
	Scope                           string                            `json:"scope"`
	Status                          string                            `json:"status"`
	Decision                        string                            `json:"decision"`
	ConfidenceLevel                 float64                           `json:"confidence_level"`
	PracticalRegressionThresholdPct float64                           `json:"practical_regression_threshold_pct"`
	ExpectedUnits                   int                               `json:"expected_units"`
	CompleteUnits                   int                               `json:"complete_units"`
	Units                           []benchmarkdesign.NoiseUnit       `json:"units"`
	Estimate                        *benchmarkdesign.UnitMeanAnalysis `json:"estimate,omitempty"`
	LogEstimate                     *LogEstimate                      `json:"log_estimate,omitempty"`
	Reasons                         []string                          `json:"reasons"`
}

// Missing denotes an unavailable eligible observation, including a failed
// trial whose incidental metric must not enter the statistical population.
type MissingnessDiagnostics struct {
	PlannedBlocks          int     `json:"planned_blocks"`
	CompleteBlocks         int     `json:"complete_blocks"`
	BaselineMissingBlocks  int     `json:"baseline_missing_blocks"`
	CandidateMissingBlocks int     `json:"candidate_missing_blocks"`
	FirstMissingBlocks     int     `json:"first_missing_blocks"`
	SecondMissingBlocks    int     `json:"second_missing_blocks"`
	BothMissingBlocks      int     `json:"both_missing_blocks"`
	ABIncompleteBlocks     int     `json:"ab_incomplete_blocks"`
	BAIncompleteBlocks     int     `json:"ba_incomplete_blocks"`
	BaselineMissingRate    float64 `json:"baseline_missing_rate"`
	CandidateMissingRate   float64 `json:"candidate_missing_rate"`
	FirstMissingRate       float64 `json:"first_missing_rate"`
	SecondMissingRate      float64 `json:"second_missing_rate"`
	RoleAsymmetryRate      float64 `json:"role_asymmetry_rate"`
	PositionAsymmetryRate  float64 `json:"position_asymmetry_rate"`
}

type Diagnostics struct {
	Version              string                 `json:"version"`
	Scope                string                 `json:"scope"`
	Status               string                 `json:"status"`
	OrderEffectMethod    string                 `json:"order_effect_method"`
	OrderEffectPct       *float64               `json:"order_effect_pct,omitempty"`
	TimeTrendMethod      string                 `json:"time_trend_method"`
	TimeTrendPctPerBlock *float64               `json:"time_trend_pct_per_block,omitempty"`
	UnitTrendMethod      string                 `json:"unit_trend_method"`
	UnitTrendPctPerUnit  *float64               `json:"unit_trend_pct_per_unit,omitempty"`
	Missingness          MissingnessDiagnostics `json:"missingness"`
	Reasons              []string               `json:"reasons"`
}

// DeriveBlocks reconstructs all planned blocks, including unexecuted tails.
// Series trial i belongs to block i regardless of the arm's first/second
// position. Source and chronological verification remain separate gates.
func DeriveBlocks(schedule []Unit, direction string, baseline, candidate benchmarkrun.Series) []Block {
	blocks := make([]Block, 0, 2*len(schedule))
	series := map[string]benchmarkrun.Series{"baseline": baseline, "candidate": candidate}
	seenRuns := make(map[string]bool)
	for _, unit := range schedule {
		for _, order := range unit.Orders {
			index := len(blocks)
			block := Block{Number: index + 1, Unit: unit.Index, PlannedOrder: order, Executions: []BlockExecution{}, Status: "invalid", Reasons: []string{}}
			roles := [2]string{"baseline", "candidate"}
			if order == "BA" {
				roles[0], roles[1] = roles[1], roles[0]
			}
			if order != "AB" && order != "BA" {
				block.Reasons = append(block.Reasons, "unsupported declared block order")
			}
			for position, role := range roles {
				arm := series[role]
				if index >= len(arm.Trials) {
					block.Reasons = append(block.Reasons, role+" trial was not executed")
					continue
				}
				trial := arm.Trials[index]
				execution := BlockExecution{Position: position + 1, Role: role, SeriesRunID: arm.RunID, Trial: trial.Trial, TrialRunID: trial.RunID, Status: trial.Status}
				if trial.PhaseTimeline != nil {
					execution.PhaseDigest = trial.PhaseTimeline.Digest
				}
				block.Executions = append(block.Executions, execution)
				if trial.Trial != index+1 {
					block.Reasons = append(block.Reasons, role+" trial number differs from scheduled block")
				}
				if trial.RunID == "" || seenRuns[trial.RunID] {
					block.Reasons = append(block.Reasons, role+" trial run identity is empty or reused")
				}
				seenRuns[trial.RunID] = true
				if trial.Status != "passed" {
					block.Reasons = append(block.Reasons, fmt.Sprintf("%s trial status is %s", role, trial.Status))
					continue
				}
				if !studyUsableValue(trial.PrimaryValue) {
					block.Reasons = append(block.Reasons, role+" primary value is unavailable, non-finite, or zero")
					continue
				}
				value := *trial.PrimaryValue
				if role == "baseline" {
					block.BaselineValue = &value
				} else {
					block.CandidateValue = &value
				}
			}
			if block.BaselineValue != nil && block.CandidateValue != nil {
				effect, err := studyNormalizedEffect(*block.BaselineValue, *block.CandidateValue, direction)
				if err != nil {
					block.Reasons = append(block.Reasons, err.Error())
				} else {
					block.EffectPct = &effect
				}
			}
			if len(block.Reasons) == 0 {
				block.Status = "passed"
			}
			block.Reasons = studyUniqueSorted(block.Reasons)
			blocks = append(blocks, block)
		}
	}
	// Extra observations cannot disappear when the caller supplies a fixed
	// schedule. Retain a structural failure on its first block for analysis.
	if len(blocks) > 0 {
		for _, role := range []string{"baseline", "candidate"} {
			if len(series[role].Trials) > len(blocks) {
				blocks[0].Status = "invalid"
				blocks[0].Reasons = studyUniqueSorted(append(blocks[0].Reasons, role+" series exceeds the fixed planned schedule"))
			}
		}
	}
	return blocks
}

// AnalyzeBlocks consumes independently reconstructed block effects. It never
// drops an incomplete unit and refits a smaller study. Diagnostics are purely
// descriptive: neither their magnitude nor their absence changes inference.
func AnalyzeBlocks(blocks []Block, expectedUnits int, confidence, threshold float64, direction string) (Analysis, Diagnostics) {
	return analyzeBlocks(blocks, expectedUnits, confidence, threshold, direction, false)
}

func analyzeLegacyBlocks(blocks []Block, expectedUnits int, confidence, threshold float64) (Analysis, Diagnostics) {
	return analyzeBlocks(blocks, expectedUnits, confidence, threshold, "", true)
}

func analyzeBlocks(blocks []Block, expectedUnits int, confidence, threshold float64, direction string, legacy bool) (Analysis, Diagnostics) {
	analysis := Analysis{Method: benchmarkdesign.AnalysisMethodV3, Scope: AnalysisScope, Status: "invalid", Decision: "inconclusive", ConfidenceLevel: confidence, PracticalRegressionThresholdPct: threshold, ExpectedUnits: expectedUnits, Units: []benchmarkdesign.NoiseUnit{}, Reasons: []string{}}
	var logUnits []benchmarkdesign.LogNoiseUnit
	boundary := threshold
	if legacy {
		analysis.Method, analysis.Scope = benchmarkdesign.AnalysisMethodV2, legacyAnalysisScope
	} else {
		var err error
		boundary, err = benchmarkeffect.RegressionPoints(threshold, direction)
		if err != nil {
			analysis.Reasons = append(analysis.Reasons, err.Error())
		}
	}
	if expectedUnits < benchmarkdesign.MinimumUnits || expectedUnits > benchmarkdesign.MaximumUnits {
		analysis.Reasons = append(analysis.Reasons, "study requires 5 to 50 fixed complete units")
	}
	if !studyFinite(confidence) || confidence < 0.8 || confidence > 0.99 {
		analysis.Reasons = append(analysis.Reasons, "study confidence must be finite and within [0.80,0.99]")
	}
	if !studyFinite(threshold) || threshold < 0 {
		analysis.Reasons = append(analysis.Reasons, "practical regression threshold must be finite and non-negative")
	}
	if expectedUnits < 0 || expectedUnits > benchmarkdesign.MaximumUnits || len(blocks) != 2*expectedUnits {
		analysis.Reasons = append(analysis.Reasons, "recorded blocks differ from the fixed planned population")
	}
	for index, block := range blocks {
		if block.Number != index+1 || block.Unit != index/2+1 {
			analysis.Reasons = append(analysis.Reasons, fmt.Sprintf("block %d has inconsistent block or unit position", index+1))
		}
		if !studyCompleteBlock(block) {
			analysis.Reasons = append(analysis.Reasons, fmt.Sprintf("block %d is not complete and valid", index+1))
		}
	}
	for index := 0; index+1 < len(blocks); index += 2 {
		pair := blocks[index : index+2]
		var ab, ba *Block
		valid := true
		for position, block := range pair {
			if block.Number != index+position+1 || block.Unit != index/2+1 || !studyCompleteBlock(block) {
				valid = false
				continue
			}
			switch block.PlannedOrder {
			case "AB":
				if ab != nil {
					valid = false
				}
				ab = &pair[position]
			case "BA":
				if ba != nil {
					valid = false
				}
				ba = &pair[position]
			default:
				valid = false
			}
		}
		if !valid || ab == nil || ba == nil {
			analysis.Reasons = append(analysis.Reasons, fmt.Sprintf("unit %d requires exactly one complete AB and BA block", index/2+1))
			continue
		}
		var center float64
		if legacy {
			center = studyMidpoint(*ab.EffectPct, *ba.EffectPct)
		} else {
			unit, pct, err := logUnit(*ab, *ba, direction)
			if err != nil {
				analysis.Reasons = append(analysis.Reasons, fmt.Sprintf("unit %d: %v", index/2+1, err))
				continue
			}
			logUnits = append(logUnits, unit)
			center = pct
		}
		if !studyFinite(center) {
			analysis.Reasons = append(analysis.Reasons, fmt.Sprintf("unit %d center is not finite", index/2+1))
			continue
		}
		analysis.Units = append(analysis.Units, benchmarkdesign.NoiseUnit{Unit: index/2 + 1, ABEffectPct: *ab.EffectPct, BAEffectPct: *ba.EffectPct, CenterEffectPct: center})
	}
	analysis.CompleteUnits = len(analysis.Units)
	if analysis.CompleteUnits != expectedUnits {
		analysis.Reasons = append(analysis.Reasons, "all fixed planned units must remain complete; no exclusion, replacement, or extension is permitted")
	}
	diagnostics := studyDeriveDiagnostics(blocks, analysis.Units)
	if len(analysis.Reasons) == 0 {
		var err error
		var upper float64
		if legacy {
			var estimate benchmarkdesign.UnitMeanAnalysis
			estimate, err = benchmarkdesign.AnalyzeUnitCenters(analysis.Units, confidence)
			if err == nil {
				analysis.Estimate = &estimate
				upper = estimate.CIHighPct
			}
		} else {
			analysis.LogEstimate, err = estimateLogEffect(logUnits, direction, confidence)
			if err == nil {
				upper = benchmarkeffect.SnapBoundary(analysis.LogEstimate.Model.CIHighLogPoints, boundary)
			}
		}
		if err != nil {
			analysis.Reasons = append(analysis.Reasons, err.Error())
		} else {
			analysis.Status = "complete"
			analysis.Decision = "regression-not-established"
			if upper < -boundary {
				analysis.Decision = "regressed"
			}
		}
	}
	analysis.Reasons = studyUniqueSorted(analysis.Reasons)
	return analysis, diagnostics
}

func studyDeriveDiagnostics(blocks []Block, units []benchmarkdesign.NoiseUnit) Diagnostics {
	d := Diagnostics{Version: StudyDiagnosticsVersion, Scope: StudyDiagnosticsScope, Status: "partial", OrderEffectMethod: StudyOrderEffectMethod, TimeTrendMethod: StudyTimeTrendMethod, UnitTrendMethod: StudyUnitTrendMethod, Missingness: studyMissingness(blocks), Reasons: []string{}}
	var ab, ba, x, y []float64
	for _, block := range blocks {
		if !studyCompleteBlock(block) {
			continue
		}
		switch block.PlannedOrder {
		case "AB":
			ab = append(ab, *block.EffectPct)
		case "BA":
			ba = append(ba, *block.EffectPct)
		default:
			continue
		}
		x = append(x, float64(block.Number))
		y = append(y, studyMidpoint(*block.BaselineValue, *block.CandidateValue))
	}
	if len(ab) > 0 && len(ba) > 0 {
		contrast := studyMedian(ab) - studyMedian(ba)
		if studyFinite(contrast) {
			d.OrderEffectPct = &contrast
		}
	}
	if trend, ok := studyNormalizedTrend(x, y); ok {
		d.TimeTrendPctPerBlock = &trend
	}
	x, y = nil, nil
	for _, unit := range units {
		x = append(x, float64(unit.Unit))
		y = append(y, unit.CenterEffectPct)
	}
	if trend, ok := studySlope(x, y); ok {
		d.UnitTrendPctPerUnit = &trend
	}
	if d.OrderEffectPct == nil {
		d.Reasons = append(d.Reasons, "order contrast is unavailable")
	}
	if d.TimeTrendPctPerBlock == nil {
		d.Reasons = append(d.Reasons, "raw-performance time trend is unavailable")
	}
	if d.UnitTrendPctPerUnit == nil {
		d.Reasons = append(d.Reasons, "unit-center time trend is unavailable")
	}
	if len(blocks) > 0 && len(units)*2 == len(blocks) && len(d.Reasons) == 0 {
		d.Status = "complete"
	}
	d.Reasons = studyUniqueSorted(d.Reasons)
	return d
}

func studyMissingness(blocks []Block) MissingnessDiagnostics {
	m := MissingnessDiagnostics{PlannedBlocks: len(blocks)}
	for _, block := range blocks {
		left, right := !studyUsableValue(block.BaselineValue), !studyUsableValue(block.CandidateValue)
		if !left && !right {
			m.CompleteBlocks++
		}
		if left {
			m.BaselineMissingBlocks++
		}
		if right {
			m.CandidateMissingBlocks++
		}
		if left && right {
			m.BothMissingBlocks++
		}
		first, second := left, right
		if block.PlannedOrder == "BA" {
			first, second = second, first
		}
		if first {
			m.FirstMissingBlocks++
		}
		if second {
			m.SecondMissingBlocks++
		}
		if left || right {
			if block.PlannedOrder == "AB" {
				m.ABIncompleteBlocks++
			}
			if block.PlannedOrder == "BA" {
				m.BAIncompleteBlocks++
			}
		}
	}
	if len(blocks) > 0 {
		n := float64(len(blocks))
		m.BaselineMissingRate, m.CandidateMissingRate = float64(m.BaselineMissingBlocks)/n, float64(m.CandidateMissingBlocks)/n
		m.FirstMissingRate, m.SecondMissingRate = float64(m.FirstMissingBlocks)/n, float64(m.SecondMissingBlocks)/n
		m.RoleAsymmetryRate, m.PositionAsymmetryRate = m.BaselineMissingRate-m.CandidateMissingRate, m.FirstMissingRate-m.SecondMissingRate
	}
	return m
}

func studyCompleteBlock(block Block) bool {
	return block.Status == "passed" && len(block.Reasons) == 0 && studyUsableValue(block.BaselineValue) && studyUsableValue(block.CandidateValue) && block.EffectPct != nil && studyFinite(*block.EffectPct)
}
func studyUsableValue(value *float64) bool { return value != nil && studyFinite(*value) && *value != 0 }
func studyFinite(value float64) bool       { return !math.IsNaN(value) && !math.IsInf(value, 0) }
func studyNormalizedEffect(baseline, candidate float64, direction string) (float64, error) {
	if !studyFinite(baseline) || baseline == 0 || !studyFinite(candidate) || candidate == 0 {
		return 0, fmt.Errorf("block primary values must be finite and non-zero")
	}
	effect := 100 * (candidate/baseline - 1)
	switch direction {
	case "higher":
	case "lower":
		effect = 100 * (1 - candidate/baseline)
	default:
		return 0, fmt.Errorf("unsupported primary metric direction")
	}
	if !studyFinite(effect) {
		return 0, fmt.Errorf("block normalized effect is not finite")
	}
	return effect, nil
}
func studyMidpoint(left, right float64) float64 {
	if math.Signbit(left) == math.Signbit(right) {
		return left + (right-left)/2
	}
	return (left + right) / 2
}
func studyMedian(values []float64) float64 {
	values = append([]float64(nil), values...)
	sort.Float64s(values)
	n := len(values)
	if n%2 != 0 {
		return values[n/2]
	}
	return studyMidpoint(values[n/2-1], values[n/2])
}

// Scaling keeps finite raw metrics near the float limit usable. The output is
// a relative percent change per chronological block, not a significance test.
func studyNormalizedTrend(x, y []float64) (float64, bool) {
	var scale float64
	for _, value := range y {
		if !studyFinite(value) {
			return 0, false
		}
		scale = math.Max(scale, math.Abs(value))
	}
	if scale == 0 {
		return 0, false
	}
	scaled := make([]float64, len(y))
	for i, value := range y {
		scaled[i] = value / scale
	}
	center := studyMedian(scaled)
	if center == 0 {
		return 0, false
	}
	slope, ok := studySlope(x, scaled)
	trend := 100 * slope / center
	return trend, ok && studyFinite(trend)
}
func studySlope(x, y []float64) (float64, bool) {
	if len(x) != len(y) || len(x) < 2 {
		return 0, false
	}
	var xm, ym float64
	for i := range x {
		if !studyFinite(x[i]) || !studyFinite(y[i]) {
			return 0, false
		}
		xm += (x[i] - xm) / float64(i+1)
		ym += (y[i] - ym) / float64(i+1)
	}
	var numerator, denominator float64
	for i := range x {
		dx := x[i] - xm
		numerator += dx * (y[i] - ym)
		denominator += dx * dx
	}
	result := numerator / denominator
	return result, denominator > 0 && studyFinite(result)
}
func studyUniqueSorted(values []string) []string {
	out := append([]string{}, values...)
	sort.Strings(out)
	n := 0
	for _, value := range out {
		if n == 0 || value != out[n-1] {
			out[n] = value
			n++
		}
	}
	return out[:n]
}
