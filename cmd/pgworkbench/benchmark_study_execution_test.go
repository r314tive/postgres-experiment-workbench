package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkstudy"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestStudyRunCLIParsesOnlyRuntimeAndQualificationOverrides(t *testing.T) {
	args := []string{"--design", "design", "--baseline", "study/a", "--candidate", "study/b", "--json", "--runtime", "native", "--native-bindir", "/opt/postgresql/bin", "--run-id", "study-test", "--strict", "--storage-path", "/var/lib/postgres", "--storage-label", "data", "--client-placement", "same-host", "--min-memory-available-pct", "10", "--min-storage-available-pct", "10", "--max-load-1m-per-cpu", "1", "--required-clocksource", "tsc", "--required-governor", "performance", "--required-client-placement", "same-host", "--max-bookend-gap-seconds", "7200"}
	options, err := parseStudyRunArgs(args)
	if err != nil {
		t.Fatal(err)
	}
	if !options.JSON || options.Design != "design" || options.Baseline != "study/a" || options.Candidate != "study/b" || options.Run.Runtime != "native" || options.Run.SeriesOptions.NativeBindir != "/opt/postgresql/bin" || options.Run.MaxBookendGapSeconds != 7200 || !options.Run.Qualification.Policy.Strict || options.Run.Qualification.Policy.RequiredGovernor != "performance" {
		t.Fatalf("lost runtime/qualification declarations: %+v", options)
	}
	base := []string{"--design", "design", "--baseline", "study/a", "--candidate", "study/b"}
	for _, extra := range [][]string{{"--seed", "1"}, {"--randomization-seed", "1"}, {"--confidence", ".95"}, {"--bootstrap-resamples", "1000"}, {"--trials", "10"}, {"--threshold", "5"}, {"--subject", "label"}, {"--subject-dimension", "native_toolchain"}, {"--resume"}, {"extra"}, {"--"}, {"--json", "--json"}, {"--baseline", "other"}, {"--runtime", "unknown"}, {"--runtime", "docker", "--native-bindir", "/opt/postgresql/bin"}, {"--max-bookend-gap-seconds", "0"}, {"--storage-label", ""}, {"--run-id", "../escape"}} {
		t.Run(strings.Join(extra, "_"), func(t *testing.T) {
			if _, err := parseStudyRunArgs(append(append([]string{}, base...), extra...)); err == nil {
				t.Fatal("unsupported/conflicting study option accepted")
			}
		})
	}
	for _, args := range [][]string{nil, {"--design", "x"}, {"--design", "--baseline"}, {"--design", "x", "--baseline", "a", "--candidate"}} {
		if _, err := parseStudyRunArgs(args); err == nil {
			t.Fatal("incomplete options accepted")
		}
	}
}

func TestStudyCLIRejectsInvalidRequestsBeforeRuntime(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"study-run", "--confidence", ".95"}, {"study-verify", "--runtime", "native", "x"}, {"study-verify"}, {"study-verify", "x", "y"}, {"study-verify", "--json", "--json", "x"}} {
		if err := runBenchmark(root, speccatalog.New(root), args); err == nil {
			t.Fatalf("invalid CLI accepted %v", args)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("invalid CLI wrote runtime artifacts: %v %v", entries, err)
	}
}

func TestStudyRunRenderRetainsFailureAndDoesNotPrintPartialAsResult(t *testing.T) {
	var out bytes.Buffer
	sentinel := errors.New("execution failed")
	partial := benchmarkstudy.Result{RunID: "reserved", ArtifactDir: t.TempDir()}
	if err := renderStudyRunResult(&out, true, partial, sentinel); !errors.Is(err, sentinel) || out.Len() != 0 {
		t.Fatalf("partial reservation printed as finalized result: %s %v", out.String(), err)
	}
	r := benchmarkstudy.Result{SchemaVersion: benchmarkstudy.RunSchemaVersion, RunID: "failed", ArtifactDir: t.TempDir(), Status: "incomplete", Decision: "inconclusive"}
	if err := os.WriteFile(filepath.Join(r.ArtifactDir, "result.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := renderStudyRunResult(&out, true, r, sentinel); !errors.Is(err, sentinel) || !strings.Contains(out.String(), `"decision": "inconclusive"`) {
		t.Fatalf("final diagnostic failure lost: %s %v", out.String(), err)
	}
	out.Reset()
	r.Status, r.Decision = "completed", "regressed"
	if err := renderStudyRunResult(&out, true, r, sentinel); !errors.Is(err, sentinel) || out.Len() != 0 {
		t.Fatal("failed final verification printed a completed performance decision")
	}
}

func TestStudyVerifyStandaloneRouting(t *testing.T) {
	root := t.TempDir()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(original) })
	t.Setenv("PATH", t.TempDir())
	args := []string{"benchmark", "study-verify", "--json", "missing-study"}
	// The standalone entry point must route verification without discovering a
	// scenario pack or sourcing a runtime environment in the current directory.
	err = run(args)
	if err == nil || strings.Contains(err.Error(), "scenario pack") || strings.Contains(err.Error(), "repository root") {
		t.Fatalf("study verify was not routed as standalone: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil || !reflect.DeepEqual(entries, []os.DirEntry{}) {
		t.Fatalf("unexpected writes: %v %v", entries, err)
	}
}
