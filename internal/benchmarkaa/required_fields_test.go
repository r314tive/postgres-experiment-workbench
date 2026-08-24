package benchmarkaa

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestAAVerifierRejectsOmittedRequiredZeroFields(t *testing.T) {
	fixture := produceAARequiredPresenceFixture(t)
	archivePath := filepath.Join(t.TempDir(), "aa-required-presence.tar.gz")
	bundle, err := CreateBundle(fixture.root, fixture.result.ArtifactDir, archivePath, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		path      func(root, runDir string) string
		fields    []string
		wantIssue string
		wantZero  bool
		wantEmpty bool
	}{
		{
			name:      "protocol analysis seed",
			path:      func(_, runDir string) string { return filepath.Join(runDir, "protocol.json") },
			fields:    []string{"analysis", "seed"},
			wantIssue: "$.analysis.seed: required property is missing",
			wantZero:  true,
		},
		{
			name:      "result bootstrap seed",
			path:      func(_, runDir string) string { return filepath.Join(runDir, "result.json") },
			fields:    []string{"diagnostics", "bootstrap_seed"},
			wantIssue: "$.diagnostics.bootstrap_seed: required property is missing",
			wantZero:  true,
		},
		{
			name:      "result zero missingness",
			path:      func(_, runDir string) string { return filepath.Join(runDir, "result.json") },
			fields:    []string{"diagnostics", "missingness", "arm_a_missing_blocks"},
			wantIssue: "$.diagnostics.missingness.arm_a_missing_blocks: required property is missing",
			wantZero:  true,
		},
		{
			name:      "result source closure root count",
			path:      func(_, runDir string) string { return filepath.Join(runDir, "result.json") },
			fields:    []string{"source_closure", "root_count"},
			wantIssue: "$.source_closure.root_count: required property is missing",
		},
		{
			name:      "block empty reasons",
			path:      func(_, runDir string) string { return filepath.Join(runDir, "blocks", "001-ab.json") },
			fields:    []string{"reasons"},
			wantIssue: "$.reasons: required property is missing",
			wantEmpty: true,
		},
		{
			name:      "bundle directory count",
			path:      func(root, _ string) string { return filepath.Join(root, BundleInventoryName) },
			fields:    []string{"directory_count"},
			wantIssue: "$.directory_count: required property is missing",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			extractRoot := t.TempDir()
			extractAABundle(t, archivePath, extractRoot)
			root := filepath.Join(extractRoot, bundle.RootName)
			runDir := filepath.Join(root, "runs", "benchmark-aa", fixture.result.RunID)
			removed := deleteAAJSONProperty(t, test.path(root, runDir), test.fields...)
			if test.wantZero {
				if number, ok := removed.(float64); !ok || number != 0 {
					t.Fatalf("deleted field was not an explicit numeric zero: %#v", removed)
				}
			}
			if test.wantEmpty {
				if values, ok := removed.([]any); !ok || len(values) != 0 {
					t.Fatalf("deleted field was not an explicit empty array: %#v", removed)
				}
			}

			verification, verifyErr := VerifyBundle(root, runDir)
			if verifyErr != nil {
				t.Fatal(verifyErr)
			}
			if verification.IsValid() || !aaReasonContains(verification.Issues, test.wantIssue) {
				t.Fatalf("omitted required field did not fail at the exact-byte parser boundary: %v", verification.Issues)
			}
		})
	}
}

func produceAARequiredPresenceFixture(t *testing.T) aaFixture {
	t.Helper()
	root := t.TempDir()
	writeAACatalog(t, root)
	options := syntheticAAOptions(t)
	options.RunID = "synthetic-aa-required-fields"
	options.Seed = 0
	result, err := Run(root, speccatalog.New(root), "aa/calibration", options)
	if err != nil {
		t.Fatal(err)
	}
	verification, err := Verify(root, result.ArtifactDir)
	if err != nil {
		t.Fatal(err)
	}
	if !verification.IsValid() {
		t.Fatalf("required-field fixture is invalid: %v", verification.Issues)
	}
	return aaFixture{root: root, result: result}
}

func deleteAAJSONProperty(t *testing.T, path string, fields ...string) any {
	t.Helper()
	if len(fields) == 0 {
		t.Fatal("JSON property path is empty")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(content, &root); err != nil {
		t.Fatal(err)
	}
	object := root
	for _, field := range fields[:len(fields)-1] {
		child, ok := object[field].(map[string]any)
		if !ok {
			t.Fatalf("%s: JSON property %s is not an object", path, strings.Join(fields, "."))
		}
		object = child
	}
	name := fields[len(fields)-1]
	removed, exists := object[name]
	if !exists {
		t.Fatalf("%s: required test property %s is already absent", path, strings.Join(fields, "."))
	}
	delete(object, name)
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(fmt.Errorf("rewrite %s without %s: %w", path, strings.Join(fields, "."), err))
	}
	return removed
}
