package benchmarkdesign

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

const sigmaMethodV2 = "sample-sd-one-sided-normal-chi-square-upper-bound/v2"

func validateStudyOptions(o Options) error {
	if !benchmarkrun.ValidRunID(o.DesignID) {
		return fmt.Errorf("invalid benchmark design id %q", o.DesignID)
	}
	if !o.AssumeIndependentNormalCenters {
		return fmt.Errorf("Student-t planning requires explicit acknowledgement of independent normal unit centers on the analysis scale with common calibration/study variance")
	}
	if o.BootstrapResamples != 0 || o.AnalysisSeed != 0 {
		return fmt.Errorf("Student-t analysis does not accept legacy bootstrap resamples or analysis seed")
	}
	if !finite(o.ConfidenceLevel) || o.ConfidenceLevel < .8 || o.ConfidenceLevel > .99 {
		return fmt.Errorf("confidence must be between 0.8 and 0.99 inclusive")
	}
	if !finite(o.PowerTarget) || o.PowerTarget < .5 || o.PowerTarget > .99 {
		return fmt.Errorf("power target must be between 0.5 and 0.99 inclusive")
	}
	if !finite(o.MinimumDetectableEffectPct) || !finite(o.PracticalRegressionThresholdPct) || o.PracticalRegressionThresholdPct < 0 || o.MinimumDetectableEffectPct <= o.PracticalRegressionThresholdPct {
		return fmt.Errorf("minimum detectable effect must be finite and greater than the non-negative practical regression threshold")
	}
	if !finite(o.MinimumNoiseScalePct) || o.MinimumNoiseScalePct < 0 {
		return fmt.Errorf("minimum noise scale must be finite and non-negative")
	}
	if o.RandomizationSeed > maxJSONSafeInteger {
		return fmt.Errorf("randomization seed must be a JSON-safe unsigned integer")
	}
	return nil
}

func deriveDesignV2(designID string, profile NoiseProfile, profileBytes []byte, options Options) (DesignV2, error) {
	options.DesignID = designID
	return deriveStudyDesign(DesignSchemaVersionV2, profile, profileBytes, options)
}

func deriveStudyDesign(schema string, profile NoiseProfile, profileBytes []byte, options Options) (DesignV2, error) {
	if err := validateStudyOptions(options); err != nil {
		return DesignV2{}, err
	}
	if err := validateNoiseProfile(profile); err != nil {
		return DesignV2{}, fmt.Errorf("invalid noise profile: %w", err)
	}
	version := DesignVersionV2
	sd, m := profile.Estimate.SampleStddevPct, profile.Estimate.UnitsN
	switch {
	case schema == DesignSchemaVersionV2 && profile.SchemaVersion == NoiseProfileSchemaVersion:
	case schema == DesignSchemaVersionV3 && profile.SchemaVersion == NoiseProfileSchemaVersionV2:
		version = DesignVersionV3
		sd, m = profile.LogEstimate.SampleStddevLogPoints, profile.LogEstimate.UnitsN
	default:
		return DesignV2{}, fmt.Errorf("design and noise profile scales do not match")
	}
	sample, err := deriveStudySampleSize(schema, profile.Population.Direction, sd, m, options)
	if err != nil {
		return DesignV2{}, err
	}
	d := DesignV2{
		SchemaVersion: schema, ArtifactType: DesignArtifactType, DesignVersion: version, DesignID: options.DesignID,
		NoiseProfile: FileRef{Path: "noise-profile.json", Digest: evidence.DigestBytes(profileBytes), Size: int64(len(profileBytes)), SemanticDigest: profile.Digest},
		Population:   clonePopulation(profile.Population),
		Effect:       EffectPlan{Scale: EffectScale, Target: EffectTarget, MinimumDetectableEffectPct: options.MinimumDetectableEffectPct, PracticalRegressionThresholdPct: options.PracticalRegressionThresholdPct, BoundarySeparationPct: options.MinimumDetectableEffectPct - options.PracticalRegressionThresholdPct},
		SampleSize:   sample, Randomization: RandomizationPlan{Algorithm: RandomizationAlgorithm, Seed: options.RandomizationSeed},
		Analysis: studyAnalysisPlan(schema, options.ConfidenceLevel), ExclusionPolicy: ExclusionPolicy, StoppingRule: StoppingRule, CalibrationUse: CalibrationUse,
		Conclusion: DesignConclusion,
	}
	d.Digest, err = designDigestV2(d)
	if err != nil {
		return DesignV2{}, err
	}
	return d, validateStudyDesign(d, schema)
}

func studyAnalysisPlan(schema string, confidence float64) AnalysisPlanV2 {
	if schema == DesignSchemaVersionV3 {
		return AnalysisPlanV2{Method: AnalysisMethodV3, UnitDefinition: UnitDefinition, CenterMethod: UnitCenterMethodV3, Estimand: EstimandV3, ConfidenceLevel: confidence, RegressionCriterion: RegressionCriterionV3}
	}
	return AnalysisPlanV2{Method: AnalysisMethodV2, UnitDefinition: UnitDefinition, CenterMethod: UnitCenterMethod, Estimand: EstimandV2, ConfidenceLevel: confidence, RegressionCriterion: RegressionCriterionV2}
}

func deriveSampleSizeV2(sd float64, m int, o Options) (SampleSizePlanV2, error) {
	return deriveStudySampleSize(DesignSchemaVersionV2, "", sd, m, o)
}

func deriveStudySampleSize(schema, direction string, sd float64, m int, o Options) (SampleSizePlanV2, error) {
	if err := validateStudyOptions(o); err != nil {
		return SampleSizePlanV2{}, err
	}
	quantile, upper, err := canonicalSigmaPlanValues(sd, m)
	if err != nil {
		return SampleSizePlanV2{}, err
	}
	var noise SigmaPlanV2
	var sigma, separation float64
	var method, assumption string
	switch schema {
	case DesignSchemaVersionV2:
		method, assumption = SampleSizeMethodV2, PlanningAssumptionV2
		sigma = math.Max(upper, o.MinimumNoiseScalePct)
		separation = o.MinimumDetectableEffectPct - o.PracticalRegressionThresholdPct
		noise = SigmaPlanV2{Method: sigmaMethodV2, CalibrationUnits: m, DegreesOfFreedom: m - 1, SampleStddevPct: sd, UpperBoundCoverage: SigmaBoundCoverageV2, ChiSquareLowerQuantile: quantile, UpperBoundPct: upper, MinimumNoiseScalePct: o.MinimumNoiseScalePct, PlanningSigmaPct: sigma}
	case DesignSchemaVersionV3:
		method, assumption = SampleSizeMethodV3, PlanningAssumptionV3
		noise.Log, err = logPlan(sd, m, quantile, upper, o, direction)
		if err != nil {
			return SampleSizePlanV2{}, err
		}
		sigma, separation = noise.Log.PlanningSigmaLogPoints, noise.Log.BoundarySeparationLogPoints
	default:
		return SampleSizePlanV2{}, fmt.Errorf("unsupported Student-t planning method")
	}
	if !finite(sigma) || sigma <= 0 {
		return SampleSizePlanV2{}, fmt.Errorf("calibration noise is zero; declare a positive minimum noise scale")
	}
	ratio := separation / sigma
	if !finite(ratio) || ratio <= 0 {
		return SampleSizePlanV2{}, fmt.Errorf("study target produces an unrepresentable standardized effect")
	}
	s := SampleSizePlanV2{
		Method: method, PlanningAssumption: assumption, AssumptionsAcknowledged: true,
		ConfidenceLevel: o.ConfidenceLevel, PowerTarget: o.PowerTarget, PowerScope: PowerScopeV2, NumericalPowerMargin: PowerNumericalMarginV2,
		Noise:        noise,
		MinimumUnits: MinimumUnits, MaximumUnits: MaximumUnits, Candidates: []PowerCandidateV2{},
	}
	for n := MinimumUnits; n <= MaximumUnits; n++ {
		critical, err := studentTCritical(o.ConfidenceLevel, n)
		if err != nil {
			return SampleSizePlanV2{}, err
		}
		power, err := studentTPower(o.ConfidenceLevel, separation, sigma, n)
		if err != nil {
			return SampleSizePlanV2{}, err
		}
		ncp := math.Sqrt(float64(n)) * ratio
		if !finite(ncp) {
			return SampleSizePlanV2{}, fmt.Errorf("study target produces an unrepresentable noncentrality")
		}
		// Quantize only diagnostic t/noncentrality, not the inputs used to
		// integrate power. Round the power down after the numerical margin.
		lower := math.Max(0, math.Floor((power-PowerNumericalMarginV2)*1e10)/1e10)
		s.Candidates = append(s.Candidates, PowerCandidateV2{Units: n, DegreesOfFreedom: n - 1, CriticalT: math.Round(critical*1e10) / 1e10, Noncentrality: canonicalFiniteV2(ncp), PlanningPower: lower})
		if lower >= o.PowerTarget {
			s.FixedUnits = n
			s.FixedBlocks = 2 * n
			s.RequiredValidUnits = n
			return s, nil
		}
	}
	return SampleSizePlanV2{}, fmt.Errorf("study target requires more than the supported maximum of %d counterbalance units", MaximumUnits)
}

func canonicalFiniteV2(v float64) float64 {
	// Avoid overflow in rounding large finite noncentralities. Large effects
	// remain valid; power integration still has to prove its accuracy.
	if v > 1e290 {
		return v
	}
	return math.Round(v*1e10) / 1e10
}

func validateDesignV2(d DesignV2) error {
	return validateStudyDesign(d, DesignSchemaVersionV2)
}

func validateStudyDesign(d DesignV2, schema string) error {
	noise := d.SampleSize.Noise
	sd, m := noise.SampleStddevPct, noise.CalibrationUnits
	switch {
	case schema == DesignSchemaVersionV2 && d.DesignVersion == DesignVersionV2 && noise.Log == nil:
	case schema == DesignSchemaVersionV3 && d.DesignVersion == DesignVersionV3 && noise.Log != nil:
		sd, m = noise.Log.SampleStddevLogPoints, noise.Log.CalibrationUnits
	default:
		return fmt.Errorf("unsupported benchmark-design method or noise scale")
	}
	if d.SchemaVersion != schema || d.ArtifactType != DesignArtifactType || d.Conclusion != DesignConclusion {
		return fmt.Errorf("unsupported benchmark-design identity")
	}
	if !benchmarkrun.ValidRunID(d.DesignID) || d.NoiseProfile.Path != "noise-profile.json" || d.NoiseProfile.Size <= 0 || d.NoiseProfile.Size > maxJSONBytes || !evidence.IsDigest(d.NoiseProfile.Digest) || !evidence.IsDigest(d.NoiseProfile.SemanticDigest) {
		return fmt.Errorf("invalid benchmark-design identity or noise-profile reference")
	}
	if err := validatePopulation(d.Population); err != nil {
		return err
	}
	if d.Effect.Scale != EffectScale || d.Effect.Target != EffectTarget || d.Effect.BoundarySeparationPct != d.Effect.MinimumDetectableEffectPct-d.Effect.PracticalRegressionThresholdPct {
		return fmt.Errorf("invalid benchmark-design effect contract")
	}
	expected, err := deriveStudySampleSize(schema, d.Population.Direction, sd, m, d.options())
	if err != nil {
		return fmt.Errorf("invalid sample-size inputs: %w", err)
	}
	if !reflect.DeepEqual(expected, d.SampleSize) {
		return fmt.Errorf("sample-size plan does not match independent enumeration")
	}
	if d.Randomization.Algorithm != RandomizationAlgorithm || d.Analysis != studyAnalysisPlan(schema, d.SampleSize.ConfidenceLevel) || d.ExclusionPolicy != ExclusionPolicy || d.StoppingRule != StoppingRule || d.CalibrationUse != CalibrationUse || d.CalibrationOutcomeReuseAllowed || d.PostObservationExtensionAllowed {
		return fmt.Errorf("invalid benchmark-design analysis or execution policy")
	}
	digest, err := designDigestV2(d)
	if err != nil || digest != d.Digest {
		return fmt.Errorf("benchmark-design digest mismatch")
	}
	return nil
}

func designDigestV2(d DesignV2) (string, error) {
	d.Digest = ""
	data, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(data), nil
}

func summaryDocumentBytes(profile NoiseProfile, document DesignDocument) []byte {
	if document.V1 != nil && document.V2 == nil {
		return summaryBytes(profile, *document.V1)
	}
	if document.V2 == nil || document.V1 != nil {
		return nil
	}
	d := document.V2
	if noise := d.SampleSize.Noise.Log; noise != nil {
		return []byte(fmt.Sprintf(`# Benchmark study design v3

Design: %s
Calibration: %s
Metric: %s (%s is better)
Estimator: mean of complete AB/BA directed log-ratio unit centers (100 times signed natural log)
Analysis: two-sided Student-t interval on log points, reported as geometric change in percent
Calibration sample SD: %.9g log points (%d units)
One-sided sigma upper bound: %.9g log points (coverage %.9g)
Declared noise floor: %.9g%% adverse change (%.9g log points)
Planning sigma: %.9g log points
Minimum detectable regression: %.9g%% (%.9g log points)
Practical regression threshold: %.9g%% (%.9g log points)
Boundary separation: %.9g log points
Confidence: %.9g
Conditional power target: %.9g
Fixed counterbalance units: %d
Fixed execution blocks: %d
Randomization: %s (seed %d)
Stopping rule: %s
Conclusion: %s
Use: model-conditional-planning-only

The operator assumes independent identically distributed normal log-ratio unit centers and common calibration/study variance. Artifact verification and A/A diagnostics cannot establish these assumptions. Power is conditional on this model and true sigma not exceeding planning sigma. Calibration observations are not outcomes. All planned units are required; no replacement or extension is allowed. This design neither qualifies a host nor executes a study.
`, d.DesignID, profile.Calibration.RunID, d.Population.PrimaryMetric, d.Population.Direction,
			noise.SampleStddevLogPoints, noise.CalibrationUnits, noise.UpperBoundLogPoints, noise.UpperBoundCoverage,
			noise.MinimumNoiseScalePct, noise.MinimumNoiseScaleLogPoints, noise.PlanningSigmaLogPoints,
			d.Effect.MinimumDetectableEffectPct, noise.MinimumDetectableRegressionLogPoints,
			d.Effect.PracticalRegressionThresholdPct, noise.PracticalRegressionThresholdLogPoints, noise.BoundarySeparationLogPoints,
			d.SampleSize.ConfidenceLevel, d.SampleSize.PowerTarget, d.SampleSize.FixedUnits, d.SampleSize.FixedBlocks,
			d.Randomization.Algorithm, d.Randomization.Seed, d.StoppingRule, d.Conclusion))
	}
	return []byte(fmt.Sprintf(`# Benchmark study design v2

Design: %s
Calibration: %s
Metric: %s (%s is better)
Estimator: mean of complete AB/BA unit centers
Analysis: two-sided Student-t interval of that mean
Calibration sample SD: %.9g%% (%d units)
One-sided sigma upper bound: %.9g%% (coverage %.9g)
Declared noise floor: %.9g%%
Planning sigma: %.9g%%
Minimum detectable regression: %.9g%%
Practical regression threshold: %.9g%%
Confidence: %.9g
Conditional power target: %.9g
Fixed counterbalance units: %d
Fixed execution blocks: %d
Randomization: %s (seed %d)
Stopping rule: %s
Conclusion: %s
Use: model-conditional-planning-only

The operator acknowledges independent identically distributed normal unit centers and common calibration/study variance. These assumptions are not established by artifact verification or an A/A pass. Power is conditional on this model and true sigma not exceeding planning sigma, not a guaranteed achieved-power claim. Calibration observations are never study outcomes. Missing units invalidate the planned study; no replacement or extension is allowed. This artifact neither qualifies a host nor executes or consumes a study.
`, d.DesignID, profile.Calibration.RunID, d.Population.PrimaryMetric, d.Population.Direction, d.SampleSize.Noise.SampleStddevPct, d.SampleSize.Noise.CalibrationUnits, d.SampleSize.Noise.UpperBoundPct, d.SampleSize.Noise.UpperBoundCoverage, d.SampleSize.Noise.MinimumNoiseScalePct, d.SampleSize.Noise.PlanningSigmaPct, d.Effect.MinimumDetectableEffectPct, d.Effect.PracticalRegressionThresholdPct, d.SampleSize.ConfidenceLevel, d.SampleSize.PowerTarget, d.SampleSize.FixedUnits, d.SampleSize.FixedBlocks, d.Randomization.Algorithm, d.Randomization.Seed, d.StoppingRule, d.Conclusion))
}
