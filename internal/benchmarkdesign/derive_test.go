package benchmarkdesign

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestDeriveEstimateUsesCompleteCounterbalanceUnits(t *testing.T) {
	units := noiseUnitsFromCenters(-2, -1, 0, 1, 2)
	estimate, err := deriveEstimate(units)
	if err != nil {
		t.Fatal(err)
	}

	if estimate.UnitDefinition != UnitDefinition || estimate.CenterMethod != UnitCenterMethod || estimate.ScaleMethod != NoiseScaleMethod || estimate.UnitsN != 5 {
		t.Fatalf("noise estimator identity is incomplete: %#v", estimate)
	}
	assertClose(t, "mean", estimate.MeanEffectPct, 0)
	assertClose(t, "median", estimate.MedianEffectPct, 0)
	assertClose(t, "sample standard deviation", estimate.SampleStddevPct, math.Sqrt(2.5))
	assertClose(t, "MAD", estimate.MADPct, 1)
	assertClose(t, "normal-consistent MAD", estimate.RobustSigmaPct, normalConsistentMADFactor)
	assertClose(t, "conservative scale", estimate.ConservativeScalePct, math.Sqrt(2.5))

	if !reflect.DeepEqual(units, noiseUnitsFromCenters(-2, -1, 0, 1, 2)) {
		t.Fatalf("deriveEstimate mutated its input: %#v", units)
	}
}

func TestDeriveUnitsUsesOneABAndOneBAAsTheIndependentUnit(t *testing.T) {
	value := func(item float64) *float64 { return &item }
	blocks := []benchmarkaa.Block{
		{Number: 1, Unit: 1, PlannedOrder: "AB", Status: "complete", EffectPct: value(1)},
		{Number: 2, Unit: 1, PlannedOrder: "BA", Status: "complete", EffectPct: value(3)},
		{Number: 3, Unit: 2, PlannedOrder: "BA", Status: "complete", EffectPct: value(-4)},
		{Number: 4, Unit: 2, PlannedOrder: "AB", Status: "complete", EffectPct: value(2)},
		{Number: 5, Unit: 3, PlannedOrder: "AB", Status: "complete", EffectPct: value(0)},
		{Number: 6, Unit: 3, PlannedOrder: "BA", Status: "complete", EffectPct: value(0)},
		{Number: 7, Unit: 4, PlannedOrder: "AB", Status: "complete", EffectPct: value(6)},
		{Number: 8, Unit: 4, PlannedOrder: "BA", Status: "complete", EffectPct: value(-2)},
		{Number: 9, Unit: 5, PlannedOrder: "AB", Status: "complete", EffectPct: value(5)},
		{Number: 10, Unit: 5, PlannedOrder: "BA", Status: "complete", EffectPct: value(1)},
	}
	units, err := deriveUnits(blocks)
	if err != nil {
		t.Fatal(err)
	}
	want := []NoiseUnit{
		{Unit: 1, ABEffectPct: 1, BAEffectPct: 3, CenterEffectPct: 2},
		{Unit: 2, ABEffectPct: 2, BAEffectPct: -4, CenterEffectPct: -1},
		{Unit: 3, ABEffectPct: 0, BAEffectPct: 0, CenterEffectPct: 0},
		{Unit: 4, ABEffectPct: 6, BAEffectPct: -2, CenterEffectPct: 2},
		{Unit: 5, ABEffectPct: 5, BAEffectPct: 1, CenterEffectPct: 3},
	}
	if !reflect.DeepEqual(units, want) {
		t.Fatalf("deriveUnits() = %#v, want %#v", units, want)
	}

	invalid := append([]benchmarkaa.Block(nil), blocks...)
	invalid[1].PlannedOrder = "AB"
	if _, err := deriveUnits(invalid); err == nil || !strings.Contains(err.Error(), "duplicate AB") {
		t.Fatalf("duplicate order entered one independent unit: %v", err)
	}
	invalid = append([]benchmarkaa.Block(nil), blocks...)
	invalid[4].Status = "incomplete"
	if _, err := deriveUnits(invalid); err == nil || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("incomplete block entered the noise population: %v", err)
	}
}

func TestDeriveDesignSampleSizeGolden(t *testing.T) {
	profile := testNoiseProfile(t, -2, -1, 0, 1, 2)
	profileBytes, err := marshalJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	options := testDesignOptions("sample-size-golden")
	design, err := deriveDesign(options.DesignID, profile, profileBytes, options)
	if err != nil {
		t.Fatal(err)
	}

	sample := design.SampleSize
	assertClose(t, "confidence z", sample.ConfidenceZ, 1.959963984540054)
	assertClose(t, "power z", sample.PowerZ, 0.8416212335729143)
	assertClose(t, "calibration scale", sample.CalibrationScalePct, math.Sqrt(2.5))
	assertClose(t, "effective sigma", sample.EffectiveSigmaPct, 1.9816636488030055)
	assertClose(t, "raw units", sample.RawUnits, 3.424719848936236)
	if sample.FixedUnits != MinimumUnits || sample.FixedBlocks != 2*MinimumUnits || sample.RequiredValidUnits != MinimumUnits {
		t.Fatalf("fixed sample-size floor is wrong: %#v", sample)
	}
	if design.Effect.BoundarySeparationPct != 3 || design.Randomization.Algorithm != RandomizationAlgorithm || design.StoppingRule != StoppingRule || design.CalibrationOutcomeReuseAllowed || design.PostObservationExtensionAllowed {
		t.Fatalf("prospective fixed design contract is incomplete: %#v", design)
	}
	if err := validateDesign(design); err != nil {
		t.Fatalf("derived design does not independently validate: %v", err)
	}
}

func TestSampleSizeMonotonicityAndMaximumFailClosed(t *testing.T) {
	baseOptions := testDesignOptions("sample-size-properties")
	derive := func(profile NoiseProfile, options Options) (Design, error) {
		t.Helper()
		content, err := marshalJSON(profile)
		if err != nil {
			t.Fatal(err)
		}
		return deriveDesign(options.DesignID, profile, content, options)
	}

	lowNoise, err := derive(testNoiseProfile(t, -1, -.5, 0, .5, 1), baseOptions)
	if err != nil {
		t.Fatal(err)
	}
	highNoise, err := derive(testNoiseProfile(t, -4, -2, 0, 2, 4), baseOptions)
	if err != nil {
		t.Fatal(err)
	}
	if highNoise.SampleSize.RawUnits <= lowNoise.SampleSize.RawUnits || highNoise.SampleSize.FixedUnits < lowNoise.SampleSize.FixedUnits {
		t.Fatalf("more calibration noise reduced sample size: low=%#v high=%#v", lowNoise.SampleSize, highNoise.SampleSize)
	}

	highConfidenceOptions := baseOptions
	highConfidenceOptions.ConfidenceLevel = .99
	highConfidence, err := derive(testNoiseProfile(t, -2, -1, 0, 1, 2), highConfidenceOptions)
	if err != nil {
		t.Fatal(err)
	}
	base, err := derive(testNoiseProfile(t, -2, -1, 0, 1, 2), baseOptions)
	if err != nil {
		t.Fatal(err)
	}
	if highConfidence.SampleSize.RawUnits <= base.SampleSize.RawUnits || highConfidence.SampleSize.FixedUnits < base.SampleSize.FixedUnits {
		t.Fatalf("higher confidence reduced sample size: base=%#v high=%#v", base.SampleSize, highConfidence.SampleSize)
	}

	highPowerOptions := baseOptions
	highPowerOptions.PowerTarget = .95
	highPower, err := derive(testNoiseProfile(t, -2, -1, 0, 1, 2), highPowerOptions)
	if err != nil {
		t.Fatal(err)
	}
	if highPower.SampleSize.RawUnits <= base.SampleSize.RawUnits || highPower.SampleSize.FixedUnits < base.SampleSize.FixedUnits {
		t.Fatalf("higher power reduced sample size: base=%#v high=%#v", base.SampleSize, highPower.SampleSize)
	}

	largerEffectOptions := baseOptions
	largerEffectOptions.MinimumDetectableEffectPct = 8
	largerEffect, err := derive(testNoiseProfile(t, -2, -1, 0, 1, 2), largerEffectOptions)
	if err != nil {
		t.Fatal(err)
	}
	if largerEffect.SampleSize.RawUnits >= base.SampleSize.RawUnits || largerEffect.SampleSize.FixedUnits > base.SampleSize.FixedUnits {
		t.Fatalf("larger detectable effect increased sample size: base=%#v larger=%#v", base.SampleSize, largerEffect.SampleSize)
	}

	overMaximum := baseOptions
	overMaximum.MinimumDetectableEffectPct = 2.01
	overMaximum.PracticalRegressionThresholdPct = 2
	if _, err := derive(testNoiseProfile(t, -2, -1, 0, 1, 2), overMaximum); err == nil || !strings.Contains(err.Error(), "supported maximum") {
		t.Fatalf("oversized sample-size target was silently capped: %v", err)
	}
}

func TestZeroCalibrationNoiseRequiresADeclaredPositiveFloor(t *testing.T) {
	profile := testNoiseProfile(t, 0, 0, 0, 0, 0)
	content, err := marshalJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	options := testDesignOptions("zero-noise")
	options.MinimumNoiseScalePct = 0
	if _, err := deriveDesign(options.DesignID, profile, content, options); err == nil || !strings.Contains(err.Error(), "declare a positive minimum noise scale") {
		t.Fatalf("exact-zero calibration silently claimed zero required noise: %v", err)
	}
	options.MinimumNoiseScalePct = .5
	design, err := deriveDesign(options.DesignID, profile, content, options)
	if err != nil {
		t.Fatal(err)
	}
	if design.SampleSize.EffectiveBaseScalePct != .5 || design.SampleSize.FixedUnits != MinimumUnits {
		t.Fatalf("declared noise floor was not bound to the design: %#v", design.SampleSize)
	}
}

func TestSampleSizeUnderflowFailsClosedAsUnrepresentable(t *testing.T) {
	profile := testNoiseProfile(t, -2, -1, 0, 1, 2)
	content, err := marshalJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	options := testDesignOptions("sample-size-underflow")
	options.MinimumDetectableEffectPct = math.MaxFloat64
	options.PracticalRegressionThresholdPct = 0
	if _, err := deriveDesign(options.DesignID, profile, content, options); err == nil || !strings.Contains(err.Error(), "unrepresentable") {
		t.Fatalf("finite sample-size underflow produced a zero-unit design: %v", err)
	}
}

func TestPlanningQuantilesAndRawUnitsExactBitGolden(t *testing.T) {
	tests := []struct {
		name                         string
		confidence, power, base, gap float64
		wantConfidenceZ              uint64
		wantPowerZ                   uint64
		wantRawUnits                 uint64
	}{
		{
			name: "common 0.95 confidence and 0.8 power", confidence: .95, power: .8,
			base: math.Sqrt(2.5), gap: 3,
			wantConfidenceZ: 0x3fff5c0331ef1028, wantPowerZ: 0x3feaee8fa73a1638, wantRawUnits: 0x400b65d385293d93,
		},
		{
			name: "near-one probabilities", confidence: .999999, power: .999999,
			base: 1.25, gap: .75,
			wantConfidenceZ: 0x40139109ad337754, wantPowerZ: 0x40130381a97989f3, wantRawUnits: 0x40795e86b8c889b2,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			confidenceZ, powerZ, _, rawUnits := sampleSizeValues(test.confidence, test.power, test.base, test.gap)
			if got := math.Float64bits(confidenceZ); got != test.wantConfidenceZ {
				t.Fatalf("confidence z bits = %#x, want %#x (value %.17g)", got, test.wantConfidenceZ, confidenceZ)
			}
			if got := math.Float64bits(powerZ); got != test.wantPowerZ {
				t.Fatalf("power z bits = %#x, want %#x (value %.17g)", got, test.wantPowerZ, powerZ)
			}
			if got := math.Float64bits(rawUnits); got != test.wantRawUnits {
				t.Fatalf("raw units bits = %#x, want %#x (value %.17g)", got, test.wantRawUnits, rawUnits)
			}
		})
	}
}

func TestSampleSizeDirectedRoundingPreservesCeilAndMaximumBoundaries(t *testing.T) {
	profile := testNoiseProfile(t, -2, -1, 0, 1, 2)
	content, err := marshalJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	options := testDesignOptions("sample-size-rounding-boundary")
	baseScale := math.Max(profile.Estimate.ConservativeScalePct, options.MinimumNoiseScalePct)
	numerator := (normalQuantile((1+options.ConfidenceLevel)/2) + normalQuantile(options.PowerTarget)) * medianEfficiencyFactor * baseScale

	options.PracticalRegressionThresholdPct = 0
	options.MinimumDetectableEffectPct = numerator / math.Sqrt(5+2.5e-13)
	design, err := deriveDesign(options.DesignID, profile, content, options)
	if err != nil {
		t.Fatal(err)
	}
	if design.SampleSize.RawUnits != 5.000000000001 || design.SampleSize.FixedUnits != 6 {
		t.Fatalf("true raw units just above five rounded down before ceil: %#v", design.SampleSize)
	}

	options.MinimumDetectableEffectPct = numerator / math.Sqrt(float64(MaximumUnits)+2.5e-13)
	if _, err := deriveDesign(options.DesignID, profile, content, options); err == nil || !strings.Contains(err.Error(), "supported maximum") {
		t.Fatalf("true raw units just above the maximum bypassed the fail-closed cap: %v", err)
	}
}

func TestValidateDesignRejectsAdaptiveAndCalibrationReusePolicies(t *testing.T) {
	profile := testNoiseProfile(t, -2, -1, 0, 1, 2)
	profileBytes, err := marshalJSON(profile)
	if err != nil {
		t.Fatal(err)
	}
	design, err := deriveDesign("closed-policy", profile, profileBytes, testDesignOptions("closed-policy"))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		mutate func(*Design)
	}{
		{name: "optional stopping", mutate: func(value *Design) { value.StoppingRule = "extend-after-observation" }},
		{name: "post-observation extension", mutate: func(value *Design) { value.PostObservationExtensionAllowed = true }},
		{name: "calibration outcome reuse", mutate: func(value *Design) { value.CalibrationOutcomeReuseAllowed = true }},
		{name: "calibration role", mutate: func(value *Design) { value.CalibrationUse = "also-an-outcome" }},
		{name: "randomization algorithm", mutate: func(value *Design) { value.Randomization.Algorithm = "operator-selected" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate := design
			test.mutate(&candidate)
			candidate.Digest, err = designDigest(candidate)
			if err != nil {
				t.Fatal(err)
			}
			if err := validateDesign(candidate); err == nil || !strings.Contains(err.Error(), "execution policy") {
				t.Fatalf("redigested adaptive/causal policy passed: %v", err)
			}
		})
	}
}

func TestValidateNoiseProfileRejectsInconsistentPlannedBlocks(t *testing.T) {
	profile := testNoiseProfile(t, -2, -1, 0, 1, 2)
	profile.AADiagnostics.Missingness.PlannedBlocks--
	var err error
	profile.Digest, err = profileDigest(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateNoiseProfile(profile); err == nil || !strings.Contains(err.Error(), "missingness") {
		t.Fatalf("redigested profile with inconsistent planned blocks passed: %v", err)
	}
}

func testNoiseProfile(t *testing.T, centers ...float64) NoiseProfile {
	t.Helper()
	units := noiseUnitsFromCenters(centers...)
	estimate, err := deriveEstimate(units)
	if err != nil {
		t.Fatal(err)
	}
	digest := "sha256:" + strings.Repeat("a", 64)
	profile := NoiseProfile{
		SchemaVersion: NoiseProfileSchemaVersion, ArtifactType: NoiseProfileArtifactType,
		EstimatorVersion: NoiseEstimatorVersion, ProfileID: "calibration-aa",
		Calibration: CalibrationRef{
			RunID: "calibration-aa", RunRef: "runs/benchmark-aa/calibration-aa",
			ResultFileDigest: digest, ResultDigest: digest, ProtocolFileDigest: digest,
			ProtocolDigest: digest, SourceClosureTreeDigest: digest,
		},
		Population: Population{
			Benchmark: "pgbench/read-only", Subject: "unchanged-postgres", Runtime: "native",
			ComparisonKeyDigest: digest, PrimaryMetric: "pgbench.tps", Direction: "higher",
			QualificationPolicyDigest: digest, StorageLabel: "postgres-data", ClientPlacement: "same-host",
			EffectiveSettingsNames: []string{"shared_buffers"},
		},
		Units: units, Estimate: estimate,
		AADiagnostics: AADiagnostics{
			MedianEffectPct: 0, CILowPct: -1, CIHighPct: 1, CIWidthPct: 2,
			DispersionMADPct: 1, OrderEffectPct: 0, TimeTrendPctPerBlock: 0,
			Missingness: benchmarkaa.MissingnessDiagnostics{PlannedBlocks: 2 * len(units), CompleteBlocks: 2 * len(units)},
		},
		Conclusion: NoiseProfileConclusion,
	}
	profile.Digest, err = profileDigest(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateNoiseProfile(profile); err != nil {
		t.Fatalf("test profile is invalid: %v", err)
	}
	return profile
}

func noiseUnitsFromCenters(centers ...float64) []NoiseUnit {
	result := make([]NoiseUnit, len(centers))
	for index, center := range centers {
		result[index] = NoiseUnit{Unit: index + 1, ABEffectPct: center, BAEffectPct: center, CenterEffectPct: center}
	}
	return result
}

func testDesignOptions(id string) Options {
	return Options{
		DesignID: id, MinimumDetectableEffectPct: 5, PracticalRegressionThresholdPct: 2,
		ConfidenceLevel: .95, PowerTarget: .8, BootstrapResamples: 10_000,
		AnalysisSeed: 17, RandomizationSeed: 29, MinimumNoiseScalePct: .5,
	}
}

func assertClose(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-12*math.Max(1, math.Abs(want)) {
		t.Fatalf("%s = %.17g, want %.17g", name, got, want)
	}
}

func TestProfileDigestBindsEveryDerivedValue(t *testing.T) {
	profile := testNoiseProfile(t, -2, -1, 0, 1, 2)
	original := profile.Digest
	profile.Units[0].CenterEffectPct++
	digest, err := profileDigest(profile)
	if err != nil {
		t.Fatal(err)
	}
	if digest == original || digest != evidence.DigestBytes(mustJSONWithoutProfileDigest(t, profile)) {
		t.Fatalf("profile digest did not bind a derived unit: original=%s changed=%s", original, digest)
	}
}

func mustJSONWithoutProfileDigest(t *testing.T, profile NoiseProfile) []byte {
	t.Helper()
	profile.Digest = ""
	content, err := jsonMarshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

var jsonMarshal = func(value any) ([]byte, error) {
	// Kept as a small seam so the digest assertion states the wire contract
	// without depending on the pretty-printed artifact representation.
	return json.Marshal(value)
}
