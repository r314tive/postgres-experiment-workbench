package benchmarkdesign

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

type designSchemaNode struct {
	AdditionalProperties *bool                      `json:"additionalProperties"`
	Required             []string                   `json:"required"`
	Properties           map[string]json.RawMessage `json:"properties"`
}

type designSchemaDocument struct {
	designSchemaNode
	Schema string                     `json:"$schema"`
	ID     string                     `json:"$id"`
	Defs   map[string]json.RawMessage `json:"$defs"`
}

func TestBenchmarkDesignSchemasTrackGoContracts(t *testing.T) {
	tests := []struct {
		file         string
		version      string
		artifactType string
		goType       reflect.Type
		definitions  map[string]reflect.Type
	}{
		{
			file:         "benchmark-noise-profile.schema.json",
			version:      NoiseProfileSchemaVersion,
			artifactType: NoiseProfileArtifactType,
			goType:       reflect.TypeOf(NoiseProfile{}),
			definitions: map[string]reflect.Type{
				"calibration_ref":         reflect.TypeOf(CalibrationRef{}),
				"population":              reflect.TypeOf(Population{}),
				"noise_unit":              reflect.TypeOf(NoiseUnit{}),
				"noise_estimate":          reflect.TypeOf(NoiseEstimate{}),
				"aa_diagnostics":          reflect.TypeOf(AADiagnostics{}),
				"missingness_diagnostics": reflect.TypeOf(benchmarkaa.MissingnessDiagnostics{}),
			},
		},
		{
			file:         "benchmark-design.schema.json",
			version:      DesignSchemaVersion,
			artifactType: DesignArtifactType,
			goType:       reflect.TypeOf(Design{}),
			definitions: map[string]reflect.Type{
				"file_ref":           reflect.TypeOf(FileRef{}),
				"population":         reflect.TypeOf(Population{}),
				"effect_plan":        reflect.TypeOf(EffectPlan{}),
				"sample_size_plan":   reflect.TypeOf(SampleSizePlan{}),
				"randomization_plan": reflect.TypeOf(RandomizationPlan{}),
				"analysis_plan":      reflect.TypeOf(AnalysisPlan{}),
			},
		},
		{
			file:         "benchmark-design-v2.schema.json",
			version:      DesignSchemaVersionV2,
			artifactType: DesignArtifactType,
			goType:       reflect.TypeOf(DesignV2{}),
			definitions: map[string]reflect.Type{
				"file_ref":           reflect.TypeOf(FileRef{}),
				"population":         reflect.TypeOf(Population{}),
				"effect_plan":        reflect.TypeOf(EffectPlan{}),
				"sample_size_plan":   reflect.TypeOf(SampleSizePlanV2{}),
				"sigma_plan":         reflect.TypeOf(SigmaPlanV2{}),
				"power_candidate":    reflect.TypeOf(PowerCandidateV2{}),
				"randomization_plan": reflect.TypeOf(RandomizationPlan{}),
				"analysis_plan":      reflect.TypeOf(AnalysisPlanV2{}),
			},
		},
		{
			file:         "benchmark-noise-profile-v2.schema.json",
			version:      NoiseProfileSchemaVersionV2,
			artifactType: NoiseProfileArtifactType,
			goType:       reflect.TypeOf(noiseProfileV2{}),
			definitions: map[string]reflect.Type{
				"noise_unit":     reflect.TypeOf(LogNoiseUnit{}),
				"noise_estimate": reflect.TypeOf(LogNoiseEstimate{}),
			},
		},
		{
			file:         "benchmark-design-v3.schema.json",
			version:      DesignSchemaVersionV3,
			artifactType: DesignArtifactType,
			goType:       reflect.TypeOf(DesignV2{}),
			definitions: map[string]reflect.Type{
				"sample_size_plan": reflect.TypeOf(SampleSizePlanV2{}),
				"sigma_plan":       reflect.TypeOf(SigmaPlanV3{}),
				"analysis_plan":    reflect.TypeOf(AnalysisPlanV2{}),
			},
		},
		{
			file:         "benchmark-design-bundle-inventory.schema.json",
			version:      BundleSchemaVersion,
			artifactType: BundleArtifactType,
			goType:       reflect.TypeOf(BundleInventory{}),
			definitions: map[string]reflect.Type{
				"file":      reflect.TypeOf(artifactbundle.File{}),
				"directory": reflect.TypeOf(artifactbundle.Directory{}),
			},
		},
	}

	ids := make(map[string]struct{}, len(tests))
	for _, test := range tests {
		t.Run(test.file, func(t *testing.T) {
			document, _ := loadDesignSchema(t, test.file)
			if document.Schema != schemavalidation.Draft202012 {
				t.Fatalf("$schema = %q, want %q", document.Schema, schemavalidation.Draft202012)
			}
			wantID := "https://github.com/r314tive/postgres-experiment-workbench/schemas/" + test.file
			if document.ID != wantID {
				t.Fatalf("$id = %q, want %q", document.ID, wantID)
			}
			if _, duplicate := ids[document.ID]; duplicate {
				t.Fatalf("duplicate schema id %q", document.ID)
			}
			ids[document.ID] = struct{}{}

			assertDesignClosedFields(t, "root", document.designSchemaNode, test.goType)
			if got := designPropertyConst(t, document.Properties, "schema_version"); got != test.version {
				t.Fatalf("schema version = %q, want %q", got, test.version)
			}
			if got := designPropertyConst(t, document.Properties, "artifact_type"); got != test.artifactType {
				t.Fatalf("artifact type = %q, want %q", got, test.artifactType)
			}
			for name, goType := range test.definitions {
				raw, exists := document.Defs[name]
				if !exists {
					t.Errorf("missing $defs/%s", name)
					continue
				}
				var node designSchemaNode
				if err := json.Unmarshal(raw, &node); err != nil {
					t.Fatalf("decode $defs/%s: %v", name, err)
				}
				assertDesignClosedFields(t, "$defs/"+name, node, goType)
			}
		})
	}
}

func TestBenchmarkDesignSchemasCloseEveryTypedObject(t *testing.T) {
	for _, name := range designSchemaNames() {
		t.Run(name, func(t *testing.T) {
			_, value := loadDesignSchema(t, name)
			walkDesignSchema(t, name, value)
		})
	}
}

func TestBenchmarkDesignSchemaNumericBoundsMatchRuntime(t *testing.T) {
	noise, _ := loadDesignSchema(t, "benchmark-noise-profile.schema.json")
	assertArrayBounds(t, noise.Properties["units"], MinimumUnits, MaximumUnits)
	estimate := designDefinition(t, noise, "noise_estimate")
	assertIntegerBounds(t, estimate.Properties["units_n"], MinimumUnits, MaximumUnits)
	assertFloatBounds(t, noise.Defs["finite_number"], -math.MaxFloat64, math.MaxFloat64, false, false)
	assertFloatBounds(t, noise.Defs["nonnegative_finite_number"], 0, math.MaxFloat64, false, false)

	design, _ := loadDesignSchema(t, "benchmark-design.schema.json")
	sampleSize := designDefinition(t, design, "sample_size_plan")
	assertIntegerConst(t, sampleSize.Properties["minimum_units"], MinimumUnits)
	assertIntegerConst(t, sampleSize.Properties["maximum_units"], MaximumUnits)
	assertIntegerBounds(t, sampleSize.Properties["fixed_units"], MinimumUnits, MaximumUnits)
	assertIntegerBounds(t, sampleSize.Properties["fixed_blocks"], 2*MinimumUnits, 2*MaximumUnits)
	assertIntegerBounds(t, sampleSize.Properties["required_valid_units"], MinimumUnits, MaximumUnits)
	var rawUnits struct {
		Maximum float64 `json:"maximum"`
	}
	if err := json.Unmarshal(sampleSize.Properties["raw_units"], &rawUnits); err != nil {
		t.Fatal(err)
	}
	if rawUnits.Maximum != MaximumUnits {
		t.Fatalf("raw_units maximum = %g, want %d", rawUnits.Maximum, MaximumUnits)
	}
	var probabilityBounds struct {
		ExclusiveMinimum float64 `json:"exclusiveMinimum"`
		ExclusiveMaximum float64 `json:"exclusiveMaximum"`
	}
	if err := json.Unmarshal(design.Defs["probability"], &probabilityBounds); err != nil {
		t.Fatal(err)
	}
	if probabilityBounds.ExclusiveMinimum != 0.5 || probabilityBounds.ExclusiveMaximum != 1 {
		t.Fatalf("probability bounds = (%g,%g), want (0.5,1)", probabilityBounds.ExclusiveMinimum, probabilityBounds.ExclusiveMaximum)
	}
	analysis := designDefinition(t, design, "analysis_plan")
	assertIntegerBounds(t, analysis.Properties["bootstrap_resamples"], minimumBootstrapResamples, maximumBootstrapResamples)
	assertUintMaximum(t, analysis.Properties["seed"], maxJSONSafeInteger)
	randomization := designDefinition(t, design, "randomization_plan")
	assertUintMaximum(t, randomization.Properties["seed"], maxJSONSafeInteger)
	fileRef := designDefinition(t, design, "file_ref")
	assertIntegerBounds(t, fileRef.Properties["size"], 1, int(maxJSONBytes))

	bundle, _ := loadDesignSchema(t, "benchmark-design-bundle-inventory.schema.json")
	assertIntegerBounds(t, bundle.Properties["file_count"], 1, artifactbundle.MaxFiles)
	assertIntegerBounds(t, bundle.Properties["directory_count"], 1, artifactbundle.MaxDirectories)
	assertInt64Bounds(t, bundle.Properties["total_size_bytes"], 1, artifactbundle.MaxTotalBytes)
	assertArrayBounds(t, bundle.Properties["files"], 1, artifactbundle.MaxFiles)
	assertArrayBounds(t, bundle.Properties["directories"], 1, artifactbundle.MaxDirectories)
	var portableBounds struct {
		MaxLength int `json:"maxLength"`
	}
	if err := json.Unmarshal(bundle.Defs["portable_path"], &portableBounds); err != nil {
		t.Fatal(err)
	}
	if portableBounds.MaxLength != artifactbundle.MaxPathLength {
		t.Fatalf("portable path maxLength = %d, want %d", portableBounds.MaxLength, artifactbundle.MaxPathLength)
	}
}

func TestBenchmarkDesignSchemasValidateRepresentativeGoValues(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	profile, design, inventory := representativeDesignSchemaValues()
	validateDesignSchemaValue(t, registry, "benchmark-noise-profile.schema.json", profile)
	validateDesignSchemaValue(t, registry, "benchmark-design.schema.json", design)
	validateDesignSchemaValue(t, registry, "benchmark-design-bundle-inventory.schema.json", inventory)

	for schemaName, value := range map[string]any{
		"benchmark-noise-profile.schema.json":           profile,
		"benchmark-design.schema.json":                  design,
		"benchmark-design-bundle-inventory.schema.json": inventory,
	} {
		content, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		var document map[string]any
		if unmarshalErr := json.Unmarshal(content, &document); unmarshalErr != nil {
			t.Fatal(unmarshalErr)
		}
		document["unexpected"] = true
		if validateErr := registry.Validate(schemaName, document); validateErr == nil {
			t.Fatalf("%s accepted an unknown root property", schemaName)
		}
	}
}

func TestProducedDesignBundleJSONValidatesRepositorySchemas(t *testing.T) {
	fixture := produceDesignAAFixture(t, "schema-produced-aa")
	created, err := Create(fixture.root, fixture.result.ArtifactDir, testDesignOptionsV2("schema-produced-design"))
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := CreateBundle(fixture.root, created.Dir, filepath.Join(t.TempDir(), "bundle.tar.gz"), time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	extractedRoot := extractDesignBundle(t, bundle.Output, t.TempDir())
	extractedDesign := filepath.Join(extractedRoot, "runs", "benchmark-design", created.Design.ID())

	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	for _, artifact := range []struct {
		schema string
		path   string
	}{
		{schema: "benchmark-noise-profile-v2.schema.json", path: filepath.Join(extractedDesign, "noise-profile.json")},
		{schema: "benchmark-design-v3.schema.json", path: filepath.Join(extractedDesign, "design.json")},
		{schema: "benchmark-design-bundle-inventory.schema.json", path: filepath.Join(extractedRoot, BundleInventoryName)},
	} {
		t.Run(artifact.schema, func(t *testing.T) {
			content, err := os.ReadFile(artifact.path)
			if err != nil {
				t.Fatal(err)
			}
			if err := registry.ValidateJSON(artifact.schema, content); err != nil {
				t.Fatalf("produced artifact %s does not validate: %v", artifact.path, err)
			}
		})
	}
}

func TestBenchmarkDesignSchemasRequireEveryRootField(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	profile, design, inventory := representativeDesignSchemaValues()
	for schemaName, value := range map[string]any{
		"benchmark-noise-profile.schema.json":           profile,
		"benchmark-design.schema.json":                  design,
		"benchmark-design-bundle-inventory.schema.json": inventory,
	} {
		t.Run(schemaName, func(t *testing.T) {
			content, marshalErr := json.Marshal(value)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			var document map[string]any
			if unmarshalErr := json.Unmarshal(content, &document); unmarshalErr != nil {
				t.Fatal(unmarshalErr)
			}
			for field := range document {
				candidate := cloneDesignSchemaMap(t, document)
				delete(candidate, field)
				if validateErr := registry.Validate(schemaName, candidate); validateErr == nil {
					t.Errorf("schema accepted document without required root field %q", field)
				}
			}
		})
	}
}

func TestBenchmarkDesignSchemasRejectOutOfRangeNumbers(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	_, design, inventory := representativeDesignSchemaValues()
	design.Randomization.Seed = maxJSONSafeInteger + 1
	content, err := json.Marshal(design)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-design.schema.json", content); err == nil {
		t.Fatal("design schema accepted a randomization seed outside the JSON-safe range")
	}

	_, design, _ = representativeDesignSchemaValues()
	design.SampleSize.FixedUnits = MaximumUnits + 1
	content, err = json.Marshal(design)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-design.schema.json", content); err == nil {
		t.Fatal("design schema accepted a fixed-unit population above the supported maximum")
	}

	inventory.Files[0].Mode = 0o600
	content, err = json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-design-bundle-inventory.schema.json", content); err == nil {
		t.Fatal("bundle schema accepted a non-normalized file mode")
	}
}

func representativeDesignSchemaValues() (NoiseProfile, Design, BundleInventory) {
	digest := "sha256:" + strings.Repeat("a", 64)
	population := Population{
		Benchmark: "pgbench/calibration", Subject: "same-subject", Runtime: "native",
		ComparisonKeyDigest: digest, PrimaryMetric: "pgbench.tps", Direction: "higher",
		QualificationPolicyDigest: digest, StorageLabel: "postgres-data", ClientPlacement: "same-host",
		EffectiveSettingsNames: []string{"shared_buffers"},
	}
	units := make([]NoiseUnit, MinimumUnits)
	for index := range units {
		value := float64(index+1) / 10
		units[index] = NoiseUnit{Unit: index + 1, ABEffectPct: value, BAEffectPct: -value, CenterEffectPct: 0}
	}
	profile := NoiseProfile{
		SchemaVersion: NoiseProfileSchemaVersion, ArtifactType: NoiseProfileArtifactType,
		EstimatorVersion: NoiseEstimatorVersion, ProfileID: "aa-schema-calibration",
		Calibration: CalibrationRef{
			RunID: "aa-schema-calibration", RunRef: "runs/benchmark-aa/aa-schema-calibration",
			ResultFileDigest: digest, ResultDigest: digest, ProtocolFileDigest: digest,
			ProtocolDigest: digest, SourceClosureTreeDigest: digest,
		},
		Population: population,
		Units:      units,
		Estimate: NoiseEstimate{
			UnitDefinition: UnitDefinition, CenterMethod: UnitCenterMethod, ScaleMethod: NoiseScaleMethod,
			UnitsN: MinimumUnits, MeanEffectPct: 0, MedianEffectPct: 0, SampleStddevPct: 0,
			MADPct: 0, RobustSigmaPct: 0, ConservativeScalePct: 0,
		},
		AADiagnostics: AADiagnostics{
			MedianEffectPct: 0, CILowPct: -1, CIHighPct: 1, CIWidthPct: 2,
			DispersionMADPct: 0.2, OrderEffectPct: 0, TimeTrendPctPerBlock: 0,
			Missingness: benchmarkaa.MissingnessDiagnostics{PlannedBlocks: 2 * MinimumUnits, CompleteBlocks: 2 * MinimumUnits},
		},
		Conclusion: NoiseProfileConclusion, Digest: digest,
	}
	design := Design{
		SchemaVersion: DesignSchemaVersion, ArtifactType: DesignArtifactType, DesignVersion: DesignVersion,
		DesignID: "design-schema-test", NoiseProfile: FileRef{Path: "noise-profile.json", Digest: digest, Size: 1, SemanticDigest: digest},
		Population: population,
		Effect: EffectPlan{
			Scale: EffectScale, Target: EffectTarget, MinimumDetectableEffectPct: 5,
			PracticalRegressionThresholdPct: 2, BoundarySeparationPct: 3,
		},
		SampleSize: SampleSizePlan{
			Method: SampleSizeMethod, PlanningAssumption: PlanningAssumption,
			ConfidenceLevel: 0.95, PowerTarget: 0.8, ConfidenceZ: 1.959963984540054,
			PowerZ: 0.8416212335729143, CalibrationScalePct: 1, MinimumNoiseScalePct: 1,
			EffectiveBaseScalePct: 1, MedianEfficiencyFactor: medianEfficiencyFactor,
			EffectiveSigmaPct: medianEfficiencyFactor, MinimumUnits: MinimumUnits, MaximumUnits: MaximumUnits,
			RawUnits: 2, FixedUnits: MinimumUnits, FixedBlocks: 2 * MinimumUnits, RequiredValidUnits: MinimumUnits,
		},
		Randomization:   RandomizationPlan{Algorithm: RandomizationAlgorithm, Seed: 7},
		Analysis:        AnalysisPlan{Method: AnalysisMethod, BootstrapResamples: minimumBootstrapResamples, ConfidenceLevel: 0.95, Seed: 11},
		ExclusionPolicy: ExclusionPolicy, StoppingRule: StoppingRule, CalibrationUse: CalibrationUse,
		CalibrationOutcomeReuseAllowed: false, PostObservationExtensionAllowed: false,
		Conclusion: DesignConclusion, Digest: digest,
	}
	inventory := BundleInventory{
		SchemaVersion: BundleSchemaVersion, ArtifactType: BundleArtifactType,
		DesignID: "design-schema-test", DesignRef: "runs/benchmark-design/design-schema-test",
		DesignFileDigest: digest, DesignDigest: digest, NoiseProfileFileDigest: digest, NoiseProfileDigest: digest,
		CalibrationRunRef: "runs/benchmark-aa/aa-schema-calibration", CalibrationResultFileDigest: digest,
		ArmARef: "runs/benchmarks/aa-schema-calibration-a", ArmAResultDigest: digest,
		ArmBRef: "runs/benchmarks/aa-schema-calibration-b", ArmBResultDigest: digest,
		LinkedRunCount: 2 * MinimumUnits, FileCount: 1, DirectoryCount: 1, TotalSizeBytes: 1,
		TreeDigest:  digest,
		Files:       []artifactbundle.File{{Path: "runs/benchmark-design/design-schema-test/design.json", Size: 1, Digest: digest, Mode: artifactbundle.FileMode}},
		Directories: []artifactbundle.Directory{{Path: "runs", Mode: uint32(artifactbundle.DirectoryMode)}},
	}
	return profile, design, inventory
}

func loadDesignSchema(t *testing.T, name string) (designSchemaDocument, any) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "schemas", name))
	if err != nil {
		t.Fatal(err)
	}
	var document designSchemaDocument
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(content, &value); err != nil {
		t.Fatal(err)
	}
	return document, value
}

func designDefinition(t *testing.T, document designSchemaDocument, name string) designSchemaNode {
	t.Helper()
	raw, exists := document.Defs[name]
	if !exists {
		t.Fatalf("missing $defs/%s", name)
	}
	var node designSchemaNode
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatalf("decode $defs/%s: %v", name, err)
	}
	return node
}

func assertDesignClosedFields(t *testing.T, path string, schema designSchemaNode, goType reflect.Type) {
	t.Helper()
	if schema.AdditionalProperties == nil || *schema.AdditionalProperties {
		t.Errorf("%s is not closed with additionalProperties:false", path)
	}
	fields := make(map[string]bool, goType.NumField())
	for index := 0; index < goType.NumField(); index++ {
		field := goType.Field(index)
		parts := strings.Split(field.Tag.Get("json"), ",")
		name := parts[0]
		if name == "-" {
			continue
		}
		if name == "" {
			name = field.Name
		}
		required := true
		for _, option := range parts[1:] {
			if option == "omitempty" {
				required = false
			}
		}
		fields[name] = required
		if _, exists := schema.Properties[name]; !exists {
			t.Errorf("%s is missing Go JSON field %q", path, name)
		}
		if designContains(schema.Required, name) != required {
			t.Errorf("%s required state for %q does not match Go tag", path, name)
		}
	}
	for name := range schema.Properties {
		if _, exists := fields[name]; !exists {
			t.Errorf("%s property %q has no Go JSON field", path, name)
		}
	}
	for _, name := range schema.Required {
		if _, exists := schema.Properties[name]; !exists {
			t.Errorf("%s requires undefined property %q", path, name)
		}
	}
}

func designPropertyConst(t *testing.T, properties map[string]json.RawMessage, name string) string {
	t.Helper()
	var property struct {
		Const string `json:"const"`
	}
	if err := json.Unmarshal(properties[name], &property); err != nil {
		t.Fatal(err)
	}
	return property.Const
}

func walkDesignSchema(t *testing.T, path string, value any) {
	t.Helper()
	switch value := value.(type) {
	case map[string]any:
		if value["type"] == "object" {
			closed, exists := value["additionalProperties"].(bool)
			if !exists || closed {
				t.Errorf("%s typed object is not closed", path)
			}
		}
		for key, child := range value {
			walkDesignSchema(t, path+"/"+key, child)
		}
	case []any:
		for index, child := range value {
			walkDesignSchema(t, path+"/"+string(rune('0'+index)), child)
		}
	}
}

func assertArrayBounds(t *testing.T, raw json.RawMessage, minimum, maximum int) {
	t.Helper()
	var bounds struct {
		MinItems int `json:"minItems"`
		MaxItems int `json:"maxItems"`
	}
	if err := json.Unmarshal(raw, &bounds); err != nil {
		t.Fatal(err)
	}
	if bounds.MinItems != minimum || bounds.MaxItems != maximum {
		t.Fatalf("array bounds = %d..%d, want %d..%d", bounds.MinItems, bounds.MaxItems, minimum, maximum)
	}
}

func assertIntegerBounds(t *testing.T, raw json.RawMessage, minimum, maximum int) {
	t.Helper()
	var bounds struct {
		Minimum int `json:"minimum"`
		Maximum int `json:"maximum"`
	}
	if err := json.Unmarshal(raw, &bounds); err != nil {
		t.Fatal(err)
	}
	if bounds.Minimum != minimum || bounds.Maximum != maximum {
		t.Fatalf("integer bounds = %d..%d, want %d..%d", bounds.Minimum, bounds.Maximum, minimum, maximum)
	}
}

func assertInt64Bounds(t *testing.T, raw json.RawMessage, minimum, maximum int64) {
	t.Helper()
	var bounds struct {
		Minimum int64 `json:"minimum"`
		Maximum int64 `json:"maximum"`
	}
	if err := json.Unmarshal(raw, &bounds); err != nil {
		t.Fatal(err)
	}
	if bounds.Minimum != minimum || bounds.Maximum != maximum {
		t.Fatalf("integer bounds = %d..%d, want %d..%d", bounds.Minimum, bounds.Maximum, minimum, maximum)
	}
}

func assertIntegerConst(t *testing.T, raw json.RawMessage, want int) {
	t.Helper()
	var property struct {
		Const int `json:"const"`
	}
	if err := json.Unmarshal(raw, &property); err != nil {
		t.Fatal(err)
	}
	if property.Const != want {
		t.Fatalf("integer const = %d, want %d", property.Const, want)
	}
}

func assertUintMaximum(t *testing.T, raw json.RawMessage, want uint64) {
	t.Helper()
	var bounds struct {
		Maximum uint64 `json:"maximum"`
	}
	if err := json.Unmarshal(raw, &bounds); err != nil {
		t.Fatal(err)
	}
	if bounds.Maximum != want {
		t.Fatalf("maximum = %d, want %d", bounds.Maximum, want)
	}
}

func assertFloatBounds(t *testing.T, raw json.RawMessage, minimum, maximum float64, exclusiveMinimum, exclusiveMaximum bool) {
	t.Helper()
	var bounds struct {
		Minimum          float64 `json:"minimum"`
		Maximum          float64 `json:"maximum"`
		ExclusiveMinimum float64 `json:"exclusiveMinimum"`
		ExclusiveMaximum float64 `json:"exclusiveMaximum"`
	}
	if err := json.Unmarshal(raw, &bounds); err != nil {
		t.Fatal(err)
	}
	gotMinimum, gotMaximum := bounds.Minimum, bounds.Maximum
	if exclusiveMinimum {
		gotMinimum = bounds.ExclusiveMinimum
	}
	if exclusiveMaximum {
		gotMaximum = bounds.ExclusiveMaximum
	}
	if gotMinimum != minimum || gotMaximum != maximum {
		t.Fatalf("float bounds = %g..%g, want %g..%g", gotMinimum, gotMaximum, minimum, maximum)
	}
}

func validateDesignSchemaValue(t *testing.T, registry *schemavalidation.Registry, schemaName string, value any) {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON(schemaName, content); err != nil {
		t.Fatal(err)
	}
}

func cloneDesignSchemaMap(t *testing.T, value map[string]any) map[string]any {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var clone map[string]any
	if err := json.Unmarshal(content, &clone); err != nil {
		t.Fatal(err)
	}
	return clone
}

func designSchemaNames() []string {
	return []string{
		"benchmark-noise-profile.schema.json",
		"benchmark-noise-profile-v2.schema.json",
		"benchmark-design.schema.json",
		"benchmark-design-v2.schema.json",
		"benchmark-design-v3.schema.json",
		"benchmark-design-bundle-inventory.schema.json",
	}
}

func designContains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
