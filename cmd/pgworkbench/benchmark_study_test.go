package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkstudy"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

type studyCLIFixture struct {
	root   string
	design benchmarkdesign.Result
}

type studyCLIPreview struct {
	SchemaVersion string `json:"schema_version"`
	Conclusion    string `json:"conclusion"`
	Design        struct {
		ID         string `json:"id"`
		Digest     string `json:"digest"`
		FileDigest string `json:"file_digest"`
	} `json:"design"`
	Applicability struct {
		SchemaVersion string `json:"schema_version"`
		Digest        string `json:"digest"`
	} `json:"applicability"`
	Baseline   studyCLIArm `json:"baseline"`
	Candidate  studyCLIArm `json:"candidate"`
	SampleSize struct {
		Units              int `json:"units"`
		Blocks             int `json:"blocks"`
		TrialsPerArm       int `json:"trials_per_arm"`
		IndividualRuns     int `json:"individual_runs"`
		RequiredValidUnits int `json:"required_valid_units"`
	} `json:"sample_size"`
	Randomization struct {
		Algorithm string `json:"algorithm"`
		Seed      uint64 `json:"seed"`
	} `json:"randomization"`
	Schedule []struct {
		Index  int       `json:"index"`
		Orders [2]string `json:"orders"`
	} `json:"schedule"`
}

type studyCLIArm struct {
	Spec                string `json:"spec"`
	SpecDigest          string `json:"spec_digest"`
	ProtocolDigest      string `json:"protocol_digest"`
	ComparisonKeyDigest string `json:"comparison_key_digest"`
	PGConfig            string `json:"pg_config"`
	PGConfigDigest      string `json:"pg_config_digest"`
}

func TestBenchmarkStudyPreflightCLIProducesReadOnlyOfflinePreview(t *testing.T) {
	fixture := newStudyCLIFixture(t)
	// The command must succeed without finding or invoking any runtime tools.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("ENV_FILE", filepath.Join(fixture.root, "runtime-must-not-be-loaded.env"))
	studyCLIWrite(t, filepath.Join(fixture.root, "runtime-must-not-be-loaded.env"), []byte("POSTGRES_DB=$(runtime-must-not-execute)\n"), 0o600)
	before := studyCLITree(t, fixture.root)
	args := fixture.args(true)
	output, err := studyCLICapture(t, func() error {
		return runBenchmark(fixture.root, speccatalog.New(fixture.root), args)
	})
	if err != nil {
		t.Fatalf("offline preflight failed: %v; output=%s", err, output)
	}
	var preview studyCLIPreview
	if err := json.Unmarshal([]byte(output), &preview); err != nil {
		t.Fatalf("invalid JSON preview: %v; output=%s", err, output)
	}
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON("benchmark-study-preview.schema.json", []byte(output)); err != nil {
		t.Fatalf("actual preflight output violates its schema: %v", err)
	}
	var bound benchmarkstudy.Preview
	if err := json.Unmarshal([]byte(output), &bound); err != nil {
		t.Fatal(err)
	}
	digest := bound.Digest
	bound.Digest = ""
	canonical, err := json.Marshal(bound)
	if err != nil || evidence.DigestBytes(canonical) != digest {
		t.Fatalf("preview digest does not bind every output field: %v", err)
	}
	bound.Schedule[0].Orders[0], bound.Schedule[0].Orders[1] = bound.Schedule[0].Orders[1], bound.Schedule[0].Orders[0]
	changed, err := json.Marshal(bound)
	if err != nil || evidence.DigestBytes(changed) == digest {
		t.Fatalf("preview digest failed to bind schedule orientation: %v", err)
	}
	if preview.SchemaVersion != "pgworkbench.benchmark-study-preview/v1" || preview.Conclusion != "offline-plan-compatible" {
		t.Fatalf("unexpected preview contract: %+v", preview)
	}
	if preview.Design.ID != fixture.design.Design.ID() || preview.Design.Digest != fixture.design.Design.V2.Digest {
		t.Fatalf("preview lost verified design identity: %+v", preview.Design)
	}
	if preview.Design.FileDigest != evidence.DigestBytes(studyCLIRead(t, filepath.Join(fixture.design.Dir, "design.json"))) {
		t.Fatalf("preview does not bind exact verified design bytes: %+v", preview.Design)
	}
	if preview.Applicability.SchemaVersion != "pgworkbench.benchmark-study-applicability/v1" || !strings.HasPrefix(preview.Applicability.Digest, "sha256:") {
		t.Fatalf("missing versioned applicability identity: %+v", preview.Applicability)
	}
	for _, arm := range []studyCLIArm{preview.Baseline, preview.Candidate} {
		if !strings.HasPrefix(arm.SpecDigest, "sha256:") || !strings.HasPrefix(arm.ProtocolDigest, "sha256:") || !strings.HasPrefix(arm.ComparisonKeyDigest, "sha256:") || !strings.HasPrefix(arm.PGConfigDigest, "sha256:") {
			t.Fatalf("preview omitted source/protocol/config identity: %+v", arm)
		}
		if arm.SpecDigest != evidence.DigestBytes(studyCLIRead(t, filepath.Join(fixture.root, "benchmarks", filepath.FromSlash(arm.Spec)+".env"))) || arm.PGConfigDigest != evidence.DigestBytes(studyCLIRead(t, filepath.Join(fixture.root, "configs", arm.PGConfig, "postgresql.conf"))) {
			t.Fatalf("preview does not bind actual study source bytes: %+v", arm)
		}
	}
	if preview.Baseline.Spec != "study/baseline" || preview.Candidate.Spec != "study/candidate" || preview.Baseline.PGConfig != "default" || preview.Candidate.PGConfig != "candidate" || preview.Baseline.PGConfigDigest == preview.Candidate.PGConfigDigest {
		t.Fatalf("preview lost subject distinction: baseline=%+v candidate=%+v", preview.Baseline, preview.Candidate)
	}
	if preview.Baseline.ProtocolDigest == preview.Candidate.ProtocolDigest || preview.Baseline.ComparisonKeyDigest != preview.Candidate.ComparisonKeyDigest {
		t.Fatal("pg_config-only comparison did not preserve existing protocol/comparison identity semantics")
	}
	n := fixture.design.Design.V2.SampleSize.FixedUnits
	if preview.SampleSize.Units != n || preview.SampleSize.Blocks != 2*n || preview.SampleSize.TrialsPerArm != 2*n || preview.SampleSize.IndividualRuns != 4*n || preview.SampleSize.RequiredValidUnits != n || len(preview.Schedule) != n {
		t.Fatalf("preview lost fixed sample size: %+v; schedule=%d", preview.SampleSize, len(preview.Schedule))
	}
	if preview.Randomization.Algorithm != "balanced-unit-orientation-splitmix64-fisher-yates/v1" || preview.Randomization.Seed != 29 {
		t.Fatalf("preview lost design randomization: %+v", preview.Randomization)
	}
	orientations := map[[2]string]int{}
	for i, unit := range preview.Schedule {
		if unit.Index != i+1 || (unit.Orders != [2]string{"AB", "BA"} && unit.Orders != [2]string{"BA", "AB"}) {
			t.Fatalf("invalid counterbalanced unit at index %d: %+v", i, unit)
		}
		orientations[unit.Orders]++
	}
	difference := orientations[[2]string{"AB", "BA"}] - orientations[[2]string{"BA", "AB"}]
	if difference < -1 || difference > 1 {
		t.Fatalf("unit orientations are not balanced: %+v", orientations)
	}
	repeated, err := studyCLICapture(t, func() error {
		return runBenchmark(fixture.root, speccatalog.New(fixture.root), args)
	})
	if err != nil || repeated != output {
		t.Fatalf("unchanged verified inputs did not reproduce identical JSON: err=%v", err)
	}
	absoluteArgs := append([]string{}, args...)
	for index, arg := range absoluteArgs {
		if arg == fixture.design.Design.ID() {
			absoluteArgs[index] = fixture.design.Dir
		}
	}
	absolute, err := studyCLICapture(t, func() error {
		return runBenchmark(fixture.root, speccatalog.New(fixture.root), absoluteArgs)
	})
	if err != nil || absolute != output {
		t.Fatalf("absolute design directory changed preview identity: err=%v", err)
	}
	plain, err := studyCLICapture(t, func() error {
		return runBenchmark(fixture.root, speccatalog.New(fixture.root), fixture.args(false))
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{fixture.design.Design.ID(), "offline-plan-compatible", "study/baseline", "study/candidate", "AB", "BA"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("human preview omitted %q: %s", want, plain)
		}
	}
	var generic map[string]any
	if err := json.Unmarshal([]byte(output), &generic); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"verdict", "runtime_verdict", "performance_verdict", "achieved_power", "regression_detected"} {
		if _, exists := generic[forbidden]; exists {
			t.Fatalf("offline preview presented a runtime/performance result %q", forbidden)
		}
	}
	if after := studyCLITree(t, fixture.root); !reflect.DeepEqual(before, after) {
		t.Fatal("offline preview changed its input tree or created runtime/artifact outputs")
	}
}

func TestBenchmarkStudyPreflightCLIRejectsConflictingStudySpecs(t *testing.T) {
	for _, test := range []struct {
		name, field, replacement string
		arm                      string
	}{
		{"baseline-trials", "BENCHMARK_TRIALS", "planned+2", "baseline"},
		{"candidate-trials", "BENCHMARK_TRIALS", "planned+2", "candidate"},
		{"minimum-valid", "BENCHMARK_MIN_VALID_TRIALS", "1", "candidate"},
		{"threshold", "BENCHMARK_REGRESSION_THRESHOLD_PCT", "3", "candidate"},
		{"clients", "BENCHMARK_CLIENTS", "3", "candidate"},
		{"workload", "BENCHMARK_WORKLOAD_SPEC", "pgbench/other", "candidate"},
		{"driver", "BENCHMARK_DRIVER", "sysbench", "candidate"},
		{"baseline-subject", "BENCHMARK_PG_CONFIG", "other-default", "baseline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newStudyCLIFixture(t)
			studyCLIWrite(t, filepath.Join(fixture.root, "workloads", "pgbench", "other.env"), []byte("WORKLOAD_NAME=Different_workload\nWORKLOAD_KIND=pgbench\nPGBENCH_MODE=builtin\n"), 0o644)
			studyCLIWrite(t, filepath.Join(fixture.root, "configs", "other-default", "postgresql.conf"), studyCLIRead(t, filepath.Join(fixture.root, "configs", "default", "postgresql.conf")), 0o644)
			path := filepath.Join(fixture.root, "benchmarks", "study", test.arm+".env")
			content := studyCLIRead(t, path)
			replacement := test.replacement
			if replacement == "planned+2" {
				replacement = strconv.Itoa(2*fixture.design.Design.V2.SampleSize.FixedUnits + 2)
			}
			studyCLIWrite(t, path, []byte(studyCLISetValue(t, string(content), test.field, replacement)), 0o644)
			before := studyCLITree(t, fixture.root)
			output, err := studyCLICapture(t, func() error {
				return runBenchmark(fixture.root, speccatalog.New(fixture.root), fixture.args(true))
			})
			if err == nil || strings.Contains(output, "offline-plan-compatible") {
				t.Fatalf("conflicting study spec accepted: err=%v output=%s", err, output)
			}
			if after := studyCLITree(t, fixture.root); !reflect.DeepEqual(before, after) {
				t.Fatal("rejected preflight rewrote conflicting study specs or retained artifacts")
			}
		})
	}
}

func TestBenchmarkStudyPreflightCLIVerifiesCompleteRetainedClosure(t *testing.T) {
	for _, test := range []struct{ name, path string }{
		{"malformed-design", "runs/benchmark-design/study-cli-v3/design.json"},
		{"noise-profile", "runs/benchmark-design/study-cli-v3/noise-profile.json"},
		{"calibration-plan", "runs/benchmarks/legacy-v1-aa-a/plan.json"},
		{"linked-run", "runs/legacy-v1-aa-a-t001/verdict.json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newStudyCLIFixture(t)
			path := filepath.Join(fixture.root, filepath.FromSlash(test.path))
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("closure mutation must target an existing artifact: %v", err)
			}
			studyCLIWrite(t, path, []byte("{\"unsupported\": true}\n"), 0o644)
			output, err := studyCLICapture(t, func() error {
				return runBenchmark(fixture.root, speccatalog.New(fixture.root), fixture.args(true))
			})
			if err == nil || strings.Contains(output, "offline-plan-compatible") {
				t.Fatalf("tampered retained closure accepted: err=%v output=%s", err, output)
			}
		})
	}
}

func TestBenchmarkStudyPreflightCLIRejectsVerifiedLegacyDesign(t *testing.T) {
	fixture := newStudyCLIFixture(t)
	legacy, err := benchmarkdesign.Verify(fixture.root, "legacy-v1-study")
	if err != nil || !legacy.IsValid() {
		t.Fatalf("legacy input must first be genuinely valid: err=%v issues=%v", err, legacy.Issues)
	}
	args := fixture.args(true)
	for index, arg := range args {
		if arg == fixture.design.Design.ID() {
			args[index] = "legacy-v1-study"
		}
	}
	output, err := studyCLICapture(t, func() error {
		return runBenchmark(fixture.root, speccatalog.New(fixture.root), args)
	})
	if err == nil || !strings.Contains(err.Error(), "v3") || strings.Contains(output, "offline-plan-compatible") {
		t.Fatalf("verified v1 design was silently consumed as v3: err=%v output=%s", err, output)
	}
}

func TestBenchmarkStudyPreflightCLIRejectsAmbiguousOptions(t *testing.T) {
	base := []string{"study-preflight", "--design", "missing", "--baseline", "missing", "--candidate", "missing"}
	for _, args := range [][]string{
		{"study-preflight"},
		{"study-preflight", "--design"},
		{"study-preflight", "--design", "missing", "--baseline", "missing"},
		append(append([]string{}, base...), "--json", "--json"),
		append(append([]string{}, base...), "--baseline", "other"),
		append(append([]string{}, base...), "--runtime", "native"),
		append(append([]string{}, base...), "--trials", "10"),
		append(append([]string{}, base...), "extra"),
	} {
		output, err := studyCLICapture(t, func() error {
			root := t.TempDir()
			return runBenchmark(root, speccatalog.New(root), args)
		})
		if err == nil || strings.Contains(err.Error(), "directory not found") || output != "" {
			t.Fatalf("invalid options reached artifact inspection: args=%q err=%v output=%s", args, err, output)
		}
	}
}

func TestBenchmarkStudyPreflightCLIRoutesOutsideCheckout(t *testing.T) {
	fixture := newStudyCLIFixture(t)
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(fixture.root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })
	t.Setenv("PATH", t.TempDir())
	output, err := studyCLICapture(t, func() error { return run(append([]string{"benchmark"}, fixture.args(true)...)) })
	if err != nil || !strings.Contains(output, "offline-plan-compatible") {
		t.Fatalf("standalone artifact directory cannot use offline routing: err=%v output=%s", err, output)
	}
}

func (fixture studyCLIFixture) args(jsonOutput bool) []string {
	args := []string{"study-preflight", "--design", fixture.design.Design.ID(), "--baseline", "study/baseline", "--candidate", "study/candidate"}
	if jsonOutput {
		args = append(args, "--json")
	}
	return args
}

func newStudyCLIFixture(t *testing.T) studyCLIFixture {
	t.Helper()
	// Reuse immutable, pre-v2 evidence, not a current producer/verifier round trip.
	// It contains a full A/A calibration and all 20 linked synthetic runs.
	encoded := studyCLIRead(t, filepath.Join("..", "..", "internal", "benchmarkdesign", "testdata", "legacy-v1-bundle.tar.gz.b64"))
	archive, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(encoded)), ""))
	if err != nil {
		t.Fatal(err)
	}
	if evidence.DigestBytes(archive) != "sha256:2760673dbd3bcfad32fee1495a64b0f61a0195a51e1a2843014aeed38e2de3a3" {
		t.Fatal("immutable calibration fixture changed")
	}
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	zipped, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer zipped.Close()
	tarReader := tar.NewReader(zipped)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.FromSlash(header.Name)
		if !filepath.IsLocal(name) {
			t.Fatalf("unsafe fixture entry: %q", header.Name)
		}
		path := filepath.Join(parent, name)
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, os.FileMode(header.Mode)); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			content, err := io.ReadAll(io.LimitReader(tarReader, 1<<20))
			if err != nil || int64(len(content)) != header.Size {
				t.Fatalf("invalid fixture file %q: %v", header.Name, err)
			}
			studyCLIWrite(t, path, content, os.FileMode(header.Mode))
		default:
			t.Fatalf("unsupported fixture entry type: %q", header.Name)
		}
	}
	root := filepath.Join(parent, "pgworkbench-benchmark-design-legacy-v1-study")
	capsule := filepath.Join(root, "runs", "benchmarks", "legacy-v1-aa-a", "protocol", "capsule")
	if err := filepath.WalkDir(capsule, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(capsule, path)
		if err != nil {
			return err
		}
		studyCLIWrite(t, filepath.Join(root, relative), studyCLIRead(t, path), 0o644)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	design, err := benchmarkdesign.Create(root, "legacy-v1-aa", benchmarkdesign.Options{
		DesignID: "study-cli-v3", MinimumDetectableEffectPct: 5, PracticalRegressionThresholdPct: 2,
		ConfidenceLevel: 0.95, PowerTarget: 0.8, AssumeIndependentNormalCenters: true,
		RandomizationSeed: 29, MinimumNoiseScalePct: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	verified, err := benchmarkdesign.Verify(root, design.Dir)
	if err != nil || !verified.IsValid() || design.Design.V2 == nil || design.Design.V2.SchemaVersion != benchmarkdesign.DesignSchemaVersionV3 {
		t.Fatalf("fixture did not produce fully verified v3 closure: err=%v issues=%v", err, verified.Issues)
	}
	if design.Design.V2.SampleSize.FixedUnits <= 5 {
		t.Fatal("fixture must exercise a study count different from calibration count")
	}
	spec := string(studyCLIRead(t, filepath.Join(root, "benchmarks", "aa", "calibration.env")))
	spec = studyCLISetValue(t, spec, "BENCHMARK_TRIALS", strconv.Itoa(2*design.Design.V2.SampleSize.FixedUnits))
	spec = studyCLISetValue(t, spec, "BENCHMARK_MIN_VALID_TRIALS", strconv.Itoa(2*design.Design.V2.SampleSize.FixedUnits))
	spec = studyCLISetValue(t, spec, "BENCHMARK_REGRESSION_THRESHOLD_PCT", "2")
	studyCLIWrite(t, filepath.Join(root, "benchmarks", "study", "baseline.env"), []byte(spec), 0o644)
	studyCLIWrite(t, filepath.Join(root, "benchmarks", "study", "candidate.env"), []byte(studyCLISetValue(t, spec, "BENCHMARK_PG_CONFIG", "candidate")), 0o644)
	studyCLIWrite(t, filepath.Join(root, "configs", "candidate", "postgresql.conf"), []byte("shared_buffers = '256MB'\n"), 0o644)
	return studyCLIFixture{root: root, design: design}
}

func studyCLISetValue(t *testing.T, content, key, value string) string {
	t.Helper()
	lines := strings.Split(content, "\n")
	for index, line := range lines {
		if strings.HasPrefix(line, key+"=") {
			lines[index] = key + "=" + value
			return strings.Join(lines, "\n")
		}
	}
	t.Fatalf("fixture field %s is missing", key)
	return ""
}

func studyCLICapture(t *testing.T, command func() error) (string, error) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	original := os.Stdout
	os.Stdout = output
	defer func() { os.Stdout = original }()
	commandErr := command()
	if _, err := output.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(output)
	if err != nil {
		t.Fatal(err)
	}
	return string(content), commandErr
}

func studyCLIRead(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func studyCLIWrite(t *testing.T, path string, content []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatal(err)
	}
}

func studyCLITree(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		identity := fmt.Sprint(info.Mode())
		if !entry.IsDir() {
			identity += ":" + evidence.DigestBytes(studyCLIRead(t, path))
		}
		snapshot[path] = identity
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return snapshot
}
