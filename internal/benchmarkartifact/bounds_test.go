package benchmarkartifact

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadDirectoryEntriesBoundedStopsAfterOverflowProbe(t *testing.T) {
	directory := t.TempDir()
	for index := 0; index < 100; index++ {
		path := filepath.Join(directory, formatTestEntry(index))
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	entries, complete, err := readDirectoryEntriesBounded(directory, 2)
	if err != nil {
		t.Fatal(err)
	}
	if complete {
		t.Fatal("overflowing directory was reported as completely enumerated")
	}
	if len(entries) != 4 {
		t.Fatalf("bounded read retained %d entries, want expected+2 overflow witnesses", len(entries))
	}
}

func TestReadDirectoryEntriesBoundedRetainsExactSingleExtraCount(t *testing.T) {
	directory := t.TempDir()
	for index := 0; index < 3; index++ {
		path := filepath.Join(directory, formatTestEntry(index))
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	entries, complete, err := readDirectoryEntriesBounded(directory, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !complete || len(entries) != 3 {
		t.Fatalf("single-extra directory result = complete:%t entries:%d, want true/3", complete, len(entries))
	}
}

func TestVerifyRejectsOversizedPhaseJournalMirror(t *testing.T) {
	root, seriesDir, _, _, _ := writeArtifactFixture(t)
	mirror := filepath.Join(seriesDir, "driver-logs", "trial-001-phases.tsv")
	if err := os.WriteFile(mirror, make([]byte, maxPhaseJournalBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	verification, err := Verify(root, seriesDir)
	if err != nil {
		t.Fatal(err)
	}
	if verification.IsValid() || !containsArtifactIssue(verification.Issues, "phase series mirror cannot be opened") {
		t.Fatalf("oversized phase journal mirror verified: %v", verification.Issues)
	}
}

func TestDecodeStrictBoundedRejectsOversizedMetadataBeforeRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, maxBenchmarkSeriesBytes+1); err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := decodeStrictBounded(path, maxBenchmarkSeriesBytes, &value); err == nil {
		t.Fatal("oversized benchmark metadata was read without a bound error")
	}
}

func TestDecodeStrictBoundedRejectsDuplicateProperties(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, []byte(`{"field":1,"field":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := decodeStrictBounded(path, maxBenchmarkSeriesBytes, &value); err == nil {
		t.Fatal("duplicate benchmark metadata property was accepted")
	}
}

func formatTestEntry(index int) string {
	const digits = "0123456789"
	return string([]byte{'e', digits[index/10], digits[index%10]})
}
