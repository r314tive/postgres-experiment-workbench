package benchmarkdesign

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkeffect"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	NoiseProfileSchemaVersionV2 = "pgworkbench.benchmark-noise-profile/v2"
	NoiseEstimatorVersionV2     = "counterbalanced-log-ratio-unit-noise/v2"
	DesignSchemaVersionV3       = "pgworkbench.benchmark-design/v3"
	DesignVersionV3             = "3.0.0"
	SampleSizeMethodV3          = "noncentral-t-log-ratio-unit-mean-enumeration/v3"
	PlanningAssumptionV3        = "independent-identically-distributed-normal-log-ratio-unit-centers-common-calibration-study-variance"
	AnalysisMethodV3            = "student-t-interval-of-directed-log-ratio-unit-mean/v3"
	UnitCenterMethodV3          = "mean-of-ab-and-ba-log-ratios"
	EstimandV3                  = "population-mean-of-directed-log-ratio-unit-centers"
	RegressionCriterionV3       = "upper-two-sided-log-ci-below-negative-log-regression-threshold"
	sigmaMethodV3               = "log-point-sample-sd-one-sided-normal-chi-square-upper-bound/v3"
)

// Keep raw roles, not first/second execution positions or rounded A/A effects.
// The signed center is in 100 * log-ratio units; positive means improvement.
type LogNoiseUnit struct {
	Unit            int     `json:"unit"`
	ABArmA          float64 `json:"ab_arm_a"`
	ABArmB          float64 `json:"ab_arm_b"`
	BAArmA          float64 `json:"ba_arm_a"`
	BAArmB          float64 `json:"ba_arm_b"`
	CenterLogPoints float64 `json:"center_log_points"`
}

type LogNoiseEstimate struct {
	UnitDefinition        string  `json:"unit_definition"`
	CenterMethod          string  `json:"center_method"`
	UnitsN                int     `json:"units_n"`
	MeanLogPoints         float64 `json:"mean_log_points"`
	SampleStddevLogPoints float64 `json:"sample_stddev_log_points"`
}

// LogMeanAnalysis is the Student-t interval on directed log points. No
// percent transform is applied until after both endpoints are calculated.
type LogMeanAnalysis struct {
	UnitsN                int     `json:"units_n"`
	MeanLogPoints         float64 `json:"mean_log_points"`
	SampleStddevLogPoints float64 `json:"sample_stddev_log_points"`
	SELogPoints           float64 `json:"se_log_points"`
	CriticalT             float64 `json:"critical_t"`
	CILowLogPoints        float64 `json:"ci_low_log_points"`
	CIHighLogPoints       float64 `json:"ci_high_log_points"`
}

func AnalyzeLogUnitCenters(units []LogNoiseUnit, direction string, confidence float64) (LogMeanAnalysis, error) {
	critical, err := studentTCritical(confidence, len(units))
	if err != nil {
		return LogMeanAnalysis{}, err
	}
	estimate, err := deriveLogEstimate(units, direction)
	if err != nil {
		return LogMeanAnalysis{}, err
	}
	mean, sd := estimate.MeanLogPoints, estimate.SampleStddevLogPoints
	se := sd / math.Sqrt(float64(len(units)))
	margin := critical * se
	low, high := mean-margin, mean+margin
	if sd <= 0 ||
		!finite(se) || se <= 0 || !finite(low) || !finite(high) || low >= high {
		return LogMeanAnalysis{}, fmt.Errorf("log unit mean analysis requires a representable positive observed standard deviation and interval")
	}
	return LogMeanAnalysis{UnitsN: len(units), MeanLogPoints: mean, SampleStddevLogPoints: sd,
		SELogPoints: se, CriticalT: critical, CILowLogPoints: low, CIHighLogPoints: high}, nil
}

type noiseProfileV1 NoiseProfile
type noiseProfileV2 struct {
	SchemaVersion    string           `json:"schema_version"`
	ArtifactType     string           `json:"artifact_type"`
	EstimatorVersion string           `json:"estimator_version"`
	ProfileID        string           `json:"profile_id"`
	Calibration      CalibrationRef   `json:"calibration"`
	Population       Population       `json:"population"`
	Units            []LogNoiseUnit   `json:"units"`
	Estimate         LogNoiseEstimate `json:"estimate"`
	AADiagnostics    AADiagnostics    `json:"aa_diagnostics"`
	Conclusion       string           `json:"conclusion"`
	Digest           string           `json:"digest"`
}

func (p NoiseProfile) MarshalJSON() ([]byte, error) {
	if p.SchemaVersion == NoiseProfileSchemaVersionV2 {
		if p.Units != nil || p.Estimate != (NoiseEstimate{}) {
			return nil, fmt.Errorf("percent units cannot enter a log noise profile")
		}
		return json.Marshal(noiseProfileV2{p.SchemaVersion, p.ArtifactType, p.EstimatorVersion, p.ProfileID, p.Calibration, p.Population, p.LogUnits, p.LogEstimate, p.AADiagnostics, p.Conclusion, p.Digest})
	}
	if p.LogUnits != nil || p.LogEstimate != (LogNoiseEstimate{}) {
		return nil, fmt.Errorf("log units cannot enter a percent noise profile")
	}
	return json.Marshal(noiseProfileV1(p))
}

func (p *NoiseProfile) UnmarshalJSON(data []byte) error {
	var header struct {
		SchemaVersion string `json:"schema_version"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	switch header.SchemaVersion {
	case NoiseProfileSchemaVersionV2:
		var wire noiseProfileV2
		if err := strictjson.ParseRequired(data, &wire); err != nil {
			return err
		}
		*p = NoiseProfile{SchemaVersion: wire.SchemaVersion, ArtifactType: wire.ArtifactType, EstimatorVersion: wire.EstimatorVersion, ProfileID: wire.ProfileID, Calibration: wire.Calibration, Population: wire.Population, LogUnits: wire.Units, LogEstimate: wire.Estimate, AADiagnostics: wire.AADiagnostics, Conclusion: wire.Conclusion, Digest: wire.Digest}
	case NoiseProfileSchemaVersion:
		var wire noiseProfileV1
		if err := strictjson.ParseRequired(data, &wire); err != nil {
			return err
		}
		*p = NoiseProfile(wire)
	default:
		return fmt.Errorf("unsupported noise profile schema version %q", header.SchemaVersion)
	}
	return nil
}

func (u LogNoiseUnit) center(direction string) (float64, error) {
	z, err := benchmarkeffect.LogCenter(u.ABArmA, u.ABArmB, u.BAArmA, u.BAArmB)
	if err != nil {
		return 0, err
	}
	return benchmarkeffect.DirectedPoints(z, direction)
}

func deriveLogUnits(blocks []benchmarkaa.Block, direction string) ([]LogNoiseUnit, error) {
	if len(blocks) < 2*MinimumUnits || len(blocks) > 2*MaximumUnits || len(blocks)%2 != 0 {
		return nil, fmt.Errorf("A/A calibration blocks do not form complete AB/BA units")
	}
	units := make([]LogNoiseUnit, len(blocks)/2)
	for i := range units {
		ab, ba := blocks[2*i], blocks[2*i+1]
		if ab.PlannedOrder == "BA" {
			ab, ba = ba, ab
		}
		if ab.PlannedOrder != "AB" || ba.PlannedOrder != "BA" || ab.Unit != i+1 || ba.Unit != i+1 ||
			ab.Status != "complete" || ba.Status != "complete" || ab.ArmAValue == nil || ab.ArmBValue == nil || ba.ArmAValue == nil || ba.ArmBValue == nil {
			return nil, fmt.Errorf("A/A unit %d requires complete AB/BA raw observations", i+1)
		}
		u := LogNoiseUnit{Unit: i + 1, ABArmA: *ab.ArmAValue, ABArmB: *ab.ArmBValue, BAArmA: *ba.ArmAValue, BAArmB: *ba.ArmBValue}
		center, err := u.center(direction)
		if err != nil {
			return nil, fmt.Errorf("A/A unit %d: %w", i+1, err)
		}
		u.CenterLogPoints = center
		units[i] = u
	}
	return units, nil
}

func deriveLogEstimate(units []LogNoiseUnit, direction string) (LogNoiseEstimate, error) {
	if len(units) < MinimumUnits || len(units) > MaximumUnits {
		return LogNoiseEstimate{}, fmt.Errorf("log noise profile requires 5 to 50 complete units")
	}
	var mean, m2 float64
	for i, unit := range units {
		center, err := unit.center(direction)
		if err != nil || unit.Unit != i+1 || unit.CenterLogPoints != center || !finite(center) {
			return LogNoiseEstimate{}, fmt.Errorf("invalid log noise unit %d", i+1)
		}
		delta := center - mean
		mean += delta / float64(i+1)
		m2 += delta * (center - mean)
	}
	sd := math.Sqrt(m2 / float64(len(units)-1))
	if !finite(mean) || !finite(sd) {
		return LogNoiseEstimate{}, fmt.Errorf("log noise estimate is not finite")
	}
	// A fixed geometric effect can still produce a few ulps of spread when
	// opposing position multipliers cancel. Use one resolution rule: calibration
	// needs a declared positive floor; observed study variance cannot be imputed.
	if sd <= logResolution(mean) {
		sd = 0
	}
	return LogNoiseEstimate{UnitDefinition: UnitDefinition, CenterMethod: UnitCenterMethodV3, UnitsN: len(units), MeanLogPoints: mean, SampleStddevLogPoints: sd}, nil
}

func logResolution(mean float64) float64 {
	const machineEpsilon = 0x1p-52
	return 16 * machineEpsilon * math.Max(100, math.Abs(mean))
}

// SigmaPlanV3 records the conversion of the declared percentages to the
// common analysis scale. The percent separation in EffectPlan is descriptive;
// only BoundarySeparationLogPoints enters the noncentral-t power calculation.
type SigmaPlanV3 struct {
	Method                                string  `json:"method"`
	CalibrationUnits                      int     `json:"calibration_units"`
	DegreesOfFreedom                      int     `json:"degrees_of_freedom"`
	SampleStddevLogPoints                 float64 `json:"sample_stddev_log_points"`
	UpperBoundCoverage                    float64 `json:"upper_bound_coverage"`
	ChiSquareLowerQuantile                float64 `json:"chi_square_lower_quantile"`
	UpperBoundLogPoints                   float64 `json:"upper_bound_log_points"`
	MinimumNoiseScalePct                  float64 `json:"minimum_noise_scale_pct"`
	MinimumNoiseScaleLogPoints            float64 `json:"minimum_noise_scale_log_points"`
	PlanningSigmaLogPoints                float64 `json:"planning_sigma_log_points"`
	MinimumDetectableRegressionLogPoints  float64 `json:"minimum_detectable_regression_log_points"`
	PracticalRegressionThresholdLogPoints float64 `json:"practical_regression_threshold_log_points"`
	BoundarySeparationLogPoints           float64 `json:"boundary_separation_log_points"`
}

type percentSigmaPlan SigmaPlanV2

func (s SigmaPlanV2) MarshalJSON() ([]byte, error) {
	if s.Log == nil {
		return json.Marshal(percentSigmaPlan(s))
	}
	if s != (SigmaPlanV2{Log: s.Log}) {
		return nil, fmt.Errorf("mixed log and percent noise scales")
	}
	return json.Marshal(s.Log)
}

func (s *SigmaPlanV2) UnmarshalJSON(data []byte) error {
	var header struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.Method == sigmaMethodV3 {
		var plan SigmaPlanV3
		if err := strictjson.ParseRequired(data, &plan); err != nil {
			return err
		}
		*s = SigmaPlanV2{Log: &plan}
	} else {
		var plan percentSigmaPlan
		if err := strictjson.ParseRequired(data, &plan); err != nil {
			return err
		}
		*s = SigmaPlanV2(plan)
	}
	return nil
}

func (d DesignV2) options() Options {
	floor := d.SampleSize.Noise.MinimumNoiseScalePct
	if log := d.SampleSize.Noise.Log; log != nil {
		floor = log.MinimumNoiseScalePct
	}
	return Options{DesignID: d.DesignID, MinimumDetectableEffectPct: d.Effect.MinimumDetectableEffectPct,
		PracticalRegressionThresholdPct: d.Effect.PracticalRegressionThresholdPct,
		ConfidenceLevel:                 d.SampleSize.ConfidenceLevel, PowerTarget: d.SampleSize.PowerTarget,
		RandomizationSeed: d.Randomization.Seed, MinimumNoiseScalePct: floor,
		AssumeIndependentNormalCenters: d.SampleSize.AssumptionsAcknowledged}
}

func logPlan(sd float64, m int, quantile, upper float64, o Options, direction string) (*SigmaPlanV3, error) {
	convert := func(pct float64, field string) (float64, error) {
		points, err := benchmarkeffect.RegressionPoints(pct, direction)
		if err != nil {
			return 0, fmt.Errorf("%s: %w", field, err)
		}
		if !finite(points) || (pct > 0 && points <= 0) {
			return 0, fmt.Errorf("%s is not representable in log points", field)
		}
		return points, nil
	}
	mde, err := convert(o.MinimumDetectableEffectPct, "minimum detectable regression")
	if err != nil {
		return nil, err
	}
	threshold, err := convert(o.PracticalRegressionThresholdPct, "practical regression threshold")
	if err != nil {
		return nil, err
	}
	floor, err := convert(o.MinimumNoiseScalePct, "minimum noise scale")
	if err != nil {
		return nil, err
	}
	sigma := math.Max(upper, floor)
	if sigma > 0 && sigma <= logResolution(mde) {
		return nil, fmt.Errorf("planning noise does not exceed the study resolution at the target effect")
	}
	return &SigmaPlanV3{
		Method: sigmaMethodV3, CalibrationUnits: m, DegreesOfFreedom: m - 1,
		SampleStddevLogPoints: sd, UpperBoundCoverage: SigmaBoundCoverageV2,
		ChiSquareLowerQuantile: quantile, UpperBoundLogPoints: upper,
		MinimumNoiseScalePct: o.MinimumNoiseScalePct, MinimumNoiseScaleLogPoints: floor,
		PlanningSigmaLogPoints: sigma, MinimumDetectableRegressionLogPoints: mde,
		PracticalRegressionThresholdLogPoints: threshold, BoundarySeparationLogPoints: mde - threshold,
	}, nil
}
