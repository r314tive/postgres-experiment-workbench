package benchmarkstudy

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

const studyPreviewSchemaName = "benchmark-study-preview.schema.json"

type studySchemaNode struct {
	Type                 string                     `json:"type"`
	AdditionalProperties *bool                      `json:"additionalProperties"`
	Required             []string                   `json:"required"`
	Properties           map[string]json.RawMessage `json:"properties"`
}

type studySchemaDocument struct {
	studySchemaNode
	Schema string                     `json:"$schema"`
	ID     string                     `json:"$id"`
	Defs   map[string]json.RawMessage `json:"$defs"`
}

func readStudySchema(t *testing.T, name string) studySchemaDocument {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "schemas", name))
	if err != nil {
		t.Fatal(err)
	}
	var document studySchemaDocument
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	return document
}

func assertStudySchemaFields(t *testing.T, name string, node studySchemaNode, typ reflect.Type) {
	t.Helper()
	if node.Type != "object" || node.AdditionalProperties == nil || *node.AdditionalProperties {
		t.Fatalf("%s is not a closed object", name)
	}
	var want, got []string
	for i := 0; i < typ.NumField(); i++ {
		tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if tag != "" && tag != "-" {
			want = append(want, tag)
		}
	}
	for property := range node.Properties {
		got = append(got, property)
	}
	sort.Strings(want)
	sort.Strings(got)
	sort.Strings(node.Required)
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(node.Required, want) {
		t.Fatalf("%s fields = %v, required = %v, Go fields = %v", name, got, node.Required, want)
	}
}

func TestStudyPreviewSchemaTracksGoFields(t *testing.T) {
	document := readStudySchema(t, studyPreviewSchemaName)
	if document.Schema != schemavalidation.Draft202012 || document.ID != "https://github.com/r314tive/postgres-experiment-workbench/schemas/"+studyPreviewSchemaName {
		t.Fatalf("unexpected schema identity: %q %q", document.Schema, document.ID)
	}
	assertStudySchemaFields(t, "root", document.studySchemaNode, reflect.TypeOf(Preview{}))
	for name, typ := range map[string]reflect.Type{
		"design_ref": reflect.TypeOf(DesignRef{}), "spec_ref": reflect.TypeOf(SpecRef{}),
		"applicability": reflect.TypeOf(Applicability{}), "sample_size": reflect.TypeOf(SampleSize{}),
		"unit": reflect.TypeOf(Unit{}),
	} {
		var node studySchemaNode
		if err := json.Unmarshal(document.Defs[name], &node); err != nil {
			t.Fatal(err)
		}
		assertStudySchemaFields(t, name, node, typ)
	}
	for property, expected := range map[string]string{
		"schema_version": PreviewSchemaVersion, "conclusion": PreviewConclusion, "subject_dimension": "pg_config",
	} {
		var value struct {
			Const string `json:"const"`
		}
		if err := json.Unmarshal(document.Properties[property], &value); err != nil || value.Const != expected {
			t.Fatalf("%s constant = %q, want %q: %v", property, value.Const, expected, err)
		}
	}
	var applicability studySchemaNode
	if err := json.Unmarshal(document.Defs["applicability"], &applicability); err != nil {
		t.Fatal(err)
	}
	var applicabilityVersion struct {
		Const string `json:"const"`
	}
	if err := json.Unmarshal(applicability.Properties["schema_version"], &applicabilityVersion); err != nil || applicabilityVersion.Const != benchmarkplan.StudyApplicabilitySchemaVersion {
		t.Fatalf("applicability version differs from Go: %+v, %v", applicabilityVersion, err)
	}
	// Imported contracts remain references to the frozen producer definitions,
	// rather than copies that could drift as the preview evolves.
	for _, imported := range []struct {
		property, file, definition string
		typ                        reflect.Type
	}{
		{"calibration", "benchmark-noise-profile.schema.json", "calibration_ref", reflect.TypeOf(benchmarkdesign.CalibrationRef{})},
		{"calibration_population", "benchmark-design-v2.schema.json", "population", reflect.TypeOf(benchmarkdesign.Population{})},
		{"randomization", "benchmark-design-v2.schema.json", "randomization_plan", reflect.TypeOf(benchmarkdesign.RandomizationPlan{})},
	} {
		var ref struct {
			Ref string `json:"$ref"`
		}
		if err := json.Unmarshal(document.Properties[imported.property], &ref); err != nil || ref.Ref != imported.file+"#/$defs/"+imported.definition {
			t.Fatalf("%s is not the frozen producer reference: %+v, %v", imported.property, ref, err)
		}
		source := readStudySchema(t, imported.file)
		var node studySchemaNode
		if err := json.Unmarshal(source.Defs[imported.definition], &node); err != nil {
			t.Fatal(err)
		}
		assertStudySchemaFields(t, imported.property, node, imported.typ)
	}
}

func compileStudyPreviewSchema(t *testing.T) *schemavalidation.Registry {
	t.Helper()
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

// This is a structural Go-wire fixture, not verified evidence. The dedicated
// preflight tests establish source closure, applicability, and exact schedule.
func studySchemaPreview(units int, seed uint64) Preview {
	digest := "sha256:" + strings.Repeat("a", 64)
	spec := SpecRef{Spec: "benchmarks/baseline.env", SpecDigest: digest, ProtocolDigest: digest, ComparisonKeyDigest: digest, PGConfig: "configs/base.conf", PGConfigDigest: digest}
	schedule := make([]Unit, units)
	for i := range schedule {
		orders := [2]string{"AB", "BA"}
		if i%2 != 0 {
			orders = [2]string{"BA", "AB"}
		}
		schedule[i] = Unit{Index: i + 1, Orders: orders}
	}
	return Preview{
		SchemaVersion: PreviewSchemaVersion, Conclusion: PreviewConclusion, SubjectDimension: "pg_config",
		Design: DesignRef{ID: "schema-study", Digest: digest, FileDigest: digest},
		Calibration: benchmarkdesign.CalibrationRef{
			RunID: "schema-calibration", RunRef: "runs/benchmark-aa/schema-calibration", ResultFileDigest: digest,
			ResultDigest: digest, ProtocolFileDigest: digest, ProtocolDigest: digest, SourceClosureTreeDigest: digest,
		},
		CalibrationPopulation: benchmarkdesign.Population{
			Benchmark: "benchmarks/calibration.env", Subject: "calibration", Runtime: "native", ComparisonKeyDigest: digest,
			PrimaryMetric: "pgbench.tps", Direction: "higher", QualificationPolicyDigest: digest, StorageLabel: "local-ssd",
			ClientPlacement: "same-host", EffectiveSettingsNames: []string{"shared_buffers"},
		},
		CalibrationSpec: spec, Applicability: Applicability{SchemaVersion: benchmarkplan.StudyApplicabilitySchemaVersion, Digest: digest},
		Baseline: spec, Candidate: spec,
		SampleSize:                      SampleSize{Units: units, Blocks: 2 * units, TrialsPerArm: 2 * units, IndividualRuns: 4 * units, RequiredValidUnits: units},
		PracticalRegressionThresholdPct: 2, Randomization: benchmarkdesign.RandomizationPlan{Algorithm: ScheduleAlgorithm, Seed: seed},
		Schedule: schedule, EffectiveSettingsNames: []string{"shared_buffers", "work_mem"}, Digest: digest,
	}
}

func studySchemaValue(t *testing.T, value any) any {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		t.Fatal(err)
	}
	return document
}

func studySchemaAt(document any, path []any) any {
	for _, step := range path {
		switch step := step.(type) {
		case string:
			document = document.(map[string]any)[step]
		case int:
			document = document.([]any)[step]
		}
	}
	return document
}

func studySchemaObjectPaths(document any, path []any) [][]any {
	var paths [][]any
	switch value := document.(type) {
	case map[string]any:
		paths = append(paths, append([]any{}, path...))
		for key, child := range value {
			next := append(append([]any{}, path...), key)
			paths = append(paths, studySchemaObjectPaths(child, next)...)
		}
	case []any:
		for index, child := range value {
			next := append(append([]any{}, path...), index)
			paths = append(paths, studySchemaObjectPaths(child, next)...)
		}
	}
	return paths
}

func TestStudyPreviewSchemaAcceptsGoWireBounds(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	for _, units := range []int{5, 6, 49, 50} {
		for _, seed := range []uint64{0, 9007199254740991} {
			preview := studySchemaPreview(units, seed)
			content, err := json.Marshal(preview)
			if err != nil {
				t.Fatal(err)
			}
			if err := registry.ValidateJSON(studyPreviewSchemaName, content); err != nil {
				t.Fatalf("units %d seed %d: %v", units, seed, err)
			}
		}
	}
}

func TestStudyPreviewSchemaRejectsEveryUnknownMissingAndNullField(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	fixture := studySchemaValue(t, studySchemaPreview(5, 0))
	for _, path := range studySchemaObjectPaths(fixture, nil) {
		document := studySchemaValue(t, fixture)
		studySchemaAt(document, path).(map[string]any)["unexpected"] = true
		if err := registry.Validate(studyPreviewSchemaName, document); err == nil {
			t.Fatalf("unknown property at %v accepted", path)
		}
		for key := range studySchemaAt(fixture, path).(map[string]any) {
			for _, mutation := range []string{"missing", "null"} {
				document := studySchemaValue(t, fixture)
				object := studySchemaAt(document, path).(map[string]any)
				if mutation == "missing" {
					delete(object, key)
				} else {
					object[key] = nil
				}
				if err := registry.Validate(studyPreviewSchemaName, document); err == nil {
					t.Fatalf("%s field %v/%s accepted", mutation, path, key)
				}
			}
		}
	}
}

func TestStudyPreviewSchemaRejectsMalformedValues(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	cases := []struct {
		name  string
		path  []any
		field string
		value any
	}{
		{"version", nil, "schema_version", "pgworkbench.benchmark-study-preview/v2"},
		{"runtime_verdict", nil, "conclusion", "PASS"},
		{"wrong_subject", nil, "subject_dimension", "build"},
		{"negative_threshold", nil, "practical_regression_threshold_pct", -1},
		{"unbounded_threshold", nil, "practical_regression_threshold_pct", json.Number("1e309")},
		{"threshold_string", nil, "practical_regression_threshold_pct", "2"},
		{"bad_digest", nil, "digest", "sha256:bad"},
		{"uppercase_digest", nil, "digest", "sha256:" + strings.Repeat("A", 64)},
		{"design_id", []any{"design"}, "id", "../design"},
		{"design_digest", []any{"design"}, "file_digest", strings.Repeat("a", 64)},
		{"calibration_path", []any{"calibration"}, "run_ref", "runs/benchmark-aa/../outside"},
		{"calibration_digest", []any{"calibration"}, "source_closure_tree_digest", ""},
		{"calibration_runtime", []any{"calibration_population"}, "runtime", "kubernetes"},
		{"applicability_version", []any{"applicability"}, "schema_version", "pgworkbench.benchmark-study-applicability/v2"},
		{"empty_spec", []any{"baseline"}, "spec", ""},
		{"empty_config", []any{"candidate"}, "pg_config", ""},
		{"spec_digest", []any{"candidate"}, "comparison_key_digest", "invalid"},
		{"low_units", []any{"sample_size"}, "units", 4},
		{"high_units", []any{"sample_size"}, "units", 51},
		{"fractional_units", []any{"sample_size"}, "units", 5.5},
		{"low_blocks", []any{"sample_size"}, "blocks", 9},
		{"high_blocks", []any{"sample_size"}, "blocks", 102},
		{"odd_blocks", []any{"sample_size"}, "blocks", 11},
		{"odd_trials", []any{"sample_size"}, "trials_per_arm", 11},
		{"low_individual_runs", []any{"sample_size"}, "individual_runs", 16},
		{"high_individual_runs", []any{"sample_size"}, "individual_runs", 204},
		{"incomplete_individual_unit", []any{"sample_size"}, "individual_runs", 22},
		{"required_units", []any{"sample_size"}, "required_valid_units", 0},
		{"algorithm", []any{"randomization"}, "algorithm", "splitmix64"},
		{"unsafe_seed", []any{"randomization"}, "seed", json.Number("9007199254740992")},
		{"negative_seed", []any{"randomization"}, "seed", -1},
		{"fractional_seed", []any{"randomization"}, "seed", 0.5},
		{"string_seed", []any{"randomization"}, "seed", "0"},
		{"empty_schedule", nil, "schedule", []any{}},
		{"short_schedule", nil, "schedule", studySchemaPreview(4, 0).Schedule},
		{"long_schedule", nil, "schedule", studySchemaPreview(51, 0).Schedule},
		{"zero_index", []any{"schedule", 0}, "index", 0},
		{"high_index", []any{"schedule", 0}, "index", 51},
		{"fractional_index", []any{"schedule", 0}, "index", 1.5},
		{"invalid_order", []any{"schedule", 0}, "orders", []string{"AA", "BA"}},
		{"incomplete_counterbalance", []any{"schedule", 0}, "orders", []string{"AB", "AB"}},
		{"short_order", []any{"schedule", 0}, "orders", []string{"AB"}},
		{"long_order", []any{"schedule", 0}, "orders", []string{"AB", "BA", "AB"}},
		{"null_order", []any{"schedule", 0}, "orders", []any{"AB", nil}},
		{"empty_settings", nil, "effective_settings_names", []string{}},
		{"duplicate_settings", nil, "effective_settings_names", []string{"work_mem", "work_mem"}},
		{"invalid_setting", nil, "effective_settings_names", []string{"work mem"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			document := studySchemaValue(t, studySchemaPreview(5, 0))
			studySchemaAt(document, test.path).(map[string]any)[test.field] = test.value
			// Marshal/decode again so structured Go slices become JSON values and
			// very large numeric mutations retain precision for the validator.
			content, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			if err := registry.ValidateJSON(studyPreviewSchemaName, content); err == nil {
				t.Fatalf("malformed %s accepted", test.name)
			}
		})
	}
}

func TestStudyPreviewSchemaCannotReplaceSourceVerification(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	preview := studySchemaPreview(5, 0)
	preview.Digest = "sha256:" + strings.Repeat("b", 64)
	preview.SampleSize.Blocks = 12
	content, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON(studyPreviewSchemaName, content); err != nil {
		t.Fatalf("schema unexpectedly claims to recompute digests or compare fields: %v", err)
	}
	// Passing structural validation deliberately does not establish authenticity,
	// source closure, equality with design counts, or the seeded execution order.
}
