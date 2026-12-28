package benchmarkstudy

import (
	"fmt"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
)

// LogEstimate keeps standard errors and the t interval on their fitted
// scale. MeanEffectPct is the transformed log mean, not a mean of percentages.
type LogEstimate struct {
	Model         benchmarkdesign.LogMeanAnalysis `json:"model"`
	MeanEffectPct float64                         `json:"mean_effect_pct"`
	CILowPct      float64                         `json:"ci_low_pct"`
	CIHighPct     float64                         `json:"ci_high_pct"`
}

func logUnit(ab, ba Block, direction string) (benchmarkdesign.LogNoiseUnit, float64, error) {
	u := benchmarkdesign.LogNoiseUnit{Unit: ab.Unit, ABArmA: *ab.BaselineValue, ABArmB: *ab.CandidateValue, BAArmA: *ba.BaselineValue, BAArmB: *ba.CandidateValue}
	for _, b := range []Block{ab, ba} {
		effect, err := studyNormalizedEffect(*b.BaselineValue, *b.CandidateValue, direction)
		if err != nil || effect != *b.EffectPct {
			return u, 0, fmt.Errorf("block effect differs from primary values and direction")
		}
	}
	z, err := benchmarkeffect.LogCenter(u.ABArmA, u.ABArmB, u.BAArmA, u.BAArmB)
	if err != nil {
		return u, 0, err
	}
	u.CenterLogPoints, err = benchmarkeffect.DirectedPoints(z, direction)
	if err != nil {
		return u, 0, err
	}
	pct, err := benchmarkeffect.Percent(z, direction)
	return u, pct, err
}

func estimateLogEffect(units []benchmarkdesign.LogNoiseUnit, direction string, confidence float64) (*LogEstimate, error) {
	model, err := benchmarkdesign.AnalyzeLogUnitCenters(units, direction, confidence)
	if err != nil {
		return nil, err
	}
	// Undo direction before using the shared B/A transformation. The two
	// reversals for lower-is-better preserve ordered, signed endpoints.
	mean, low, high := model.MeanLogPoints/100, model.CILowLogPoints/100, model.CIHighLogPoints/100
	if direction == "lower" {
		mean, low, high = -mean, -high, -low
	}
	pct, err := benchmarkeffect.Percent(mean, direction)
	if err != nil {
		return nil, err
	}
	lo, hi, err := benchmarkeffect.Interval(low, high, direction)
	if err != nil {
		return nil, err
	}
	return &LogEstimate{Model: model, MeanEffectPct: pct, CILowPct: lo, CIHighPct: hi}, nil
}
