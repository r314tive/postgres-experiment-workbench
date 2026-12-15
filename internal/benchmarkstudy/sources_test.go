package benchmarkstudy

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

func TestReadStudySourcesBindsUnchangedInputsWithoutWriting(t *testing.T) {
	for _, script := range []bool{false, true} {
		t.Run(map[bool]string{false: "builtin", true: "script"}[script], func(t *testing.T) {
			root, plan := studySourceFixture(t, script)
			before := studySourceTree(t, root)
			names, err := readStudySources(root, plan)
			if err != nil || !reflect.DeepEqual(names, []string{"shared_buffers", "work_mem"}) {
				t.Fatalf("unchanged source bytes did not produce assigned names: names=%v err=%v", names, err)
			}
			if after := studySourceTree(t, root); !reflect.DeepEqual(before, after) {
				t.Fatal("source binding changed its input tree")
			}
		})
	}
}

func TestReadStudySourcesRejectsEveryChangedSource(t *testing.T) {
	for _, target := range []string{"spec", "config", "workload", "experiment", "topology", "script"} {
		t.Run(target, func(t *testing.T) {
			root, plan := studySourceFixture(t, true)
			path := map[string]string{
				"spec": plan.SpecPath, "config": plan.PGConfigPath, "workload": plan.WorkloadPath,
				"experiment": plan.ExperimentPath, "topology": plan.TargetTopologyPath,
				"script": filepath.Join(root, filepath.FromSlash(plan.WorkloadScript)),
			}[target]
			// A valid comment still changes the exact source identity.
			studySourceWrite(t, path, append(studySourceRead(t, path), []byte("\n# source replaced\n")...))
			before := studySourceTree(t, root)
			if _, err := readStudySources(root, plan); err == nil || !strings.Contains(err.Error(), "changed since planning") {
				t.Fatalf("changed %s bytes retained old identity: %v", target, err)
			}
			if after := studySourceTree(t, root); !reflect.DeepEqual(before, after) {
				t.Fatal("rejected source binding changed its input tree")
			}
		})
	}
}

func TestReadStudySourcesRejectsNewSpecDigestWithStaleDeclarations(t *testing.T) {
	for _, test := range []struct{ old, new, field string }{
		{"BENCHMARK_TRIALS=10", "BENCHMARK_TRIALS=12", "BENCHMARK_TRIALS"},
		{"BENCHMARK_MIN_VALID_TRIALS=10", "BENCHMARK_MIN_VALID_TRIALS=9", "BENCHMARK_MIN_VALID_TRIALS"},
		{"BENCHMARK_REGRESSION_THRESHOLD_PCT=2", "BENCHMARK_REGRESSION_THRESHOLD_PCT=3", "BENCHMARK_REGRESSION_THRESHOLD_PCT"},
	} {
		t.Run(test.field, func(t *testing.T) {
			root, plan := studySourceFixture(t, false)
			content := studySourceRead(t, plan.SpecPath)
			changed := bytes.Replace(content, []byte(test.old), []byte(test.new), 1)
			if bytes.Equal(content, changed) {
				t.Fatal("test mutation did not change declared field")
			}
			studySourceWrite(t, plan.SpecPath, changed)
			plan.SpecDigest = evidence.DigestBytes(changed)
			// The source digest and old normalized plan are individually well
			// formed; only checking declarations against these exact bytes exposes
			// the mixed snapshot.
			if err := benchmarkplan.VerifyDigests(plan); err != nil {
				t.Fatalf("mixed snapshot must retain a valid old protocol digest: %v", err)
			}
			if _, err := readStudySources(root, plan); err == nil || !strings.Contains(err.Error(), test.field) || !strings.Contains(err.Error(), "declaration") {
				t.Fatalf("mixed source/plan snapshot was not rejected at %s: %v", test.field, err)
			}
		})
	}
}

func TestReadStudySourcesRejectsRedigestedWorkloadDeclarationChanges(t *testing.T) {
	for _, test := range []struct{ name, old, new string }{
		{"mode", "PGBENCH_MODE=custom", "PGBENCH_MODE=select-only"},
		{"script", "PGBENCH_SCRIPT=workloads/pgbench/read.sql", "PGBENCH_SCRIPT=workloads/pgbench/other.sql"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, plan := studySourceFixture(t, true)
			studySourceWrite(t, filepath.Join(root, "workloads", "pgbench", "other.sql"), []byte("SELECT 2;\n"))
			content := studySourceRead(t, plan.WorkloadPath)
			changed := bytes.Replace(content, []byte(test.old), []byte(test.new), 1)
			if bytes.Equal(content, changed) {
				t.Fatal("workload declaration mutation had no effect")
			}
			studySourceWrite(t, plan.WorkloadPath, changed)
			plan.WorkloadDigest = evidence.DigestBytes(changed)
			if _, err := readStudySources(root, plan); err == nil || !strings.Contains(err.Error(), "workload declarations") {
				t.Fatalf("workload %s changed behind old normalized plan: %v", test.name, err)
			}
		})
	}
}

func TestReadStudySourcesRejectsDigestMatchedMalformedSources(t *testing.T) {
	for _, target := range []string{"spec", "workload", "config"} {
		t.Run(target, func(t *testing.T) {
			root, plan := studySourceFixture(t, false)
			var path string
			var digest *string
			content := []byte("not an env assignment\n")
			switch target {
			case "spec":
				path, digest = plan.SpecPath, &plan.SpecDigest
			case "workload":
				path, digest = plan.WorkloadPath, &plan.WorkloadDigest
			case "config":
				path, digest = plan.PGConfigPath, &plan.PGConfigDigest
				content = []byte("not-a-valid-setting = 1\n")
			}
			studySourceWrite(t, path, content)
			*digest = evidence.DigestBytes(content)
			if _, err := readStudySources(root, plan); err == nil {
				t.Fatalf("digest-matched malformed %s source was accepted", target)
			}
		})
	}
}

func TestReadStudySourcesRejectsDigestMatchedEmptyConfig(t *testing.T) {
	root, plan := studySourceFixture(t, false)
	studySourceWrite(t, plan.PGConfigPath, nil)
	plan.PGConfigDigest = evidence.DigestBytes(nil)
	if _, err := readStudySources(root, plan); err == nil || !strings.Contains(err.Error(), "non-empty") {
		t.Fatalf("digest-matched empty PostgreSQL config was accepted: %v", err)
	}
}

func TestReadVerifiedDesignRequiresExactPreviouslyVerifiedBytes(t *testing.T) {
	// This narrow helper test supplies a typed snapshot, not a claimed complete
	// valid artifact. The CLI tests independently exercise full source-closure
	// verification before this final exact-byte reread.
	verified := benchmarkdesign.DesignDocument{V2: &benchmarkdesign.DesignV2{
		SchemaVersion: benchmarkdesign.DesignSchemaVersionV2, DesignID: "snapshot-original",
	}}
	canonical, err := json.MarshalIndent(verified, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	canonical = append(canonical, '\n')
	compact, err := json.Marshal(verified)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		content []byte
		valid   bool
	}{
		{"unchanged", canonical, true},
		{"whitespace-only", append(compact, '\n'), false},
		{"extra-newline", append(append([]byte{}, canonical...), '\n'), false},
		{"changed-field", bytes.Replace(canonical, []byte("snapshot-original"), []byte("snapshot-replaced"), 1), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "design.json")
			studySourceWrite(t, path, test.content)
			read, err := readVerifiedDesign(path, verified)
			if test.valid {
				if err != nil || !bytes.Equal(read, canonical) {
					t.Fatalf("unchanged canonical bytes were not returned intact: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "changed during preflight") {
				t.Fatalf("replacement %s bytes were accepted: %v", test.name, err)
			}
		})
	}
}

func TestReadBoundSourceEnforcesExactBytesAndInclusiveSizeBound(t *testing.T) {
	for _, size := range []int{1, 1 << 20} {
		content := bytes.Repeat([]byte("x"), size)
		path := filepath.Join(t.TempDir(), "source")
		studySourceWrite(t, path, content)
		read, err := readBoundSource(path, evidence.DigestBytes(content))
		if err != nil || !bytes.Equal(read, content) {
			t.Fatalf("exact source of %d bytes failed binding: %v", size, err)
		}
	}
}

func TestReadBoundSourceRejectsUnsafeOrUnboundInputs(t *testing.T) {
	for _, target := range []string{"missing", "directory", "symlink", "oversize", "malformed-digest", "wrong-digest"} {
		t.Run(target, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "source")
			content := []byte("bound source bytes\n")
			digest := evidence.DigestBytes(content)
			switch target {
			case "missing":
			case "directory":
				if err := os.Mkdir(path, 0o755); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				real := filepath.Join(root, "real")
				studySourceWrite(t, real, content)
				if err := os.Symlink(real, path); err != nil {
					t.Fatal(err)
				}
			case "oversize":
				content = bytes.Repeat([]byte("x"), (1<<20)+1)
				digest = evidence.DigestBytes(content)
				studySourceWrite(t, path, content)
			case "malformed-digest":
				studySourceWrite(t, path, content)
				digest = "not-a-digest"
			case "wrong-digest":
				studySourceWrite(t, path, content)
				digest = evidence.DigestBytes([]byte("different bytes"))
			}
			if _, err := readBoundSource(path, digest); err == nil {
				t.Fatalf("unsafe or unbound %s source was accepted", target)
			}
		})
	}
}

func studySourceFixture(t *testing.T, script bool) (string, benchmarkplan.Plan) {
	t.Helper()
	root := t.TempDir()
	studySourceWrite(t, filepath.Join(root, "topologies", "single.env"), []byte("TOPOLOGY_NAME=single\nTOPOLOGY_SERVICES=postgres\n"))
	studySourceWrite(t, filepath.Join(root, "experiments", "benchmarks", "pgbench.env"), []byte("EXPERIMENT_NAME=Source_binding\nEXPERIMENT_TOPOLOGY=single\n"))
	studySourceWrite(t, filepath.Join(root, "configs", "default", "postgresql.conf"), []byte("work_mem = '4MB'\nshared_buffers = '128MB'\n"))
	workload := "WORKLOAD_NAME=Source_binding\nWORKLOAD_KIND=pgbench\nPGBENCH_MODE=builtin\n"
	if script {
		workload = "WORKLOAD_NAME=Source_binding\nWORKLOAD_KIND=pgbench\nPGBENCH_MODE=custom\nPGBENCH_SCRIPT=workloads/pgbench/read.sql\n"
		studySourceWrite(t, filepath.Join(root, "workloads", "pgbench", "read.sql"), []byte("SELECT 1;\n"))
	}
	studySourceWrite(t, filepath.Join(root, "workloads", "pgbench", "read.env"), []byte(workload))
	spec := strings.Join([]string{
		"BENCHMARK_NAME=Source_binding", "BENCHMARK_CLASS=measurement", "BENCHMARK_DRIVER=pgbench",
		"BENCHMARK_EXPERIMENT_SPEC=benchmarks/pgbench", "BENCHMARK_WORKLOAD_SPEC=pgbench/read", "BENCHMARK_PG_CONFIG=default",
		"BENCHMARK_MODE=fixed-time", "BENCHMARK_SCALE=1", "BENCHMARK_CLIENTS=2", "BENCHMARK_THREADS=1",
		"BENCHMARK_WARMUP_SECONDS=0", "BENCHMARK_MEASURE_SECONDS=30", "BENCHMARK_TRIALS=10", "BENCHMARK_MIN_VALID_TRIALS=10",
		"BENCHMARK_RESET_POLICY=rebuild-per-trial", "BENCHMARK_CACHE_REGIME=uncontrolled", "BENCHMARK_STATISTICS_RESET_POLICY=none", "BENCHMARK_STATISTICS_RESET_BOUNDARY=none",
		"BENCHMARK_COLLECTORS='pgbench-driver postgresql-sampler-v1'", "BENCHMARK_COLLECTOR_INTERVAL_SECONDS=1", "BENCHMARK_COLLECTOR_OVERHEAD_MODE=included-unquantified",
		"BENCHMARK_CLIENT_PLACEMENT=same-host", "BENCHMARK_RESOURCE_BUDGET_MODE=unbounded", "BENCHMARK_REGRESSION_THRESHOLD_PCT=2", "",
	}, "\n")
	studySourceWrite(t, filepath.Join(root, "benchmarks", "study.env"), []byte(spec))
	plan, err := benchmarkplan.Build(speccatalog.New(root), "study")
	if err != nil {
		t.Fatal(err)
	}
	return root, plan
}

func studySourceRead(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func studySourceWrite(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

func studySourceTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		identity := entry.Type().String()
		if !entry.IsDir() {
			identity += evidence.DigestBytes(studySourceRead(t, path))
		}
		snapshot[path] = identity
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return snapshot
}
