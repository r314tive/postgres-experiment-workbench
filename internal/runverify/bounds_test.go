package runverify

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
)

func TestVerifyRejectsOversizedVerdictJSONBeforeReadingIt(t *testing.T) {
	root := t.TempDir()
	runDir := filepath.Join(root, "runs", "run-a")
	writeValidRun(t, runDir)
	if err := os.Truncate(filepath.Join(runDir, "verdict.json"), maxRunVerdictJSONBytes+1); err != nil {
		t.Fatal(err)
	}

	result, err := Verify(root, runDir)
	if err != nil {
		t.Fatal(err)
	}
	if !hasIssue(result, fmt.Sprintf("verdict.json read failed: JSON file exceeds %d bytes", maxRunVerdictJSONBytes)) {
		t.Fatalf("oversized verdict JSON was not rejected at its read bound: %v", result.Issues)
	}
}

func TestVerifyRejectsOversizedOptionalBundleInventoryBeforeReadingIt(t *testing.T) {
	root := t.TempDir()
	runDir := filepath.Join(root, "runs", "run-a")
	writeValidV1Run(t, runDir, "0")
	writeInventory(t, runDir)
	if err := os.Truncate(filepath.Join(runDir, evidence.BundleInventoryName), maxRunBundleInventoryBytes+1); err != nil {
		t.Fatal(err)
	}

	result, err := Verify(root, runDir)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("%s read failed: JSON file exceeds %d bytes", evidence.BundleInventoryName, maxRunBundleInventoryBytes)
	if !hasIssue(result, want) {
		t.Fatalf("oversized optional inventory was not rejected at its read bound: %v", result.Issues)
	}
}

func TestRunBundleClosureScanStopsAtEntryBounds(t *testing.T) {
	root := t.TempDir()
	for index := 0; index < runBundleReadBatchSize+100; index++ {
		writeFile(t, filepath.Join(root, fmt.Sprintf("entry-%04d", index)), "x")
	}
	limits := runBundleScanLimits{
		maxFiles: 2, maxDirectories: 1, maxEntries: 4, maxPathBytes: 1 << 20, maxTotalBytes: 1 << 20,
	}
	result := Result{}
	if _, err := scanRunBundleClosure(&result, root, evidence.BundleInventoryName, limits); err == nil || !strings.Contains(err.Error(), "limit exceeded") {
		t.Fatalf("overflowing bundle closure scan did not stop at its bound: %v", err)
	}
}

func TestBenchmarkMetricsRejectFileAndLogicalRecordOverflow(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "metrics.csv")
		if err := os.WriteFile(path, []byte("sampled_at,value\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, maxBenchmarkMetricsBytes+1); err != nil {
			t.Fatal(err)
		}
		result := Result{}
		if coverage := checkMetrics(&result, path, true, "", true); coverage != nil {
			t.Fatalf("oversized metrics file produced coverage: %#v", coverage)
		}
		if !hasIssue(result, fmt.Sprintf("metrics.csv exceeds %d bytes", maxBenchmarkMetricsBytes)) {
			t.Fatalf("oversized metrics file was not rejected: %v", result.Issues)
		}
	})

	t.Run("quoted multiline record", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "metrics.csv")
		row := "2026-01-01T00:00:00Z,\"" + strings.Repeat("x\n", int(maxBenchmarkRecordBytes/2)+1) + "\"\n"
		if err := os.WriteFile(path, []byte("sampled_at,value\n"+row), 0o644); err != nil {
			t.Fatal(err)
		}
		result := Result{}
		if coverage := checkMetrics(&result, path, true, "", true); coverage != nil {
			t.Fatalf("oversized logical CSV record produced coverage: %#v", coverage)
		}
		if !hasIssueContaining(result, "CSV record exceeds") {
			t.Fatalf("oversized quoted multiline record was not rejected: %v", result.Issues)
		}
	})
}

func hasIssueContaining(result Result, fragment string) bool {
	for _, issue := range result.Issues {
		if strings.Contains(issue, fragment) {
			return true
		}
	}
	return false
}
