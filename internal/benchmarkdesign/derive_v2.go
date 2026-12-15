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

func validateOptionsV2(o Options) error {
	if !benchmarkrun.ValidRunID(o.DesignID) {
		return fmt.Errorf("invalid benchmark design id %q", o.DesignID)
	}
	if !o.AssumeIndependentNormalCenters {
		return fmt.Errorf("v2 requires explicit acknowledgement of independent normal unit centers with common calibration/study variance")
	}
	if o.BootstrapResamples != 0 || o.AnalysisSeed != 0 {
		return fmt.Errorf("v2 Student-t analysis does not accept legacy bootstrap resamples or analysis seed")
	}
	if !finite(o.ConfidenceLevel) || o.ConfidenceLevel < .8 || o.ConfidenceLevel > .99 {
		return fmt.Errorf("v2 confidence must be between 0.8 and 0.99 inclusive")
	}
	if !finite(o.PowerTarget) || o.PowerTarget < .5 || o.PowerTarget > .99 {
		return fmt.Errorf("v2 power target must be between 0.5 and 0.99 inclusive")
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
	if err := validateOptionsV2(options); err != nil {
		return DesignV2{}, err
	}
	if err := validateNoiseProfile(profile); err != nil {
		return DesignV2{}, fmt.Errorf("invalid noise profile: %w", err)
	}
	sample, err := deriveSampleSizeV2(profile.Estimate.SampleStddevPct, profile.Estimate.UnitsN, options)
	if err != nil {
		return DesignV2{}, err
	}
	d := DesignV2{
		SchemaVersion: DesignSchemaVersionV2, ArtifactType: DesignArtifactType, DesignVersion: DesignVersionV2, DesignID: designID,
		NoiseProfile: FileRef{Path: "noise-profile.json", Digest: evidence.DigestBytes(profileBytes), Size: int64(len(profileBytes)), SemanticDigest: profile.Digest},
		Population:   clonePopulation(profile.Population),
		Effect:       EffectPlan{Scale: EffectScale, Target: EffectTarget, MinimumDetectableEffectPct: options.MinimumDetectableEffectPct, PracticalRegressionThresholdPct: options.PracticalRegressionThresholdPct, BoundarySeparationPct: options.MinimumDetectableEffectPct - options.PracticalRegressionThresholdPct},
		SampleSize:   sample, Randomization: RandomizationPlan{Algorithm: RandomizationAlgorithm, Seed: options.RandomizationSeed},
		Analysis: analysisPlanV2(options.ConfidenceLevel), ExclusionPolicy: ExclusionPolicy, StoppingRule: StoppingRule, CalibrationUse: CalibrationUse,
		Conclusion: DesignConclusion,
	}
	d.Digest, err = designDigestV2(d)
	if err != nil {
		return DesignV2{}, err
	}
	return d, validateDesignV2(d)
}

func analysisPlanV2(confidence float64) AnalysisPlanV2 {
	return AnalysisPlanV2{Method: AnalysisMethodV2, UnitDefinition: UnitDefinition, CenterMethod: UnitCenterMethod, Estimand: EstimandV2, ConfidenceLevel: confidence, RegressionCriterion: RegressionCriterionV2}
}

func deriveSampleSizeV2(sd float64, m int, o Options) (SampleSizePlanV2, error) {
	if err := validateOptionsV2(o); err != nil {
		return SampleSizePlanV2{}, err
	}
	quantile, upper, err := canonicalSigmaPlanValues(sd, m)
	if err != nil {
		return SampleSizePlanV2{}, err
	}
	sigma := math.Max(upper, o.MinimumNoiseScalePct)
	if !finite(sigma) || sigma <= 0 {
		return SampleSizePlanV2{}, fmt.Errorf("calibration noise is zero; declare a positive minimum noise scale")
	}
	separation := o.MinimumDetectableEffectPct - o.PracticalRegressionThresholdPct
	ratio := separation / sigma
	if !finite(ratio) || ratio <= 0 {
		return SampleSizePlanV2{}, fmt.Errorf("study target produces an unrepresentable standardized effect")
	}
	s := SampleSizePlanV2{
		Method: SampleSizeMethodV2, PlanningAssumption: PlanningAssumptionV2, AssumptionsAcknowledged: true,
		ConfidenceLevel: o.ConfidenceLevel, PowerTarget: o.PowerTarget, PowerScope: PowerScopeV2, NumericalPowerMargin: PowerNumericalMarginV2,
		Noise:        SigmaPlanV2{Method: sigmaMethodV2, CalibrationUnits: m, DegreesOfFreedom: m - 1, SampleStddevPct: sd, UpperBoundCoverage: SigmaBoundCoverageV2, ChiSquareLowerQuantile: quantile, UpperBoundPct: upper, MinimumNoiseScalePct: o.MinimumNoiseScalePct, PlanningSigmaPct: sigma},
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
	if d.SchemaVersion != DesignSchemaVersionV2 || d.ArtifactType != DesignArtifactType || d.DesignVersion != DesignVersionV2 || d.Conclusion != DesignConclusion {
		return fmt.Errorf("unsupported v2 benchmark-design identity")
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
	o := Options{DesignID: d.DesignID, MinimumDetectableEffectPct: d.Effect.MinimumDetectableEffectPct, PracticalRegressionThresholdPct: d.Effect.PracticalRegressionThresholdPct, ConfidenceLevel: d.SampleSize.ConfidenceLevel, PowerTarget: d.SampleSize.PowerTarget, RandomizationSeed: d.Randomization.Seed, MinimumNoiseScalePct: d.SampleSize.Noise.MinimumNoiseScalePct, AssumeIndependentNormalCenters: d.SampleSize.AssumptionsAcknowledged}
	expected, err := deriveSampleSizeV2(d.SampleSize.Noise.SampleStddevPct, d.SampleSize.Noise.CalibrationUnits, o)
	if err != nil {
		return fmt.Errorf("invalid v2 sample-size inputs: %w", err)
	}
	if !reflect.DeepEqual(expected, d.SampleSize) {
		return fmt.Errorf("v2 sample-size plan does not match independent enumeration")
	}
	if d.Randomization.Algorithm != RandomizationAlgorithm || d.Analysis != analysisPlanV2(d.SampleSize.ConfidenceLevel) || d.ExclusionPolicy != ExclusionPolicy || d.StoppingRule != StoppingRule || d.CalibrationUse != CalibrationUse || d.CalibrationOutcomeReuseAllowed || d.PostObservationExtensionAllowed {
		return fmt.Errorf("invalid v2 benchmark-design analysis or execution policy")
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
