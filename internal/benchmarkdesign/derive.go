package benchmarkdesign

import (
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"sort"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarksettings"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/pgbenchresult"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

const (
	maxJSONBytes              = int64(16 << 20)
	maxJSONSafeInteger        = uint64(9_007_199_254_740_991)
	normalConsistentMADFactor = 1.482602218505602
	medianEfficiencyFactor    = 1.2533141373155001 // sqrt(pi/2)
	minimumBootstrapResamples = 1000
	maximumBootstrapResamples = 1_000_000
	canonicalPlanningScale    = 1_000_000_000_000
)

func deriveNoiseProfile(artifactRoot string, verified benchmarkaa.VerifyResult, schema string) (NoiseProfile, error) {
	if !verified.IsValid() || verified.Result == nil {
		return NoiseProfile{}, fmt.Errorf("A/A calibration is not independently valid")
	}
	result := *verified.Result
	if result.Status != "completed" || result.Conclusion != benchmarkaa.DiagnosticConclusion {
		return NoiseProfile{}, fmt.Errorf("A/A calibration must be completed and diagnostic-only")
	}
	if result.Diagnostics.Status != "complete" || result.Qualification.Assessment.Status != "recorded-policy-passed" || result.EffectiveSettings.Status != "verified-equal" {
		return NoiseProfile{}, fmt.Errorf("A/A calibration diagnostics, qualification, and effective settings must be complete")
	}
	if len(result.Reasons) != 0 || len(result.Diagnostics.Reasons) != 0 {
		return NoiseProfile{}, fmt.Errorf("A/A calibration contains unresolved terminal or diagnostic reasons")
	}
	if result.Diagnostics.UnitsN < MinimumUnits || result.Diagnostics.BlocksN != 2*result.Diagnostics.UnitsN || len(result.Blocks) != result.Diagnostics.BlocksN {
		return NoiseProfile{}, fmt.Errorf("A/A calibration does not contain a complete counterbalanced unit population")
	}
	if result.Diagnostics.Missingness.PlannedBlocks != len(result.Blocks) || result.Diagnostics.Missingness.CompleteBlocks != len(result.Blocks) || hasMissingness(result.Diagnostics.Missingness) {
		return NoiseProfile{}, fmt.Errorf("A/A calibration contains missing observations")
	}
	calibrationDir, err := filepath.EvalSymlinks(verified.Dir)
	if err != nil {
		return NoiseProfile{}, fmt.Errorf("resolve verified A/A calibration path: %w", err)
	}

	protocolPath := filepath.Join(calibrationDir, "protocol.json")
	protocolBytes, err := strictjson.ReadFile(protocolPath, maxJSONBytes)
	if err != nil {
		return NoiseProfile{}, fmt.Errorf("read A/A protocol: %w", err)
	}
	var protocol benchmarkaa.Protocol
	if err := strictjson.ParseRequired(protocolBytes, &protocol); err != nil {
		return NoiseProfile{}, fmt.Errorf("parse A/A protocol: %w", err)
	}
	if err := benchmarkaa.VerifyProtocol(protocol); err != nil {
		return NoiseProfile{}, fmt.Errorf("verify A/A protocol: %w", err)
	}
	if protocol.RunID != result.RunID || evidence.DigestBytes(protocolBytes) != result.ProtocolRef.Digest || int64(len(protocolBytes)) != result.ProtocolRef.Size {
		return NoiseProfile{}, fmt.Errorf("A/A protocol identity mismatch")
	}
	resultBytes, err := strictjson.ReadFile(filepath.Join(calibrationDir, "result.json"), maxJSONBytes)
	if err != nil {
		return NoiseProfile{}, fmt.Errorf("read A/A result: %w", err)
	}

	diagnostics, err := copyAADiagnostics(result.Diagnostics)
	if err != nil {
		return NoiseProfile{}, err
	}
	runRef := filepath.ToSlash(filepath.Join("runs", "benchmark-aa", result.RunID))
	if got, err := filepath.Rel(artifactRoot, calibrationDir); err != nil || filepath.ToSlash(got) != runRef {
		return NoiseProfile{}, fmt.Errorf("A/A calibration must use canonical artifact-root-relative path %s", runRef)
	}
	profile := NoiseProfile{
		SchemaVersion: schema, ArtifactType: NoiseProfileArtifactType, ProfileID: result.RunID,
		Calibration: CalibrationRef{
			RunID: result.RunID, RunRef: runRef,
			ResultFileDigest: evidence.DigestBytes(resultBytes), ResultDigest: result.Digest,
			ProtocolFileDigest: evidence.DigestBytes(protocolBytes), ProtocolDigest: protocol.Digest,
			SourceClosureTreeDigest: result.SourceClosure.TreeDigest,
		},
		Population: Population{
			Benchmark: protocol.Subject.Benchmark, Subject: protocol.Subject.Subject, Runtime: protocol.Runtime,
			ComparisonKeyDigest: protocol.ComparisonKeyDigest, PrimaryMetric: protocol.PrimaryMetric, Direction: protocol.Direction,
			QualificationPolicyDigest: protocol.Qualification.PolicyDigest, StorageLabel: protocol.Qualification.StorageLabel,
			ClientPlacement:        protocol.Qualification.ClientPlacement,
			EffectiveSettingsNames: append([]string(nil), protocol.EffectiveSettings.Names...),
		},
		AADiagnostics: diagnostics,
		Conclusion:    NoiseProfileConclusion,
	}
	switch schema {
	case NoiseProfileSchemaVersion:
		profile.EstimatorVersion = NoiseEstimatorVersion
		profile.Units, err = deriveUnits(result.Blocks)
		if err == nil {
			profile.Estimate, err = deriveEstimate(profile.Units)
		}
	case NoiseProfileSchemaVersionV2:
		profile.EstimatorVersion = NoiseEstimatorVersionV2
		profile.LogUnits, err = deriveLogUnits(result.Blocks, protocol.Direction)
		if err == nil {
			profile.LogEstimate, err = deriveLogEstimate(profile.LogUnits, protocol.Direction)
		}
	default:
		return NoiseProfile{}, fmt.Errorf("unsupported noise profile schema version %q", schema)
	}
	if err != nil {
		return NoiseProfile{}, err
	}
	profile.Digest, err = profileDigest(profile)
	if err != nil {
		return NoiseProfile{}, err
	}
	if err := validateNoiseProfile(profile); err != nil {
		return NoiseProfile{}, err
	}
	return profile, nil
}

func deriveUnits(blocks []benchmarkaa.Block) ([]NoiseUnit, error) {
	if len(blocks) < 2*MinimumUnits || len(blocks) > 2*MaximumUnits || len(blocks)%2 != 0 {
		return nil, fmt.Errorf("A/A calibration blocks do not form complete AB/BA units")
	}
	units := make([]NoiseUnit, 0, len(blocks)/2)
	for index := 0; index < len(blocks); index += 2 {
		pair := blocks[index : index+2]
		var ab, ba *float64
		unitNumber := len(units) + 1
		for _, block := range pair {
			if block.Unit != unitNumber || block.Status != "complete" || block.EffectPct == nil {
				return nil, fmt.Errorf("A/A unit %d is incomplete", unitNumber)
			}
			switch block.PlannedOrder {
			case "AB":
				if ab != nil {
					return nil, fmt.Errorf("A/A unit %d contains duplicate AB blocks", unitNumber)
				}
				value := *block.EffectPct
				ab = &value
			case "BA":
				if ba != nil {
					return nil, fmt.Errorf("A/A unit %d contains duplicate BA blocks", unitNumber)
				}
				value := *block.EffectPct
				ba = &value
			default:
				return nil, fmt.Errorf("A/A unit %d contains unsupported order %q", unitNumber, block.PlannedOrder)
			}
		}
		if ab == nil || ba == nil || !finite(*ab) || !finite(*ba) {
			return nil, fmt.Errorf("A/A unit %d effects are unavailable or non-finite", unitNumber)
		}
		center := stableMidpoint(*ab, *ba)
		if !finite(center) {
			return nil, fmt.Errorf("A/A unit %d center is non-finite", unitNumber)
		}
		units = append(units, NoiseUnit{Unit: unitNumber, ABEffectPct: *ab, BAEffectPct: *ba, CenterEffectPct: center})
	}
	return units, nil
}

func deriveEstimate(units []NoiseUnit) (NoiseEstimate, error) {
	if len(units) < MinimumUnits || len(units) > MaximumUnits {
		return NoiseEstimate{}, fmt.Errorf("noise estimation requires between %d and %d complete units", MinimumUnits, MaximumUnits)
	}
	centers := make([]float64, len(units))
	var mean, m2 float64
	for index, unit := range units {
		if unit.Unit != index+1 || !finite(unit.ABEffectPct) || !finite(unit.BAEffectPct) || !finite(unit.CenterEffectPct) {
			return NoiseEstimate{}, fmt.Errorf("noise units must be ordered, contiguous, and finite")
		}
		if unit.CenterEffectPct != stableMidpoint(unit.ABEffectPct, unit.BAEffectPct) {
			return NoiseEstimate{}, fmt.Errorf("noise unit %d center does not match its AB/BA effects", unit.Unit)
		}
		centers[index] = unit.CenterEffectPct
		delta := unit.CenterEffectPct - mean
		mean += delta / float64(index+1)
		m2 += delta * (unit.CenterEffectPct - mean)
	}
	median, err := percentile(centers, 0.5)
	if err != nil {
		return NoiseEstimate{}, err
	}
	deviations := make([]float64, len(centers))
	for index, value := range centers {
		deviations[index] = math.Abs(value - median)
	}
	mad, err := percentile(deviations, 0.5)
	if err != nil {
		return NoiseEstimate{}, err
	}
	stddev := math.Sqrt(m2 / float64(len(centers)-1))
	robust := normalConsistentMADFactor * mad
	conservative := math.Max(stddev, robust)
	if !finite(mean) || !finite(median) {
		return NoiseEstimate{}, fmt.Errorf("noise estimate is non-finite or invalid")
	}
	for _, scale := range []float64{stddev, mad, robust, conservative} {
		if !finite(scale) || scale < 0 {
			return NoiseEstimate{}, fmt.Errorf("noise estimate is non-finite or invalid")
		}
	}
	return NoiseEstimate{
		UnitDefinition: UnitDefinition, CenterMethod: UnitCenterMethod, ScaleMethod: NoiseScaleMethod,
		UnitsN: len(units), MeanEffectPct: mean, MedianEffectPct: median,
		SampleStddevPct: stddev, MADPct: mad, RobustSigmaPct: robust, ConservativeScalePct: conservative,
	}, nil
}

func copyAADiagnostics(input benchmarkaa.Diagnostics) (AADiagnostics, error) {
	values := []*float64{input.MedianEffectPct, input.CILowPct, input.CIHighPct, input.CIWidthPct, input.DispersionMADPct, input.OrderEffectPct, input.TimeTrendPctPerBlock}
	for _, value := range values {
		if value == nil || !finite(*value) {
			return AADiagnostics{}, fmt.Errorf("A/A calibration has incomplete diagnostic estimates")
		}
	}
	return AADiagnostics{
		MedianEffectPct: *input.MedianEffectPct, CILowPct: *input.CILowPct, CIHighPct: *input.CIHighPct,
		CIWidthPct: *input.CIWidthPct, DispersionMADPct: *input.DispersionMADPct,
		OrderEffectPct: *input.OrderEffectPct, TimeTrendPctPerBlock: *input.TimeTrendPctPerBlock,
		Missingness: input.Missingness,
	}, nil
}

func deriveDesign(designID string, profile NoiseProfile, profileBytes []byte, options Options) (Design, error) {
	if profile.SchemaVersion != NoiseProfileSchemaVersion {
		return Design{}, fmt.Errorf("legacy design requires a v1 noise profile")
	}
	if !benchmarkrun.ValidRunID(designID) {
		return Design{}, fmt.Errorf("invalid benchmark design id %q", designID)
	}
	if err := validateNoiseProfile(profile); err != nil {
		return Design{}, fmt.Errorf("invalid noise profile: %w", err)
	}
	if options.MinimumDetectableEffectPct <= 0 || !finite(options.MinimumDetectableEffectPct) || options.PracticalRegressionThresholdPct < 0 || !finite(options.PracticalRegressionThresholdPct) {
		return Design{}, fmt.Errorf("minimum detectable effect must be finite and positive and practical threshold must be finite and non-negative")
	}
	separation := options.MinimumDetectableEffectPct - options.PracticalRegressionThresholdPct
	if !finite(separation) || separation <= 0 {
		return Design{}, fmt.Errorf("minimum detectable effect must be greater than the practical regression threshold")
	}
	if !probability(options.ConfidenceLevel) || !probability(options.PowerTarget) {
		return Design{}, fmt.Errorf("confidence and power target must be finite and greater than 0.5 and less than 1")
	}
	if options.BootstrapResamples < minimumBootstrapResamples || options.BootstrapResamples > maximumBootstrapResamples {
		return Design{}, fmt.Errorf("bootstrap resamples must be between %d and %d", minimumBootstrapResamples, maximumBootstrapResamples)
	}
	if options.AnalysisSeed > maxJSONSafeInteger || options.RandomizationSeed > maxJSONSafeInteger {
		return Design{}, fmt.Errorf("design seeds must not exceed %d", maxJSONSafeInteger)
	}
	if !finite(options.MinimumNoiseScalePct) || options.MinimumNoiseScalePct < 0 {
		return Design{}, fmt.Errorf("minimum noise scale must be finite and non-negative")
	}
	baseScale := math.Max(profile.Estimate.ConservativeScalePct, options.MinimumNoiseScalePct)
	if baseScale <= 0 || !finite(baseScale) {
		return Design{}, fmt.Errorf("calibration noise is zero; declare a positive minimum noise scale")
	}
	confidenceZ, powerZ, effectiveSigma, rawUnits := sampleSizeValues(options.ConfidenceLevel, options.PowerTarget, baseScale, separation)
	if !finite(confidenceZ) || !finite(powerZ) || !finite(effectiveSigma) || !finite(rawUnits) || rawUnits <= 0 {
		return Design{}, fmt.Errorf("study target produces an unrepresentable sample-size estimate")
	}
	if rawUnits > float64(MaximumUnits) {
		return Design{}, fmt.Errorf("study target requires more than the supported maximum of %d counterbalance units", MaximumUnits)
	}
	fixedUnits := int(math.Ceil(rawUnits))
	if fixedUnits < MinimumUnits {
		fixedUnits = MinimumUnits
	}
	if fixedUnits > MaximumUnits {
		return Design{}, fmt.Errorf("study target requires %d units, above maximum %d", fixedUnits, MaximumUnits)
	}
	profileRef := FileRef{Path: "noise-profile.json", Digest: evidence.DigestBytes(profileBytes), Size: int64(len(profileBytes)), SemanticDigest: profile.Digest}
	design := Design{
		SchemaVersion: DesignSchemaVersion, ArtifactType: DesignArtifactType, DesignVersion: DesignVersion, DesignID: designID,
		NoiseProfile: profileRef, Population: clonePopulation(profile.Population),
		Effect: EffectPlan{Scale: EffectScale, Target: EffectTarget, MinimumDetectableEffectPct: options.MinimumDetectableEffectPct, PracticalRegressionThresholdPct: options.PracticalRegressionThresholdPct, BoundarySeparationPct: separation},
		SampleSize: SampleSizePlan{
			Method: SampleSizeMethod, PlanningAssumption: PlanningAssumption,
			ConfidenceLevel: options.ConfidenceLevel, PowerTarget: options.PowerTarget,
			ConfidenceZ: confidenceZ, PowerZ: powerZ,
			CalibrationScalePct: profile.Estimate.ConservativeScalePct, MinimumNoiseScalePct: options.MinimumNoiseScalePct,
			EffectiveBaseScalePct: baseScale, MedianEfficiencyFactor: medianEfficiencyFactor, EffectiveSigmaPct: effectiveSigma,
			MinimumUnits: MinimumUnits, MaximumUnits: MaximumUnits, RawUnits: rawUnits,
			FixedUnits: fixedUnits, FixedBlocks: 2 * fixedUnits, RequiredValidUnits: fixedUnits,
		},
		Randomization:   RandomizationPlan{Algorithm: RandomizationAlgorithm, Seed: options.RandomizationSeed},
		Analysis:        AnalysisPlan{Method: AnalysisMethod, BootstrapResamples: options.BootstrapResamples, ConfidenceLevel: options.ConfidenceLevel, Seed: options.AnalysisSeed},
		ExclusionPolicy: ExclusionPolicy, StoppingRule: StoppingRule, CalibrationUse: CalibrationUse,
		CalibrationOutcomeReuseAllowed: false, PostObservationExtensionAllowed: false, Conclusion: DesignConclusion,
	}
	var err error
	design.Digest, err = designDigest(design)
	if err != nil {
		return Design{}, err
	}
	if err := validateDesign(design); err != nil {
		return Design{}, err
	}
	return design, nil
}

func validateNoiseProfile(profile NoiseProfile) error {
	if profile.ArtifactType != NoiseProfileArtifactType || profile.Conclusion != NoiseProfileConclusion {
		return fmt.Errorf("unsupported noise-profile schema, artifact type, estimator, or conclusion")
	}
	if profile.ProfileID == "" || profile.ProfileID != profile.Calibration.RunID || !benchmarkrun.ValidRunID(profile.ProfileID) {
		return fmt.Errorf("invalid noise-profile identity")
	}
	if profile.Calibration.RunRef != filepath.ToSlash(filepath.Join("runs", "benchmark-aa", profile.Calibration.RunID)) || !evidence.IsPortablePath(profile.Calibration.RunRef) {
		return fmt.Errorf("invalid A/A calibration reference")
	}
	for _, digest := range []string{profile.Calibration.ResultFileDigest, profile.Calibration.ResultDigest, profile.Calibration.ProtocolFileDigest, profile.Calibration.ProtocolDigest, profile.Calibration.SourceClosureTreeDigest, profile.Population.ComparisonKeyDigest, profile.Population.QualificationPolicyDigest, profile.Digest} {
		if !evidence.IsDigest(digest) {
			return fmt.Errorf("noise profile contains an invalid digest")
		}
	}
	if err := validatePopulation(profile.Population); err != nil {
		return err
	}
	var units int
	switch profile.SchemaVersion {
	case NoiseProfileSchemaVersion:
		units = len(profile.Units)
		derived, err := deriveEstimate(profile.Units)
		if profile.EstimatorVersion != NoiseEstimatorVersion || err != nil || !reflect.DeepEqual(derived, profile.Estimate) {
			return fmt.Errorf("noise estimate does not match its unit population")
		}
	case NoiseProfileSchemaVersionV2:
		units = len(profile.LogUnits)
		derived, err := deriveLogEstimate(profile.LogUnits, profile.Population.Direction)
		if profile.EstimatorVersion != NoiseEstimatorVersionV2 || err != nil || derived != profile.LogEstimate {
			return fmt.Errorf("log noise estimate does not match its unit population")
		}
	default:
		return fmt.Errorf("unsupported noise profile schema version")
	}
	if profile.AADiagnostics.Missingness.PlannedBlocks != 2*units || profile.AADiagnostics.Missingness.CompleteBlocks != 2*units || hasMissingness(profile.AADiagnostics.Missingness) {
		return fmt.Errorf("noise profile diagnostics contain missingness")
	}
	for _, value := range []float64{profile.AADiagnostics.MedianEffectPct, profile.AADiagnostics.CILowPct, profile.AADiagnostics.CIHighPct, profile.AADiagnostics.CIWidthPct, profile.AADiagnostics.DispersionMADPct, profile.AADiagnostics.OrderEffectPct, profile.AADiagnostics.TimeTrendPctPerBlock} {
		if !finite(value) {
			return fmt.Errorf("noise profile diagnostics contain a non-finite value")
		}
	}
	if profile.AADiagnostics.CIWidthPct < 0 || profile.AADiagnostics.DispersionMADPct < 0 {
		return fmt.Errorf("noise profile diagnostics contain a negative scale")
	}
	digest, err := profileDigest(profile)
	if err != nil || digest != profile.Digest {
		return fmt.Errorf("noise-profile digest mismatch")
	}
	return nil
}

func validateDesign(design Design) error {
	if design.SchemaVersion != DesignSchemaVersion || design.ArtifactType != DesignArtifactType || design.DesignVersion != DesignVersion || design.Conclusion != DesignConclusion {
		return fmt.Errorf("unsupported benchmark-design schema, artifact type, version, or conclusion")
	}
	if !benchmarkrun.ValidRunID(design.DesignID) || design.NoiseProfile.Path != "noise-profile.json" || !evidence.IsPortablePath(design.NoiseProfile.Path) || design.NoiseProfile.Size <= 0 || design.NoiseProfile.Size > maxJSONBytes || !evidence.IsDigest(design.NoiseProfile.Digest) || !evidence.IsDigest(design.NoiseProfile.SemanticDigest) {
		return fmt.Errorf("invalid benchmark-design identity or noise-profile reference")
	}
	if err := validatePopulation(design.Population); err != nil {
		return err
	}
	if design.Effect.Scale != EffectScale || design.Effect.Target != EffectTarget || !finite(design.Effect.MinimumDetectableEffectPct) || !finite(design.Effect.PracticalRegressionThresholdPct) || !finite(design.Effect.BoundarySeparationPct) || design.Effect.PracticalRegressionThresholdPct < 0 || design.Effect.BoundarySeparationPct != design.Effect.MinimumDetectableEffectPct-design.Effect.PracticalRegressionThresholdPct || design.Effect.BoundarySeparationPct <= 0 {
		return fmt.Errorf("invalid benchmark-design effect contract")
	}
	if design.SampleSize.Method != SampleSizeMethod || design.SampleSize.PlanningAssumption != PlanningAssumption || !probability(design.SampleSize.ConfidenceLevel) || !probability(design.SampleSize.PowerTarget) || design.SampleSize.ConfidenceZ != normalQuantile((1+design.SampleSize.ConfidenceLevel)/2) || design.SampleSize.PowerZ != normalQuantile(design.SampleSize.PowerTarget) || design.SampleSize.CalibrationScalePct < 0 || design.SampleSize.MinimumNoiseScalePct < 0 || design.SampleSize.EffectiveBaseScalePct <= 0 || design.SampleSize.MedianEfficiencyFactor != medianEfficiencyFactor || design.SampleSize.EffectiveSigmaPct <= 0 || design.SampleSize.RawUnits <= 0 || !finite(design.SampleSize.CalibrationScalePct) || !finite(design.SampleSize.MinimumNoiseScalePct) || !finite(design.SampleSize.EffectiveBaseScalePct) || !finite(design.SampleSize.EffectiveSigmaPct) || !finite(design.SampleSize.RawUnits) || design.SampleSize.MinimumUnits != MinimumUnits || design.SampleSize.MaximumUnits != MaximumUnits || design.SampleSize.FixedUnits < MinimumUnits || design.SampleSize.FixedUnits > MaximumUnits || design.SampleSize.FixedBlocks != 2*design.SampleSize.FixedUnits || design.SampleSize.RequiredValidUnits != design.SampleSize.FixedUnits {
		return fmt.Errorf("invalid benchmark-design sample-size contract")
	}
	expectedBaseScale := math.Max(design.SampleSize.CalibrationScalePct, design.SampleSize.MinimumNoiseScalePct)
	_, _, expectedSigma, expectedRawUnits := sampleSizeValues(design.SampleSize.ConfidenceLevel, design.SampleSize.PowerTarget, expectedBaseScale, design.Effect.BoundarySeparationPct)
	if !finite(expectedRawUnits) || expectedRawUnits <= 0 || expectedRawUnits > MaximumUnits {
		return fmt.Errorf("benchmark-design derived sample size exceeds its supported range")
	}
	expectedFixedUnits := int(math.Ceil(expectedRawUnits))
	if expectedFixedUnits < MinimumUnits {
		expectedFixedUnits = MinimumUnits
	}
	if design.SampleSize.EffectiveBaseScalePct != expectedBaseScale {
		return fmt.Errorf("benchmark-design effective base scale does not match its declared inputs")
	}
	if design.SampleSize.EffectiveSigmaPct != expectedSigma {
		return fmt.Errorf("benchmark-design effective sigma does not match its declared inputs")
	}
	if design.SampleSize.RawUnits != expectedRawUnits || design.SampleSize.FixedUnits != expectedFixedUnits {
		return fmt.Errorf("benchmark-design sample size does not match its declared inputs")
	}
	if design.Randomization.Algorithm != RandomizationAlgorithm || design.Analysis.Method != AnalysisMethod || design.Analysis.ConfidenceLevel != design.SampleSize.ConfidenceLevel || design.ExclusionPolicy != ExclusionPolicy || design.StoppingRule != StoppingRule || design.CalibrationUse != CalibrationUse || design.CalibrationOutcomeReuseAllowed || design.PostObservationExtensionAllowed {
		return fmt.Errorf("invalid benchmark-design execution policy")
	}
	if design.Randomization.Seed > maxJSONSafeInteger || design.Analysis.Seed > maxJSONSafeInteger || design.Analysis.BootstrapResamples < minimumBootstrapResamples || design.Analysis.BootstrapResamples > maximumBootstrapResamples {
		return fmt.Errorf("invalid benchmark-design analysis or randomization parameters")
	}
	digest, err := designDigest(design)
	if err != nil || digest != design.Digest {
		return fmt.Errorf("benchmark-design digest mismatch")
	}
	return nil
}

func profileDigest(profile NoiseProfile) (string, error) {
	profile.Digest = ""
	content, err := json.Marshal(profile)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

func designDigest(design Design) (string, error) {
	design.Digest = ""
	content, err := json.Marshal(design)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

func marshalJSON(value any) ([]byte, error) {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(content, '\n'), nil
}

func percentile(values []float64, probability float64) (float64, error) {
	copyValues := append([]float64(nil), values...)
	sort.Float64s(copyValues)
	return pgbenchresult.PercentileType7(copyValues, probability)
}

func normalQuantile(probability float64) float64 {
	return canonicalPlanningCeiling(-math.Sqrt2 * math.Erfcinv(2*probability))
}

func sampleSizeValues(confidenceLevel, powerTarget, baseScale, separation float64) (confidenceZ, powerZ, effectiveSigma, rawUnits float64) {
	confidenceZ = normalQuantile((1 + confidenceLevel) / 2)
	powerZ = normalQuantile(powerTarget)
	effectiveSigma = medianEfficiencyFactor * baseScale
	ratio := (confidenceZ + powerZ) * effectiveSigma / separation
	return confidenceZ, powerZ, effectiveSigma, canonicalPlanningCeiling(ratio * ratio)
}

func canonicalPlanningCeiling(value float64) float64 {
	return math.Ceil(value*canonicalPlanningScale) / canonicalPlanningScale
}

func stableMidpoint(left, right float64) float64 {
	if math.Signbit(left) == math.Signbit(right) {
		return left + (right-left)/2
	}
	return (left + right) / 2
}

func probability(value float64) bool { return finite(value) && value > 0.5 && value < 1 }
func finite(value float64) bool      { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func hasMissingness(value benchmarkaa.MissingnessDiagnostics) bool {
	return value.ArmAMissingBlocks != 0 || value.ArmBMissingBlocks != 0 || value.FirstMissingBlocks != 0 || value.SecondMissingBlocks != 0 || value.BothMissingBlocks != 0 || value.ABIncompleteBlocks != 0 || value.BAIncompleteBlocks != 0 || value.ArmAMissingRate != 0 || value.ArmBMissingRate != 0 || value.FirstMissingRate != 0 || value.SecondMissingRate != 0 || value.RoleAsymmetryRate != 0 || value.PositionAsymmetryRate != 0
}

func clonePopulation(value Population) Population {
	value.EffectiveSettingsNames = append([]string(nil), value.EffectiveSettingsNames...)
	return value
}

func validatePopulation(population Population) error {
	if population.Benchmark == "" || !evidence.IsPortablePath(population.Benchmark) || !benchmarkaa.ValidLabel(population.Subject) || population.Runtime != "native" && population.Runtime != "docker" || population.PrimaryMetric != "pgbench.tps" && population.PrimaryMetric != "pgbench.latency_mean_us" || population.Direction != "higher" && population.Direction != "lower" || !evidence.IsDigest(population.ComparisonKeyDigest) || !evidence.IsDigest(population.QualificationPolicyDigest) || population.StorageLabel == "" || population.ClientPlacement != "same-host" && population.ClientPlacement != "separate-host" && population.ClientPlacement != "remote-host" {
		return fmt.Errorf("benchmark population is invalid")
	}
	if err := benchmarksettings.ValidateNames(population.EffectiveSettingsNames); err != nil {
		return fmt.Errorf("benchmark population effective settings are invalid: %w", err)
	}
	return nil
}
