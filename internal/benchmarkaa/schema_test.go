package benchmarkaa

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkcompare"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

type aaSchemaNode struct {
	AdditionalProperties *bool                      `json:"additionalProperties"`
	Required             []string                   `json:"required"`
	Properties           map[string]json.RawMessage `json:"properties"`
}

type aaSchemaDocument struct {
	aaSchemaNode
	Schema string                     `json:"$schema"`
	ID     string                     `json:"$id"`
	Defs   map[string]json.RawMessage `json:"$defs"`
}

func TestAASchemasTrackGoContracts(t *testing.T) {
	tests := []struct {
		file         string
		version      string
		artifactType string
		goType       reflect.Type
		definitions  map[string]reflect.Type
	}{
		{
			file:         "benchmark-aa-protocol.schema.json",
			version:      ProtocolSchemaVersion,
			artifactType: ProtocolArtifactType,
			goType:       reflect.TypeOf(Protocol{}),
			definitions: map[string]reflect.Type{
				"native_toolchain_identity":   reflect.TypeOf(NativeToolchainIdentity{}),
				"subject_identity":            reflect.TypeOf(SubjectIdentity{}),
				"arm_a_protocol":              reflect.TypeOf(ArmProtocol{}),
				"arm_b_protocol":              reflect.TypeOf(ArmProtocol{}),
				"analysis_protocol":           reflect.TypeOf(AnalysisProtocol{}),
				"qualification_protocol":      reflect.TypeOf(QualificationProtocol{}),
				"effective_settings_protocol": reflect.TypeOf(EffectiveSettingsProtocol{}),
			},
		},
		{
			file:         "benchmark-aa-run.schema.json",
			version:      RunSchemaVersion,
			artifactType: RunArtifactType,
			goType:       reflect.TypeOf(Result{}),
			definitions: map[string]reflect.Type{
				"file_ref":                      reflect.TypeOf(FileRef{}),
				"arm_a_series_ref":              reflect.TypeOf(SeriesRef{}),
				"arm_b_series_ref":              reflect.TypeOf(SeriesRef{}),
				"source_closure":                reflect.TypeOf(SourceClosure{}),
				"block_execution":               reflect.TypeOf(BlockExecution{}),
				"block":                         reflect.TypeOf(Block{}),
				"bookend_assessment":            reflect.TypeOf(benchmarkqualify.BookendAssessment{}),
				"qualification_result":          reflect.TypeOf(QualificationResult{}),
				"effective_settings_assessment": reflect.TypeOf(EffectiveSettingsAssessment{}),
				"missingness_diagnostics":       reflect.TypeOf(MissingnessDiagnostics{}),
				"diagnostics":                   reflect.TypeOf(Diagnostics{}),
			},
		},
		{
			file:         "benchmark-aa-bundle-inventory.schema.json",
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
			document, _ := loadAASchema(t, test.file)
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
			assertAAClosedFields(t, "root", document.aaSchemaNode, test.goType)
			if got := aaPropertyConst(t, document.Properties, "schema_version"); got != test.version {
				t.Fatalf("schema version = %q, want %q", got, test.version)
			}
			if got := aaPropertyConst(t, document.Properties, "artifact_type"); got != test.artifactType {
				t.Fatalf("artifact type = %q, want %q", got, test.artifactType)
			}
			for name, goType := range test.definitions {
				var node aaSchemaNode
				raw, exists := document.Defs[name]
				if !exists {
					t.Errorf("missing $defs/%s", name)
					continue
				}
				if err := json.Unmarshal(raw, &node); err != nil {
					t.Fatalf("decode $defs/%s: %v", name, err)
				}
				assertAAClosedFields(t, "$defs/"+name, node, goType)
			}
		})
	}
}

func TestAASchemasCloseEveryTypedObjectAndExcludeOutcomeLanguage(t *testing.T) {
	for _, name := range aaSchemaNames() {
		t.Run(name, func(t *testing.T) {
			_, value := loadAASchema(t, name)
			walkAASchema(t, name, value)
		})
	}
}

func TestAAProtocolSchemaCapsPopulationBeforeAllocation(t *testing.T) {
	document, _ := loadAASchema(t, "benchmark-aa-protocol.schema.json")
	var blocks struct {
		Minimum int `json:"minimum"`
		Maximum int `json:"maximum"`
	}
	if err := json.Unmarshal(document.Properties["blocks_planned"], &blocks); err != nil {
		t.Fatal(err)
	}
	var orders struct {
		MinItems int `json:"minItems"`
		MaxItems int `json:"maxItems"`
	}
	if err := json.Unmarshal(document.Properties["orders"], &orders); err != nil {
		t.Fatal(err)
	}
	if blocks.Minimum != 2*benchmarkcompare.MinimumPairedUnits || blocks.Maximum != maxAAPlannedBlocks || orders.MinItems != blocks.Minimum || orders.MaxItems != maxAAPlannedBlocks {
		t.Fatalf("schema population bounds drifted: blocks=%+v orders=%+v", blocks, orders)
	}
}

func TestAANumericSchemaBoundsMatchRuntime(t *testing.T) {
	protocol, _ := loadAASchema(t, "benchmark-aa-protocol.schema.json")
	var gap struct {
		Maximum uint64 `json:"maximum"`
	}
	if err := json.Unmarshal(protocol.Properties["max_bookend_gap_seconds"], &gap); err != nil {
		t.Fatal(err)
	}
	var analysis aaSchemaNode
	if err := json.Unmarshal(protocol.Defs["analysis_protocol"], &analysis); err != nil {
		t.Fatal(err)
	}
	var seed struct {
		Maximum uint64 `json:"maximum"`
	}
	if err := json.Unmarshal(analysis.Properties["seed"], &seed); err != nil {
		t.Fatal(err)
	}
	var qualification aaSchemaNode
	if err := json.Unmarshal(protocol.Defs["qualification_protocol"], &qualification); err != nil {
		t.Fatal(err)
	}
	var policy struct {
		AllOf []aaSchemaNode `json:"allOf"`
	}
	if err := json.Unmarshal(qualification.Properties["policy"], &policy); err != nil {
		t.Fatal(err)
	}
	var minimumCPUs struct {
		Maximum uint64 `json:"maximum"`
	}
	for _, branch := range policy.AllOf {
		if raw, exists := branch.Properties["min_logical_cpus"]; exists {
			if err := json.Unmarshal(raw, &minimumCPUs); err != nil {
				t.Fatal(err)
			}
		}
	}
	run, _ := loadAASchema(t, "benchmark-aa-run.schema.json")
	var diagnostics aaSchemaNode
	if err := json.Unmarshal(run.Defs["diagnostics"], &diagnostics); err != nil {
		t.Fatal(err)
	}
	var bootstrapSeed struct {
		Maximum uint64 `json:"maximum"`
	}
	if err := json.Unmarshal(diagnostics.Properties["bootstrap_seed"], &bootstrapSeed); err != nil {
		t.Fatal(err)
	}
	if gap.Maximum != maxAAJSONInteger || seed.Maximum != maxAAJSONInteger || minimumCPUs.Maximum != maxAAJSONInteger || bootstrapSeed.Maximum != maxAAJSONInteger {
		t.Fatalf("JSON-safe bounds drifted: gap=%d seed=%d min_logical_cpus=%d bootstrap_seed=%d", gap.Maximum, seed.Maximum, minimumCPUs.Maximum, bootstrapSeed.Maximum)
	}
}

func TestAASourceClosureSchemaBoundsMatchRuntime(t *testing.T) {
	document, _ := loadAASchema(t, "benchmark-aa-run.schema.json")
	var closure aaSchemaNode
	if err := json.Unmarshal(document.Defs["source_closure"], &closure); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		field   string
		minimum int64
		maximum int64
	}{
		{"root_count", 2, int64(maxAASourceClosureRoots)},
		{"file_count", 1, maxAASourceClosureFiles},
		{"directory_count", 2, maxAASourceClosureDirectories},
		{"total_size_bytes", 0, maxAASourceClosureBytes},
	}
	for _, test := range tests {
		var bounds struct {
			Minimum int64 `json:"minimum"`
			Maximum int64 `json:"maximum"`
		}
		if err := json.Unmarshal(closure.Properties[test.field], &bounds); err != nil {
			t.Fatal(err)
		}
		if bounds.Minimum != test.minimum || bounds.Maximum != test.maximum {
			t.Fatalf("source closure %s bounds = %+v, want %d..%d", test.field, bounds, test.minimum, test.maximum)
		}
	}
}

func TestAARunSchemaRequiresCanonicalUTCTimestamps(t *testing.T) {
	document, _ := loadAASchema(t, "benchmark-aa-run.schema.json")
	var timestamp struct {
		Pattern string `json:"pattern"`
	}
	if err := json.Unmarshal(document.Defs["canonical_utc"], &timestamp); err != nil {
		t.Fatal(err)
	}
	pattern, err := regexp.Compile(timestamp.Pattern)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		value string
		valid bool
	}{
		{"2026-08-24T00:00:00Z", true},
		{"2026-08-24T00:00:00.000000001Z", true},
		{"2026-08-24T05:00:00+05:00", false},
		{"2026-08-24T00:00:00.000Z", false},
	} {
		if got := pattern.MatchString(test.value); got != test.valid || canonicalUTC(test.value) != test.valid {
			t.Fatalf("timestamp %q parity: schema=%v runtime=%v want=%v", test.value, got, canonicalUTC(test.value), test.valid)
		}
	}
}

func TestAABundleSchemaBoundsMatchScannerAndLeaveSourceHeadroom(t *testing.T) {
	document, _ := loadAASchema(t, "benchmark-aa-bundle-inventory.schema.json")
	for _, test := range []struct {
		field   string
		maximum int64
	}{
		{"file_count", int64(artifactbundle.MaxFiles)},
		{"directory_count", int64(artifactbundle.MaxDirectories)},
		{"total_size_bytes", artifactbundle.MaxTotalBytes},
	} {
		var bounds struct {
			Maximum int64 `json:"maximum"`
		}
		if err := json.Unmarshal(document.Properties[test.field], &bounds); err != nil {
			t.Fatal(err)
		}
		if bounds.Maximum != test.maximum {
			t.Fatalf("bundle %s maximum = %d, want %d", test.field, bounds.Maximum, test.maximum)
		}
	}
	for _, field := range []string{"files", "directories"} {
		var bounds struct {
			MaxItems int `json:"maxItems"`
		}
		if err := json.Unmarshal(document.Properties[field], &bounds); err != nil {
			t.Fatal(err)
		}
		want := artifactbundle.MaxFiles
		if field == "directories" {
			want = artifactbundle.MaxDirectories
		}
		if bounds.MaxItems != want {
			t.Fatalf("bundle %s maxItems = %d, want %d", field, bounds.MaxItems, want)
		}
	}
	var portable struct {
		MaxLength int `json:"maxLength"`
	}
	if err := json.Unmarshal(document.Defs["portable_path"], &portable); err != nil {
		t.Fatal(err)
	}
	if portable.MaxLength != artifactbundle.MaxPathLength {
		t.Fatalf("bundle path maxLength = %d, want %d", portable.MaxLength, artifactbundle.MaxPathLength)
	}
	if artifactbundle.MaxPathBytes-maxAASourceClosurePathBytes < 1<<20 {
		t.Fatalf("bundle path budget %d leaves insufficient headroom above source closure %d", artifactbundle.MaxPathBytes, maxAASourceClosurePathBytes)
	}
}

func TestAASchemasCapParentRunIDForAllDerivedArtifacts(t *testing.T) {
	tests := []struct {
		file       string
		definition string
	}{
		{file: "benchmark-aa-protocol.schema.json", definition: "aa_run_id"},
		{file: "benchmark-aa-run.schema.json", definition: "aa_run_id"},
		{file: "benchmark-aa-bundle-inventory.schema.json", definition: "run_id"},
	}
	for _, test := range tests {
		t.Run(test.file, func(t *testing.T) {
			document, _ := loadAASchema(t, test.file)
			var property struct {
				Ref string `json:"$ref"`
			}
			if err := json.Unmarshal(document.Properties["run_id"], &property); err != nil {
				t.Fatal(err)
			}
			wantRef := "#/$defs/" + test.definition
			if property.Ref != wantRef {
				t.Fatalf("root run_id ref = %q, want %q", property.Ref, wantRef)
			}
			var bounds struct {
				MaxLength int `json:"maxLength"`
			}
			if err := json.Unmarshal(document.Defs[test.definition], &bounds); err != nil {
				t.Fatal(err)
			}
			if bounds.MaxLength != maxAARunIDLength {
				t.Fatalf("root run_id maxLength = %d, want %d", bounds.MaxLength, maxAARunIDLength)
			}
		})
	}
}

func TestAAProtocolSchemaAndGoAgreeOnUnicodeLabelLength(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	options := aaTestOptions()
	options.Subject = strings.Repeat("я", 128)
	protocol, err := BuildProtocol("aa-unicode-label-schema", "docker", aaTestPlan(t), options)
	if err != nil {
		t.Fatal(err)
	}
	validateAAGoValue(t, registry, "benchmark-aa-protocol.schema.json", protocol)

	protocol.Subject.Subject = strings.Repeat("я", 129)
	protocol.Digest, err = protocolDigest(protocol)
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(protocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-aa-protocol.schema.json", content); err == nil {
		t.Fatal("schema accepted an A/A label longer than 128 Unicode code points")
	}

	protocol.Subject.Subject = "x\uFEFFy"
	protocol.Digest, err = protocolDigest(protocol)
	if err != nil {
		t.Fatal(err)
	}
	validateAAGoValue(t, registry, "benchmark-aa-protocol.schema.json", protocol)
	if err := VerifyProtocol(protocol); err != nil {
		t.Fatalf("runtime rejected schema-valid internal Unicode format code point: %v", err)
	}
	for _, invalid := range []string{"\u0085x", "x\u0085", "\uFEFFx", "x\uFEFF", "x\x1b[31m"} {
		candidate := protocol
		candidate.Subject.Subject = invalid
		candidate.Digest, err = protocolDigest(candidate)
		if err != nil {
			t.Fatal(err)
		}
		content, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.ValidateJSON("benchmark-aa-protocol.schema.json", content); err == nil {
			t.Fatalf("schema accepted edge Unicode whitespace %q", invalid)
		}
		if err := VerifyProtocol(candidate); err == nil {
			t.Fatalf("runtime accepted edge Unicode whitespace %q", invalid)
		}
	}
}

func TestAAPortablePathSchemasMatchRuntime(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	var canonicalPattern string
	for _, name := range aaSchemaNames() {
		document, _ := loadAASchema(t, name)
		var portable struct {
			Pattern string `json:"pattern"`
		}
		if err := json.Unmarshal(document.Defs["portable_path"], &portable); err != nil {
			t.Fatal(err)
		}
		if portable.Pattern == "" {
			t.Fatalf("%s has no portable_path pattern", name)
		}
		if canonicalPattern == "" {
			canonicalPattern = portable.Pattern
		} else if portable.Pattern != canonicalPattern {
			t.Fatalf("%s portable_path pattern drifted", name)
		}
	}

	valid, err := BuildProtocol("aa-portable-path-schema", "docker", aaTestPlan(t), aaTestOptions())
	if err != nil {
		t.Fatal(err)
	}
	unicodePath := valid
	unicodePath.Subject.Benchmark = "a\u2028b"
	unicodePath.Digest, err = protocolDigest(unicodePath)
	if err != nil {
		t.Fatal(err)
	}
	validateAAGoValue(t, registry, "benchmark-aa-protocol.schema.json", unicodePath)
	if err := VerifyProtocol(unicodePath); err != nil {
		t.Fatalf("runtime rejected schema-valid Unicode path: %v", err)
	}
	for _, invalid := range []string{".", "..", "../a", "./a", "a/../b", "a/./b", "a//b", "a/", "a\\b", "a:b", "a\x1fb"} {
		candidate := valid
		candidate.Subject.Benchmark = invalid
		candidate.Digest, err = protocolDigest(candidate)
		if err != nil {
			t.Fatal(err)
		}
		content, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		if err := registry.ValidateJSON("benchmark-aa-protocol.schema.json", content); err == nil {
			t.Fatalf("schema accepted non-portable path %q", invalid)
		}
		if err := VerifyProtocol(candidate); err == nil {
			t.Fatalf("runtime accepted non-portable path %q", invalid)
		}
	}
}

func TestAAToolVersionSchemaAndGoUseCodePointLength(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	options := aaTestOptions()
	options.SeriesOptions.NativeBindir = aaFakeNativeToolchain(t, "schema-toolchain", "19devel")
	protocol, err := BuildProtocol("aa-tool-version-schema", "native", aaTestPlan(t), options)
	if err != nil {
		t.Fatal(err)
	}
	identity := *protocol.Subject.NativeToolchain
	identity.PostgresVersion = strings.Repeat("я", 1024)
	protocol.Subject.NativeToolchain = &identity
	protocol.Digest, err = protocolDigest(protocol)
	if err != nil {
		t.Fatal(err)
	}
	validateAAGoValue(t, registry, "benchmark-aa-protocol.schema.json", protocol)
	if err := VerifyProtocol(protocol); err != nil {
		t.Fatalf("runtime rejected schema-valid Unicode tool version: %v", err)
	}

	identity.PostgresVersion += "я"
	protocol.Digest, err = protocolDigest(protocol)
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(protocol)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-aa-protocol.schema.json", content); err == nil {
		t.Fatal("schema accepted a tool version longer than 1024 code points")
	}
	if err := VerifyProtocol(protocol); err == nil {
		t.Fatal("runtime accepted a tool version longer than 1024 code points")
	}
}

func TestAASchemasValidateRepresentativeGoValues(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}

	digest := "sha256:" + strings.Repeat("a", 64)
	zero := 0.0
	policyValue := 10.0
	protocol := Protocol{
		SchemaVersion:    ProtocolSchemaVersion,
		ArtifactType:     ProtocolArtifactType,
		SchedulerVersion: SchedulerVersion,
		RunID:            "aa-schema-test",
		Runtime:          "docker",
		Subject: SubjectIdentity{
			Benchmark: "benchmarks/pgbench.yaml", Subject: "same-subject",
			ProtocolDigest: digest, PGConfig: "configs/postgresql.conf", PGConfigDigest: digest,
		},
		ArmA:                ArmProtocol{Role: RoleArmA, Label: "replicate-a", SeriesRunID: "aa-schema-test-a"},
		ArmB:                ArmProtocol{Role: RoleArmB, Label: "replicate-b", SeriesRunID: "aa-schema-test-b"},
		ComparisonKeyDigest: digest,
		BlocksPlanned:       10,
		MinValidUnits:       5,
		Orders:              []string{"AB", "BA", "AB", "BA", "AB", "BA", "AB", "BA", "AB", "BA"},
		PrimaryMetric:       "pgbench.tps",
		Direction:           "higher",
		Analysis: AnalysisProtocol{
			AlgorithmVersion:   DiagnosticsVersion,
			BootstrapMethod:    "percentile-cluster-bootstrap-of-block-median",
			BootstrapResamples: 1000,
			ConfidenceLevel:    0.95,
			Seed:               7,
			DispersionMethod:   "median-absolute-deviation-of-complete-block-effects",
			OrderEffectMethod:  "median-ab-minus-median-ba-block-effect",
			TimeTrendMethod:    "least-squares-slope-of-block-center-relative-to-median-center",
		},
		Qualification: QualificationProtocol{
			Policy: benchmarkqualify.Policy{
				Strict:                  true,
				MinMemoryAvailablePct:   &policyValue,
				MinStorageAvailablePct:  &policyValue,
				MaxLoad1PerCPU:          &policyValue,
				RequiredClocksource:     "tsc",
				RequiredGovernor:        "performance",
				RequiredClientPlacement: "same-host",
			},
			PolicyDigest:    digest,
			StorageLabel:    "local-ssd",
			ClientPlacement: "same-host",
		},
		EffectiveSettings: EffectiveSettingsProtocol{
			ParserVersion:           "1.0.0",
			SourcePath:              "artifacts/benchmark/effective-pg-settings.tsv",
			Names:                   []string{"shared_buffers"},
			RequireCrossArmEquality: true,
		},
		MaxBookendGapSeconds: 3600,
		Digest:               digest,
	}
	validateAAGoValue(t, registry, "benchmark-aa-protocol.schema.json", protocol)
	assertAARejectsUnknownRoot(t, registry, "benchmark-aa-protocol.schema.json", protocol, "decision")
	assertAASchemaAndGoRejectFloatOverflow(t, registry, "benchmark-aa-protocol.schema.json", protocol, "max_load_1m_per_cpu")
	maxFinite := math.MaxFloat64
	protocol.Qualification.Policy.MaxLoad1PerCPU = &maxFinite
	validateAAGoValue(t, registry, "benchmark-aa-protocol.schema.json", protocol)

	block := Block{
		Number: 1, Unit: 1, PlannedOrder: "AB", Status: "complete", Reasons: []string{},
		Executions: []BlockExecution{
			{Position: 1, Role: RoleArmA, SeriesRunID: "aa-schema-test-a", Trial: 1, TrialRunID: "aa-schema-test-a-t001", Status: "passed", PhaseDigest: digest},
			{Position: 2, Role: RoleArmB, SeriesRunID: "aa-schema-test-b", Trial: 1, TrialRunID: "aa-schema-test-b-t001", Status: "passed", PhaseDigest: digest},
		},
		ArmAValue: &policyValue, ArmBValue: &policyValue, EffectPct: &zero,
	}
	blocks := make([]Block, 10)
	for index := range blocks {
		current := block
		current.Executions = append([]BlockExecution{}, block.Executions...)
		current.Number = index + 1
		current.Unit = index/2 + 1
		for execution := range current.Executions {
			current.Executions[execution].Trial = index + 1
			current.Executions[execution].TrialRunID = fmt.Sprintf("%s-t%03d", current.Executions[execution].SeriesRunID, index+1)
		}
		if index%2 == 1 {
			current.PlannedOrder = "BA"
			current.Executions[0], current.Executions[1] = current.Executions[1], current.Executions[0]
			current.Executions[0].Position, current.Executions[1].Position = 1, 2
		}
		blocks[index] = current
	}
	result := Result{
		SchemaVersion:    RunSchemaVersion,
		ArtifactType:     RunArtifactType,
		SchedulerVersion: SchedulerVersion,
		RunID:            "aa-schema-test",
		RunDir:           ".",
		ProtocolRef:      FileRef{Path: "protocol.json", Digest: digest, Size: 1},
		StartedAt:        "2026-08-24T00:00:00Z",
		FinishedAt:       "2026-08-24T00:01:00Z",
		ArmA:             SeriesRef{Role: RoleArmA, Label: "replicate-a", RunID: "aa-schema-test-a", Ref: "runs/benchmarks/aa-schema-test-a", ResultDigest: digest},
		ArmB:             SeriesRef{Role: RoleArmB, Label: "replicate-b", RunID: "aa-schema-test-b", Ref: "runs/benchmarks/aa-schema-test-b", ResultDigest: digest},
		SourceClosure: SourceClosure{
			SchemaVersion: SourceClosureVersion, Scope: SourceClosureScope,
			RootCount: 2, FileCount: 1, DirectoryCount: 2, TotalSizeBytes: 1, TreeDigest: digest,
		},
		Blocks: blocks,
		Qualification: QualificationResult{
			Before: FileRef{Path: "qualification/before.json", Digest: digest, Size: 1},
			After:  FileRef{Path: "qualification/after.json", Digest: digest, Size: 1},
			Assessment: benchmarkqualify.BookendAssessment{
				Status:                      benchmarkqualify.BookendStatusRecordedPolicyPassed,
				Reasons:                     []string{},
				BeforeArtifactDigest:        digest,
				AfterArtifactDigest:         digest,
				BeforePolicyDigest:          digest,
				AfterPolicyDigest:           digest,
				BeforeStableHostClassDigest: digest,
				AfterStableHostClassDigest:  digest,
			},
		},
		EffectiveSettings: EffectiveSettingsAssessment{
			Status: "verified-equal", Names: []string{"shared_buffers"},
			ArmAServerVersionNum: "180000", ArmBServerVersionNum: "180000",
			EffectiveDifferences: []string{}, Reasons: []string{},
		},
		Diagnostics: Diagnostics{
			AlgorithmVersion:     DiagnosticsVersion,
			Status:               "complete",
			Design:               "paired-counterbalanced-ab-ba",
			Direction:            "higher",
			BootstrapMethod:      "percentile-cluster-bootstrap-of-block-median",
			BootstrapResamples:   1000,
			BootstrapSeed:        7,
			ConfidenceLevel:      0.95,
			MinUnits:             5,
			TotalUnits:           5,
			UnitsN:               5,
			BlocksN:              10,
			MedianEffectPct:      &zero,
			CILowPct:             &zero,
			CIHighPct:            &zero,
			CIWidthPct:           &zero,
			DispersionMethod:     "median-absolute-deviation-of-complete-block-effects",
			DispersionMADPct:     &zero,
			OrderEffectMethod:    "median-ab-minus-median-ba-block-effect",
			OrderEffectPct:       &zero,
			TimeTrendMethod:      "least-squares-slope-of-block-center-relative-to-median-center",
			TimeTrendPctPerBlock: &zero,
			Missingness:          MissingnessDiagnostics{PlannedBlocks: 10, CompleteBlocks: 10},
			Reasons:              []string{},
		},
		Status:     "completed",
		Conclusion: DiagnosticConclusion,
		Reasons:    []string{},
		Digest:     digest,
	}
	validateAAGoValue(t, registry, "benchmark-aa-run.schema.json", result)
	assertAARejectsUnknownNested(t, registry, "benchmark-aa-run.schema.json", result, "diagnostics", "verdict")
	assertAASchemaAndGoRejectFloatOverflow(t, registry, "benchmark-aa-run.schema.json", result, "effect_pct")
	assertAASchemaAndGoRejectFloatOverflow(t, registry, "benchmark-aa-run.schema.json", result, "ci_width_pct")
	minFinite := -math.MaxFloat64
	result.Blocks[0].ArmAValue = &maxFinite
	result.Blocks[0].ArmBValue = &maxFinite
	result.Blocks[0].EffectPct = &minFinite
	result.Diagnostics.MedianEffectPct = &maxFinite
	result.Diagnostics.CILowPct = &minFinite
	result.Diagnostics.CIHighPct = &maxFinite
	result.Diagnostics.CIWidthPct = &maxFinite
	result.Diagnostics.DispersionMADPct = &maxFinite
	result.Diagnostics.OrderEffectPct = &minFinite
	result.Diagnostics.TimeTrendPctPerBlock = &maxFinite
	validateAAGoValue(t, registry, "benchmark-aa-run.schema.json", result)

	inventory := BundleInventory{
		SchemaVersion:    BundleSchemaVersion,
		ArtifactType:     BundleArtifactType,
		RunID:            "aa-schema-test",
		RunRef:           "runs/benchmark-aa/aa-schema-test",
		RunResultDigest:  digest,
		ArmARef:          "runs/benchmarks/aa-schema-test-a",
		ArmAResultDigest: digest,
		ArmBRef:          "runs/benchmarks/aa-schema-test-b",
		ArmBResultDigest: digest,
		FileCount:        1,
		DirectoryCount:   1,
		TotalSizeBytes:   1,
		TreeDigest:       digest,
		Files:            []artifactbundle.File{{Path: "runs/benchmark-aa/aa-schema-test/result.json", Size: 1, Digest: digest, Mode: artifactbundle.FileMode}},
		Directories:      []artifactbundle.Directory{{Path: "runs", Mode: uint32(artifactbundle.DirectoryMode)}},
	}
	validateAAGoValue(t, registry, "benchmark-aa-bundle-inventory.schema.json", inventory)
}

func assertAASchemaAndGoRejectFloatOverflow(t *testing.T, registry *schemavalidation.Registry, schemaName string, value any, field string) {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	pattern := regexp.MustCompile(`("` + regexp.QuoteMeta(field) + `":)-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?`)
	mutated := pattern.ReplaceAll(content, []byte(`${1}1e400`))
	if string(mutated) == string(content) {
		t.Fatalf("field %q was not found in representative %s JSON", field, schemaName)
	}
	if err := registry.ValidateJSON(schemaName, mutated); err == nil {
		t.Fatalf("%s accepted %s outside the float64 range", schemaName, field)
	}
	target := reflect.New(reflect.TypeOf(value)).Interface()
	if err := json.Unmarshal(mutated, target); err == nil {
		t.Fatalf("Go decoder accepted %s outside the float64 range", field)
	}
}

func TestAABundleSchemaRejectsInvalidFileMode(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	digest := "sha256:" + strings.Repeat("a", 64)
	inventory := BundleInventory{
		SchemaVersion:    BundleSchemaVersion,
		ArtifactType:     BundleArtifactType,
		RunID:            "aa-schema-test",
		RunRef:           "runs/benchmark-aa/aa-schema-test",
		RunResultDigest:  digest,
		ArmARef:          "runs/benchmarks/aa-schema-test-a",
		ArmAResultDigest: digest,
		ArmBRef:          "runs/benchmarks/aa-schema-test-b",
		ArmBResultDigest: digest,
		FileCount:        1,
		DirectoryCount:   1,
		TotalSizeBytes:   1,
		TreeDigest:       digest,
		Files:            []artifactbundle.File{{Path: "result.json", Size: 1, Digest: digest, Mode: 0o600}},
		Directories:      []artifactbundle.Directory{{Path: "runs", Mode: uint32(artifactbundle.DirectoryMode)}},
	}
	content, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-aa-bundle-inventory.schema.json", content); err == nil {
		t.Fatal("bundle schema accepted a non-normalized file mode")
	}
}

func TestAABundleSchemaRejectsInvalidDirectoryMode(t *testing.T) {
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	digest := "sha256:" + strings.Repeat("a", 64)
	inventory := BundleInventory{
		SchemaVersion:    BundleSchemaVersion,
		ArtifactType:     BundleArtifactType,
		RunID:            "aa-schema-test",
		RunRef:           "runs/benchmark-aa/aa-schema-test",
		RunResultDigest:  digest,
		ArmARef:          "runs/benchmarks/aa-schema-test-a",
		ArmAResultDigest: digest,
		ArmBRef:          "runs/benchmarks/aa-schema-test-b",
		ArmBResultDigest: digest,
		FileCount:        1,
		DirectoryCount:   1,
		TotalSizeBytes:   1,
		TreeDigest:       digest,
		Files:            []artifactbundle.File{{Path: "result.json", Size: 1, Digest: digest, Mode: artifactbundle.FileMode}},
		Directories:      []artifactbundle.Directory{{Path: "runs", Mode: 0o700}},
	}
	content, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-aa-bundle-inventory.schema.json", content); err == nil {
		t.Fatal("bundle schema accepted a non-normalized directory mode")
	}
}

func assertAARejectsUnknownRoot(t *testing.T, registry *schemavalidation.Registry, schemaName string, value any, field string) {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	document[field] = "not-allowed"
	if err := registry.Validate(schemaName, document); err == nil {
		t.Fatalf("%s accepted unknown field %q", schemaName, field)
	}
}

func assertAARejectsUnknownNested(t *testing.T, registry *schemavalidation.Registry, schemaName string, value any, objectName, field string) {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	nested, ok := document[objectName].(map[string]any)
	if !ok {
		t.Fatalf("%s.%s is not an object", schemaName, objectName)
	}
	nested[field] = "not-allowed"
	if err := registry.Validate(schemaName, document); err == nil {
		t.Fatalf("%s accepted unknown nested field %q", schemaName, field)
	}
}

func loadAASchema(t *testing.T, name string) (aaSchemaDocument, any) {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("..", "..", "schemas", name))
	if err != nil {
		t.Fatal(err)
	}
	var document aaSchemaDocument
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(content, &value); err != nil {
		t.Fatal(err)
	}
	return document, value
}

func assertAAClosedFields(t *testing.T, path string, schema aaSchemaNode, goType reflect.Type) {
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
		if aaContains(schema.Required, name) != required {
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

func aaPropertyConst(t *testing.T, properties map[string]json.RawMessage, name string) string {
	t.Helper()
	var property struct {
		Const string `json:"const"`
	}
	if err := json.Unmarshal(properties[name], &property); err != nil {
		t.Fatal(err)
	}
	return property.Const
}

func walkAASchema(t *testing.T, path string, value any) {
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
			if aaForbiddenOutcomeToken(key) {
				t.Errorf("%s contains forbidden key %q", path, key)
			}
			walkAASchema(t, path+"/"+key, child)
		}
	case []any:
		for index, child := range value {
			walkAASchema(t, path+"/"+string(rune('0'+index)), child)
		}
	case string:
		if aaForbiddenOutcomeToken(value) {
			t.Errorf("%s contains forbidden value %q", path, value)
		}
	}
}

func aaForbiddenOutcomeToken(value string) bool {
	switch strings.ToLower(value) {
	case "decision", "verdict", "improved", "regressed", "go", "no-go", "no_go":
		return true
	default:
		return false
	}
}

func validateAAGoValue(t *testing.T, registry *schemavalidation.Registry, schemaName string, value any) {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON(schemaName, content); err != nil {
		t.Fatal(err)
	}
}

func aaSchemaNames() []string {
	return []string{
		"benchmark-aa-protocol.schema.json",
		"benchmark-aa-run.schema.json",
		"benchmark-aa-bundle-inventory.schema.json",
	}
}

func aaContains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
