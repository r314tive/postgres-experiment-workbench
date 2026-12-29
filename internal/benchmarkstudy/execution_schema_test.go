package benchmarkstudy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkpaired"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

const (
	currentProtocolSchema = "benchmark-study-protocol-v2.schema.json"
	currentRunSchema      = "benchmark-study-run-v2.schema.json"
	studyProtocolSchema   = "benchmark-study-protocol.schema.json"
	studyRunSchema        = "benchmark-study-run.schema.json"
	studyExecutionSchema  = "benchmark-study-execution.schema.json"
)

func assertStudyExecutionSchemaFields(t *testing.T, file, definition string, typ reflect.Type) {
	t.Helper()
	doc := readStudySchema(t, file)
	if doc.Schema != schemavalidation.Draft202012 || doc.ID != "https://github.com/r314tive/postgres-experiment-workbench/schemas/"+file {
		t.Fatalf("invalid schema identity: %s", file)
	}
	node := doc.studySchemaNode
	if definition != "" {
		node = studySchemaNode{}
		if err := json.Unmarshal(doc.Defs[definition], &node); err != nil {
			t.Fatal(err)
		}
	}
	if node.Type != "object" || node.AdditionalProperties == nil || *node.AdditionalProperties {
		t.Fatalf("%s/%s is not closed", file, definition)
	}
	var properties, required, actual []string
	for i := 0; i < typ.NumField(); i++ {
		tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")
		if tag[0] == "" || tag[0] == "-" {
			continue
		}
		if file == studyRunSchema && tag[0] == "log_estimate" || file == currentRunSchema && tag[0] == "estimate" {
			continue
		}
		properties = append(properties, tag[0])
		if len(tag) == 1 || tag[1] != "omitempty" {
			required = append(required, tag[0])
		}
	}
	for key := range node.Properties {
		actual = append(actual, key)
	}
	sort.Strings(properties)
	sort.Strings(required)
	sort.Strings(actual)
	sort.Strings(node.Required)
	if !reflect.DeepEqual(properties, actual) || !reflect.DeepEqual(required, node.Required) {
		t.Fatalf("%s/%s properties=%v required=%v; Go properties=%v required=%v", file, definition, actual, node.Required, properties, required)
	}
}

func TestStudyExecutionSchemasTrackGoFields(t *testing.T) {
	for _, item := range []struct {
		file, definition string
		typ              reflect.Type
	}{
		{studyProtocolSchema, "", reflect.TypeOf(Protocol{})},
		{studyProtocolSchema, "snapshot", reflect.TypeOf(artifactbundle.Snapshot{})},
		{studyExecutionSchema, "", reflect.TypeOf(ExecutionJournal{})},
		{studyExecutionSchema, "attempt", reflect.TypeOf(ExecutionAttempt{})},
		{studyRunSchema, "", reflect.TypeOf(Result{})},
		{studyRunSchema, "series_ref", reflect.TypeOf(SeriesRef{})},
		{studyRunSchema, "analysis", reflect.TypeOf(Analysis{})},
		{currentProtocolSchema, "", reflect.TypeOf(Protocol{})},
		{currentRunSchema, "", reflect.TypeOf(Result{})},
		{currentRunSchema, "analysis", reflect.TypeOf(Analysis{})},
		{currentRunSchema, "log_estimate", reflect.TypeOf(LogEstimate{})},
		{currentRunSchema, "log_mean_analysis", reflect.TypeOf(benchmarkdesign.LogMeanAnalysis{})},
		{studyRunSchema, "estimate", reflect.TypeOf(benchmarkdesign.UnitMeanAnalysis{})},
		{studyRunSchema, "missingness", reflect.TypeOf(MissingnessDiagnostics{})},
		{studyRunSchema, "diagnostics", reflect.TypeOf(Diagnostics{})},
		{"benchmark-aa-protocol.schema.json", "qualification_protocol", reflect.TypeOf(QualificationProtocol{})},
		{"benchmark-aa-run.schema.json", "file_ref", reflect.TypeOf(FileRef{})},
		{"benchmark-aa-run.schema.json", "qualification_result", reflect.TypeOf(QualificationResult{})},
		{"benchmark-aa-run.schema.json", "bookend_assessment", reflect.TypeOf(benchmarkqualify.BookendAssessment{})},
		{"benchmark-ab-run.schema.json", "block", reflect.TypeOf(Block{})},
		{"benchmark-ab-run.schema.json", "block_execution", reflect.TypeOf(BlockExecution{})},
		{"benchmark-ab-run.schema.json", "effective_settings_assessment", reflect.TypeOf(benchmarkpaired.EffectiveSettingsAssessment{})},
		{"benchmark-design-bundle-inventory.schema.json", "file", reflect.TypeOf(artifactbundle.File{})},
		{"benchmark-design-bundle-inventory.schema.json", "directory", reflect.TypeOf(artifactbundle.Directory{})},
	} {
		assertStudyExecutionSchemaFields(t, item.file, item.definition, item.typ)
	}
	for file, version := range map[string]string{currentProtocolSchema: ProtocolSchemaVersion, currentRunSchema: RunSchemaVersion, studyProtocolSchema: legacyProtocolSchemaVersion, studyRunSchema: legacyRunSchemaVersion, studyExecutionSchema: ExecutionSchemaVersion} {
		var constant struct {
			Const string `json:"const"`
		}
		if err := json.Unmarshal(readStudySchema(t, file).Properties["schema_version"], &constant); err != nil || constant.Const != version {
			t.Fatalf("%s version differs from Go: %q, %v", file, constant.Const, err)
		}
	}
	for _, item := range []struct{ file, property, ref string }{
		{studyProtocolSchema, "preview", studyPreviewSchemaName},
		{studyProtocolSchema, "analysis", "benchmark-design-v2.schema.json#/$defs/analysis_plan"},
		{studyProtocolSchema, "qualification", "benchmark-aa-protocol.schema.json#/$defs/qualification_protocol"},
		{studyRunSchema, "qualification", "benchmark-aa-run.schema.json#/$defs/qualification_result"},
		{studyRunSchema, "effective_settings", "benchmark-ab-run.schema.json#/$defs/effective_settings_assessment"},
	} {
		var reference struct {
			Ref string `json:"$ref"`
		}
		if err := json.Unmarshal(readStudySchema(t, item.file).Properties[item.property], &reference); err != nil || reference.Ref != item.ref {
			t.Fatalf("%s/%s no longer uses frozen ref %s", item.file, item.property, item.ref)
		}
	}
}

// These fixtures test structural Go-wire contracts only. Source authenticity,
// replay order and numerical derivation require the independent verifier.
func studyExecutionSchemaFixtures() map[string]any {
	digest := "sha256:" + strings.Repeat("a", 64)
	preview := studySchemaPreview(5, 0)
	value := 10.0
	policy := benchmarkqualify.Policy{Strict: true, MinMemoryAvailablePct: &value, MinStorageAvailablePct: &value, MaxLoad1PerCPU: &value, RequiredClocksource: "tsc", RequiredGovernor: "performance", RequiredClientPlacement: "same-host"}
	snapshot := artifactbundle.Snapshot{Files: []artifactbundle.File{{Path: "source/plan.json", Size: 1, Digest: digest, Mode: 0o644}}, Directories: []artifactbundle.Directory{{Path: "source", Mode: 0o755}}}
	p := Protocol{SchemaVersion: legacyProtocolSchemaVersion, RunID: "schema-study", Runtime: "native", Preview: preview, Analysis: benchmarkdesign.AnalysisPlanV2{Method: benchmarkdesign.AnalysisMethodV2, UnitDefinition: benchmarkdesign.UnitDefinition, CenterMethod: benchmarkdesign.UnitCenterMethod, Estimand: benchmarkdesign.EstimandV2, ConfidenceLevel: .95, RegressionCriterion: benchmarkdesign.RegressionCriterionV2}, PlanningAssumption: benchmarkdesign.PlanningAssumptionV2, ExecutionPolicy: ExecutionPolicy, Qualification: QualificationProtocol{Policy: policy, PolicyDigest: digest, StorageLabel: "local-ssd", ClientPlacement: "same-host"}, MaxBookendGapSeconds: 7200, NativeToolchainDigest: digest, Inputs: snapshot, CalibrationSources: snapshot, Digest: digest}
	j := ExecutionJournal{SchemaVersion: ExecutionSchemaVersion, ProtocolDigest: digest, Attempts: []ExecutionAttempt{{Sequence: 1, Block: 1, Position: 1, Role: "baseline", Trial: 1, TrialRunID: "schema-a-1", TrialStatus: "passed", Error: ""}}, TerminalError: "schema-only interrupted prefix"}
	blocks := []Block{}
	for _, unit := range preview.Schedule {
		for _, order := range unit.Orders {
			a, b := 100.0, 90.0+float64(unit.Index)
			effect := b - a
			roles := []string{"baseline", "candidate"}
			if order == "BA" {
				roles[0], roles[1] = roles[1], roles[0]
			}
			block := Block{Number: len(blocks) + 1, Unit: unit.Index, PlannedOrder: order, Status: "passed", Reasons: []string{}, BaselineValue: &a, CandidateValue: &b, EffectPct: &effect, Executions: []BlockExecution{}}
			for index, role := range roles {
				block.Executions = append(block.Executions, BlockExecution{Position: index + 1, Role: role, SeriesRunID: "schema-" + role, Trial: block.Number, TrialRunID: fmt.Sprintf("schema-%s-%d", role, block.Number), Status: "passed", PhaseDigest: digest})
			}
			blocks = append(blocks, block)
		}
	}
	analysis, diagnostics := analyzeLegacyBlocks(blocks, 5, .95, 5)
	ref := func(path string) FileRef { return FileRef{Path: path, Digest: digest, Size: 1} }
	r := Result{SchemaVersion: legacyRunSchemaVersion, RunID: "schema-study", RunDir: ".", Protocol: ref("protocol.json"), Execution: ref("execution.json"), StartedAt: "2026-09-09T00:00:00Z", FinishedAt: "2026-09-09T00:01:00Z", Baseline: SeriesRef{Role: "baseline", RunID: "schema-study-a", Ref: "runs/benchmarks/schema-study-a", ResultDigest: digest}, Candidate: SeriesRef{Role: "candidate", RunID: "schema-study-b", Ref: "runs/benchmarks/schema-study-b", ResultDigest: digest}, SourceClosure: snapshot, SourceTreeDigest: digest, Blocks: blocks, Analysis: analysis, Diagnostics: diagnostics, Qualification: QualificationResult{Before: ref("qualification/before.json"), After: ref("qualification/after.json"), Assessment: benchmarkqualify.BookendAssessment{Status: benchmarkqualify.BookendStatusRecordedPolicyPassed, Reasons: []string{}, BeforeArtifactDigest: digest, AfterArtifactDigest: digest, BeforePolicyDigest: digest, AfterPolicyDigest: digest, BeforeStableHostClassDigest: digest, AfterStableHostClassDigest: digest}}, EffectiveSettings: benchmarkpaired.EffectiveSettingsAssessment{Status: "verified-different", Names: []string{"shared_buffers"}, BaselineServerVersionNum: "170009", CandidateServerVersionNum: "170009", EffectiveDifferences: []string{"shared_buffers"}, Reasons: []string{}}, Status: "completed", Decision: analysis.Decision, Reasons: []string{}, Digest: digest}
	return map[string]any{studyProtocolSchema: p, studyExecutionSchema: j, studyRunSchema: r}
}

func TestStudyExecutionSchemasRejectUnknownMissingNull(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	for name, fixture := range studyExecutionSchemaFixtures() {
		value := studySchemaValue(t, fixture)
		if err := registry.Validate(name, value); err != nil {
			t.Fatalf("valid %s fixture: %v", name, err)
		}
		for _, path := range studySchemaObjectPaths(value, nil) {
			for key := range studySchemaAt(value, path).(map[string]any) {
				for _, kind := range []string{"unknown", "missing", "null"} {
					document := studySchemaValue(t, value)
					object := studySchemaAt(document, path).(map[string]any)
					switch kind {
					case "unknown":
						object["unexpected"] = true
					case "missing":
						delete(object, key)
					case "null":
						object[key] = nil
					}
					if err := registry.Validate(name, document); err == nil {
						t.Fatalf("%s accepts %s %v/%s", name, kind, path, key)
					}
				}
			}
		}
	}
}

func TestStudyExecutionSchemasRejectBoundsAndWrongSemantics(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	fixtures := studyExecutionSchemaFixtures()
	for _, change := range []struct {
		schema string
		path   []any
		value  any
	}{
		{studyProtocolSchema, []any{"run_id"}, strings.Repeat("a", 174)},
		{studyProtocolSchema, []any{"runtime"}, "other"},
		{studyProtocolSchema, []any{"native_toolchain_digest"}, ""},
		{studyProtocolSchema, []any{"planning_assumption"}, "robust"},
		{studyProtocolSchema, []any{"execution_policy"}, "retry-until-complete"},
		{studyProtocolSchema, []any{"max_bookend_gap_seconds"}, 0},
		{studyProtocolSchema, []any{"qualification", "policy", "strict"}, false},
		{studyProtocolSchema, []any{"inputs", "files", 0, "mode"}, 384},
		{studyProtocolSchema, []any{"inputs", "files", 0, "path"}, "../plan.json"},
		{studyProtocolSchema, []any{"calibration_sources", "directories", 0, "mode"}, 448},
		{studyExecutionSchema, []any{"attempts", 0, "sequence"}, 201},
		{studyExecutionSchema, []any{"attempts", 0, "position"}, 3},
		{studyExecutionSchema, []any{"attempts", 0, "trial"}, 101},
		{studyExecutionSchema, []any{"attempts", 0, "role"}, "arm_a"},
		{studyExecutionSchema, []any{"attempts", 0, "trial_status"}, "completed"},
		{studyExecutionSchema, []any{"attempts", 0, "trial_run_id"}, ""},
		{studyRunSchema, []any{"status"}, "passed"},
		{studyRunSchema, []any{"run_id"}, strings.Repeat("a", 174)},
		{studyRunSchema, []any{"decision"}, "no-regression"},
		{studyRunSchema, []any{"decision"}, "inconclusive"},
		{studyRunSchema, []any{"analysis", "method"}, "bootstrap"},
		{studyRunSchema, []any{"analysis", "scope"}, "unconditional"},
		{studyRunSchema, []any{"analysis", "expected_units"}, 51},
		{studyRunSchema, []any{"analysis", "confidence_level"}, .999},
		{studyRunSchema, []any{"analysis", "estimate", "sample_stddev_pct"}, 0},
		{studyRunSchema, []any{"analysis", "estimate", "se_pct"}, -1},
		{studyRunSchema, []any{"blocks", 0, "number"}, 101},
		{studyRunSchema, []any{"blocks", 0, "baseline_value"}, 0},
		{studyRunSchema, []any{"blocks", 0, "status"}, "failed"},
		{studyRunSchema, []any{"diagnostics", "scope"}, "assumptions-validated"},
		{studyRunSchema, []any{"diagnostics", "missingness", "candidate_missing_rate"}, 1.1},
		{studyRunSchema, []any{"diagnostics", "missingness", "role_asymmetry_rate"}, -1.1},
		{studyRunSchema, []any{"qualification", "assessment", "status"}, "unqualified"},
		{studyRunSchema, []any{"effective_settings", "status"}, "equivalent"},
	} {
		document := studySchemaValue(t, fixtures[change.schema])
		path := change.path
		studySchemaAt(document, path[:len(path)-1]).(map[string]any)[path[len(path)-1].(string)] = change.value
		if err := registry.Validate(change.schema, document); err == nil {
			t.Fatalf("%s accepts malformed %v=%v", change.schema, path, change.value)
		}
	}
}

func TestStudyExecutionSchemaIdentityLengthBoundaries(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	fixtures := studyExecutionSchemaFixtures()
	for _, size := range []int{1, 173, 174} {
		id := strings.Repeat("a", size)
		valid := size <= 173
		if benchmarkrun.ValidRunID(id+"-a-t100") != valid || benchmarkrun.ValidRunID(id+"-b-t100") != valid {
			t.Fatalf("study identifier limit no longer fits both derived trial identifiers: %d", size)
		}
		for _, schema := range []string{studyProtocolSchema, studyRunSchema} {
			document := studySchemaValue(t, fixtures[schema]).(map[string]any)
			document["run_id"] = id
			if err := registry.Validate(schema, document); (err == nil) != valid {
				t.Fatalf("%s identifier length %d: valid=%t error=%v", schema, size, valid, err)
			}
		}
	}
	for _, size := range []int{180, 181} {
		valid := size == 180
		id := strings.Repeat("a", size)
		for _, path := range [][]any{{"baseline", "run_id"}, {"blocks", 0, "executions", 0, "trial_run_id"}} {
			document := studySchemaValue(t, fixtures[studyRunSchema])
			studySchemaAt(document, path[:len(path)-1]).(map[string]any)[path[len(path)-1].(string)] = id
			if err := registry.Validate(studyRunSchema, document); (err == nil) != valid {
				t.Fatalf("derived identifier %v length %d: valid=%t error=%v", path, size, valid, err)
			}
		}
	}
}

func TestStudyExecutionSchemasAllowDiagnosticPartialAndLimitClaims(t *testing.T) {
	registry := compileStudyPreviewSchema(t)
	fixtures := studyExecutionSchemaFixtures()
	result := fixtures[studyRunSchema].(Result)
	result.Status, result.Decision, result.Analysis.Decision = "invalid", "inconclusive", "inconclusive"
	result.Analysis.Status = "invalid"
	result.Analysis.Estimate = nil
	result.Analysis.Reasons = []string{"zero observed variance"}
	result.Diagnostics.Status = "partial"
	result.Diagnostics.OrderEffectPct = nil
	result.Diagnostics.TimeTrendPctPerBlock = nil
	result.Diagnostics.UnitTrendPctPerUnit = nil
	result.EffectiveSettings.Status = "invalid"
	result.EffectiveSettings.BaselineServerVersionNum = ""
	result.EffectiveSettings.CandidateServerVersionNum = ""
	if err := registry.Validate(studyRunSchema, studySchemaValue(t, result)); err != nil {
		t.Fatalf("diagnostic omissions: %v", err)
	}
	protocol := fixtures[studyProtocolSchema].(Protocol)
	protocol.Runtime, protocol.Preview.CalibrationPopulation.Runtime, protocol.NativeToolchainDigest = "docker", "docker", ""
	if err := registry.Validate(studyProtocolSchema, studySchemaValue(t, protocol)); err != nil {
		t.Fatalf("docker wire: %v", err)
	}
	journal := fixtures[studyExecutionSchema].(ExecutionJournal)
	journal.Attempts[0].TrialRunID = ""
	journal.Attempts[0].TrialStatus = "invalid"
	journal.Attempts[0].Error = "no retained trial"
	if err := registry.Validate(studyExecutionSchema, studySchemaValue(t, journal)); err != nil {
		t.Fatalf("failed prefix: %v", err)
	}
	// Deliberately stale digests and an invented estimate can be structurally
	// valid. Schema validation must never be reported as independent evidence.
	document := studySchemaValue(t, fixtures[studyRunSchema])
	studySchemaAt(document, []any{"analysis", "estimate"}).(map[string]any)["mean_effect_pct"] = 123.0
	if err := registry.Validate(studyRunSchema, document); err != nil {
		t.Fatalf("schema unexpectedly claims numerical recomputation: %v", err)
	}
}

func TestStudyExecutionSchemasValidateProducedArtifacts(t *testing.T) {
	fixture := newRuntimeFixture(t)
	registry := compileStudyPreviewSchema(t)
	for _, failed := range []bool{false, true} {
		if failed {
			fixture.options.RunID = "schema-failed-study"
			fixture.options.SeriesOptions.RunExperiment = runtimeFailedExperiment
		}
		result, err := fixture.run()
		if !failed && err != nil || failed && (err == nil || result.Status == "completed") {
			t.Fatalf("failed=%t status=%s error=%v", failed, result.Status, err)
		}
		for file, schema := range map[string]string{"protocol.json": currentProtocolSchema, "execution.json": studyExecutionSchema, "result.json": currentRunSchema} {
			content, err := os.ReadFile(filepath.Join(result.ArtifactDir, file))
			if err != nil {
				t.Fatal(err)
			}
			if err := registry.ValidateJSON(schema, content); err != nil {
				t.Fatalf("produced failed=%t %s: %v", failed, file, err)
			}
		}
	}
}
