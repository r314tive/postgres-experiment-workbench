package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestBenchmarkAAShowRejectsUnverifiedCausalResult(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "runs", "benchmark-aa", "forged-aa")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "result.json"), []byte(`{"status":"improved","conclusion":"regressed"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runBenchmark(root, speccatalog.New(root), []string{"aa-show", directory}); err == nil || !strings.Contains(err.Error(), "verification failed") {
		t.Fatalf("aa-show accepted an unverified causal result: %v", err)
	}
}

func TestParseBenchmarkAARunArgsBindsDiagnosticAndQualificationContract(t *testing.T) {
	options, inputs, err := parseBenchmarkAARunArgs([]string{
		"--json", "--runtime", "native", "--run-id", "aa-contract",
		"--native-bindir", "/opt/postgres/bin", "--subject", "unchanged-subject",
		"--arm-a-label", "replicate-a", "--arm-b-label", "replicate-b",
		"--bootstrap-resamples", "2000", "--confidence", "0.99", "--seed", "42",
		"--max-bookend-gap-seconds", "1800", "--storage-path", "/data",
		"--storage-label", "postgres-data", "--client-placement", "separate-host",
		"--strict", "--min-logical-cpus", "4", "--min-memory-available-pct", "20",
		"--min-storage-available-pct", "25", "--max-load-1m-per-cpu", "0.5",
		"--required-clocksource", "tsc", "--required-governor", "performance",
		"--required-client-placement", "separate-host", "pgbench/read-write",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !options.JSON || options.Run.Runtime != "native" || options.Run.RunID != "aa-contract" || options.Run.Subject != "unchanged-subject" || options.Run.ArmALabel != "replicate-a" || options.Run.ArmBLabel != "replicate-b" || options.Run.SeriesOptions.NativeBindir != "/opt/postgres/bin" || options.Run.BootstrapResamples != 2000 || options.Run.ConfidenceLevel != 0.99 || options.Run.Seed != 42 || options.Run.MaxBookendGapSeconds != 1800 {
		t.Fatalf("unexpected A/A options: %#v", options)
	}
	if len(inputs) != 1 || inputs[0] != "pgbench/read-write" {
		t.Fatalf("unexpected A/A inputs: %#v", inputs)
	}
	policy := options.Run.Qualification.Policy
	if !policy.Strict || policy.MinMemoryAvailablePct == nil || *policy.MinMemoryAvailablePct != 20 || policy.MinStorageAvailablePct == nil || *policy.MinStorageAvailablePct != 25 || policy.MaxLoad1PerCPU == nil || *policy.MaxLoad1PerCPU != 0.5 || policy.RequiredClocksource != "tsc" || policy.RequiredGovernor != "performance" || policy.RequiredClientPlacement != "separate-host" {
		t.Fatalf("A/A qualification policy was not bound: %#v", policy)
	}
}

func TestConfigureBenchmarkAARunRuntimePersistsEnvOnlyNativeSelection(t *testing.T) {
	nativeBindir := t.TempDir()
	t.Setenv("PGWORKBENCH_RUNTIME", "native")
	t.Setenv("PGWORKBENCH_NATIVE_BINDIR", nativeBindir)
	t.Setenv("PG_INSTALL_DIR", "")

	parsed, inputs, err := parseBenchmarkAARunArgs([]string{"pgbench/read-only"})
	if err != nil {
		t.Fatal(err)
	}
	if err := configureBenchmarkAARunRuntime(&parsed.Run, benchmarkrun.Options{EngineVersion: "test"}); err != nil {
		t.Fatal(err)
	}
	canonical, err := filepath.EvalSymlinks(nativeBindir)
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 1 || inputs[0] != "pgbench/read-only" || parsed.Run.Runtime != "native" || parsed.Run.SeriesOptions.Runtime != "native" || parsed.Run.SeriesOptions.NativeBindir != canonical || parsed.Run.SeriesOptions.EngineVersion != "test" {
		t.Fatalf("env-only native runtime was not persisted into both option layers: inputs=%#v run=%#v", inputs, parsed.Run)
	}
}

func TestRenderBenchmarkAARunResultSuppressesPreFinalizationResults(t *testing.T) {
	runErr := errors.New("injected pre-finalization failure")
	partialDir := t.TempDir()
	for _, test := range []struct {
		name   string
		result benchmarkaa.Result
	}{
		{name: "existing target", result: benchmarkaa.Result{}},
		{name: "arm start failure", result: benchmarkaa.Result{RunID: "aa-start-failed", ArtifactDir: partialDir}},
	} {
		for _, jsonOutput := range []bool{false, true} {
			t.Run(test.name+"/json="+strconv.FormatBool(jsonOutput), func(t *testing.T) {
				var output bytes.Buffer
				err := renderBenchmarkAARunResult(&output, jsonOutput, test.result, runErr)
				if !errors.Is(err, runErr) {
					t.Fatalf("error = %v, want wrapped run failure", err)
				}
				if output.Len() != 0 {
					t.Fatalf("pre-finalization result was rendered: %q", output.String())
				}
			})
		}
	}
}

func TestRenderBenchmarkAARunResultPreservesFinalizedFailureArtifact(t *testing.T) {
	for _, test := range []struct {
		name       string
		status     string
		jsonOutput bool
	}{
		{name: "plain incomplete", status: "incomplete"},
		{name: "json invalid", status: "invalid", jsonOutput: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := finalizedCLIResult(t, test.status)
			runErr := errors.New("injected terminal run failure")
			var output bytes.Buffer
			err := renderBenchmarkAARunResult(&output, test.jsonOutput, result, runErr)
			if !errors.Is(err, runErr) {
				t.Fatalf("error = %v, want wrapped terminal failure", err)
			}
			if test.jsonOutput {
				var decoded benchmarkaa.Result
				if err := json.Unmarshal(output.Bytes(), &decoded); err != nil {
					t.Fatalf("decode finalized JSON output: %v; output=%q", err, output.String())
				}
				if decoded.RunID != result.RunID || decoded.Status != test.status || decoded.Conclusion != benchmarkaa.DiagnosticConclusion {
					t.Fatalf("finalized JSON result lost terminal state: %#v", decoded)
				}
			} else if !strings.Contains(output.String(), "A/A run: "+result.RunID) || !strings.Contains(output.String(), "Status: "+test.status) {
				t.Fatalf("finalized plain result was not rendered: %q", output.String())
			}
		})
	}
}

func TestRenderBenchmarkAARunResultJoinsWriterAndTerminalErrors(t *testing.T) {
	runErr := errors.New("injected terminal run failure")
	for _, jsonOutput := range []bool{false, true} {
		err := renderBenchmarkAARunResult(evidenceBundleFailingWriter{}, jsonOutput, finalizedCLIResult(t, "invalid"), runErr)
		if !errors.Is(err, runErr) || !strings.Contains(err.Error(), "injected writer failure") {
			t.Fatalf("json=%t joined error = %v", jsonOutput, err)
		}
	}
}

func finalizedCLIResult(t *testing.T, status string) benchmarkaa.Result {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "result.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return benchmarkaa.Result{
		SchemaVersion:    benchmarkaa.RunSchemaVersion,
		ArtifactType:     benchmarkaa.RunArtifactType,
		SchedulerVersion: benchmarkaa.SchedulerVersion,
		RunID:            "aa-cli-finalized",
		Status:           status,
		Conclusion:       benchmarkaa.DiagnosticConclusion,
		Digest:           "sha256:" + strings.Repeat("a", 64),
		ArtifactDir:      directory,
	}
}

func TestParseBenchmarkAAArgsRejectUnsafeAmbiguousAndCausalOptions(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--runtime", "remote"}, "expected docker or native"},
		{[]string{"--run-id", "../escape"}, "invalid A/A"},
		{[]string{"--native-bindir", "relative"}, "clean absolute"},
		{[]string{"--runtime", "docker", "--native-bindir", "/opt/pg/bin"}, "requires --runtime native"},
		{[]string{"--arm-a-label", "same", "--arm-b-label", "same"}, "must be distinct"},
		{[]string{"--arm-a-label", "bad\nlabel"}, "single-line"},
		{[]string{"--confidence", "1"}, "greater than 0.5"},
		{[]string{"--bootstrap-resamples", "10"}, "between 1000"},
		{[]string{"--seed", "9007199254740992"}, "JSON-safe"},
		{[]string{"--max-bookend-gap-seconds", "9007199254740992"}, "JSON-safe"},
		{[]string{"--min-logical-cpus", "9007199254740992"}, "JSON-safe"},
		{[]string{"--strict", "--strict"}, "duplicate option"},
		{[]string{"--regression-threshold-pct", "5"}, "unknown option"},
		{[]string{"--decision", "improved"}, "unknown option"},
	} {
		if _, _, err := parseBenchmarkAARunArgs(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: got %v, want %q", test.args, err, test.want)
		}
	}
	if _, _, err := parseBenchmarkAARunArgs([]string{"--run-id", strings.Repeat("a", 171)}); err != nil {
		t.Fatalf("171-byte A/A run id was rejected: %v", err)
	}
	if _, _, err := parseBenchmarkAARunArgs([]string{"--run-id", strings.Repeat("a", 172)}); err == nil || !strings.Contains(err.Error(), "invalid A/A") {
		t.Fatalf("172-byte A/A run id was accepted: %v", err)
	}
	for _, test := range []struct {
		parse func([]string) error
		args  []string
		want  string
	}{
		{func(args []string) error { _, _, err := parseAAShowArgs(args); return err }, []string{"--json", "--json"}, "duplicate"},
		{func(args []string) error { _, _, err := parseAAShowArgs(args); return err }, []string{"--publish"}, "unknown"},
		{func(args []string) error { _, _, _, err := parseAAVerifyArgs(args); return err }, []string{"--bundle", "--bundle"}, "duplicate"},
		{func(args []string) error { _, _, _, err := parseAAVerifyArgs(args); return err }, []string{"--decision"}, "unknown"},
	} {
		if err := test.parse(test.args); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("args %#v: got %v, want %q", test.args, err, test.want)
		}
	}
}

func TestAALabelCLIUsesJSONSchemaCodePointLength(t *testing.T) {
	for _, value := range []string{strings.Repeat("я", 100), strings.Repeat("界", 128)} {
		if err := validateAALabelOption("--subject", value); err != nil {
			t.Fatalf("valid Unicode label with %d code points was rejected: %v", len([]rune(value)), err)
		}
	}
	for _, value := range []string{strings.Repeat("я", 129), string([]byte{0xff}), "x\x1b[31m"} {
		if err := validateAALabelOption("--subject", value); err == nil {
			t.Fatalf("invalid Unicode label was accepted: code_points=%d bytes=%d", len([]rune(value)), len(value))
		}
	}
}

func TestParseBenchmarkAAStandaloneOptionsAllowDashPrefixedPathsAfterSeparator(t *testing.T) {
	jsonOutput, inputs, err := parseAAShowArgs([]string{"--json", "--", "-relocated-aa"})
	if err != nil || !jsonOutput || len(inputs) != 1 || inputs[0] != "-relocated-aa" {
		t.Fatalf("show parse = json:%t inputs:%#v err:%v", jsonOutput, inputs, err)
	}
	jsonOutput, bundle, inputs, err := parseAAVerifyArgs([]string{"--json", "--bundle", "--", "-relocated-aa"})
	if err != nil || !jsonOutput || !bundle || len(inputs) != 1 || inputs[0] != "-relocated-aa" {
		t.Fatalf("verify parse = json:%t bundle:%t inputs:%#v err:%v", jsonOutput, bundle, inputs, err)
	}
}
