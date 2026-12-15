package benchmarkstudy

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/artifactbundle"
	"github.com/r314tive/postgres-experiment-workbench/internal/schemavalidation"
)

func TestStudyBundleSchemaIsClosedAndMatchesInventory(t *testing.T) {
	const name = "benchmark-study-bundle.schema.json"
	assertStudyExecutionSchemaFields(t, name, "", reflect.TypeOf(BundleInventory{}))
	registry, err := schemavalidation.CompileDir(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	i := studyBundleSchemaFixture(t)
	content, err := json.Marshal(i)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.ValidateJSON(name, content); err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(content, &object); err != nil {
		t.Fatal(err)
	}
	for field := range object {
		for _, null := range []bool{false, true} {
			var mutated map[string]json.RawMessage
			if err := json.Unmarshal(content, &mutated); err != nil {
				t.Fatal(err)
			}
			if null {
				mutated[field] = json.RawMessage("null")
			} else {
				delete(mutated, field)
			}
			value, err := json.Marshal(mutated)
			if err != nil {
				t.Fatal(err)
			}
			if registry.ValidateJSON(name, value) == nil {
				t.Fatalf("accepted missing/null field %s", field)
			}
		}
	}
	for _, test := range []struct {
		field string
		value any
	}{
		{"extra", true}, {"schema_version", "unknown"}, {"run_id", strings.Repeat("a", 174)}, {"study_ref", "../escape"}, {"result_digest", "bad"}, {"file_count", 0}, {"file_count", 26001}, {"directory_count", 2}, {"total_size_bytes", 2199023255553}, {"files", []any{}}, {"directories", []any{}},
	} {
		var mutated map[string]any
		if err := json.Unmarshal(content, &mutated); err != nil {
			t.Fatal(err)
		}
		mutated[test.field] = test.value
		value, err := json.Marshal(mutated)
		if err != nil {
			t.Fatal(err)
		}
		if registry.ValidateJSON(name, value) == nil {
			t.Fatalf("accepted invalid field %s=%v", test.field, test.value)
		}
	}
	// Structural schemas do not equate a digest to its source or assert the
	// total/count arithmetic. The semantic validator closes those boundaries.
	i.FileCount++
	value, _ := json.Marshal(i)
	if err := registry.ValidateJSON(name, value); err != nil {
		t.Fatalf("structural/schema boundary changed: %v", err)
	}
	if err := validateStudyBundleInventory(i); err == nil {
		t.Fatal("inconsistent count passed semantic verifier")
	}
}

func TestStudyBundleInventoryRejectsCoherentUnboundAndUnsafeSources(t *testing.T) {
	for _, mutation := range []func(*BundleInventory){
		func(i *BundleInventory) { i.Files[0].Path = "outside" },
		func(i *BundleInventory) { i.Files[0].Mode = 0o600 },
		func(i *BundleInventory) { i.Directories[0].Mode = 0o700 },
		func(i *BundleInventory) { i.Files[0].Size = -1 },
		func(i *BundleInventory) { i.Files[0].Digest = "bad" },
		func(i *BundleInventory) { i.Files[0].Path = "../escape" },
		func(i *BundleInventory) { i.Files = append(i.Files, i.Files[0]) },
		func(i *BundleInventory) { i.Directories = append(i.Directories, i.Directories[0]) },
		func(i *BundleInventory) { i.RunID = "" },
		func(i *BundleInventory) { i.StudyRef = "runs/benchmark-study/another" },
	} {
		i := studyBundleSchemaFixture(t)
		mutation(&i)
		i.FileCount, i.DirectoryCount = len(i.Files), len(i.Directories)
		i.TreeDigest, _ = artifactbundle.TreeDigest(artifactbundle.Snapshot{Files: i.Files, Directories: i.Directories})
		i.TotalSizeBytes, _ = studyBundleBytes(i.Files)
		if err := validateStudyBundleInventory(i); err == nil {
			t.Fatalf("invalid inventory accepted: %+v", i)
		}
	}
}

func studyBundleSchemaFixture(t *testing.T) BundleInventory {
	t.Helper()
	digest := "sha256:" + strings.Repeat("1", 64)
	i := BundleInventory{SchemaVersion: BundleSchemaVersion, RunID: "study", StudyRef: "runs/benchmark-study/study", ResultFileDigest: digest, ResultDigest: digest, ProtocolFileDigest: digest, ProtocolDigest: digest, Files: []artifactbundle.File{{Path: "runs/benchmark-study/study/result.json", Size: 10, Digest: digest, Mode: 0o644}}, Directories: []artifactbundle.Directory{{Path: "runs", Mode: 0o755}, {Path: "runs/benchmark-study", Mode: 0o755}, {Path: "runs/benchmark-study/study", Mode: 0o755}}, FileCount: 1, DirectoryCount: 3, TotalSizeBytes: 10}
	var err error
	i.TreeDigest, err = artifactbundle.TreeDigest(artifactbundle.Snapshot{Files: i.Files, Directories: i.Directories})
	if err != nil {
		t.Fatal(err)
	}
	if err := validateStudyBundleInventory(i); err != nil {
		t.Fatal(err)
	}
	return i
}
