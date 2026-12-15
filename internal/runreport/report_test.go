package runreport

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/metricsplan"
	"github.com/r314tive/postgres-experiment-workbench/internal/querycheck"
)

func TestRenderRun(t *testing.T) {
	root := t.TempDir()
	runDir := filepath.Join(root, "runs", "run-a")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(runDir, "manifest.env"), `run_id=run-a
started_at=2026-01-01T00:00:00Z
experiment_spec_id=smoke
experiment_topology=single
experiment_pg_config=default
profile=smoke
dataset_spec=synthetic/items
workload_spec=sql/smoke-run
background_specs=profile/locks-blocker
`)
	writeFile(t, filepath.Join(runDir, "verdict.env"), `status=passed
message=experiment passed
finished_at=2026-01-01T00:00:02Z
workload_exit=0
assert_exit=0
scan_exit=0
`)
	writeFile(t, filepath.Join(runDir, "metrics.csv"), `sampled_at,database_name,active_sessions,waiting_sessions,lock_waiting_sessions,blocked_sessions,locks_total,locks_waiting,xact_commit,xact_rollback,blks_read,blks_hit,tup_inserted,tup_updated,tup_deleted,deadlocks,temp_files,temp_bytes,wal_records,wal_fpi,wal_bytes
t0,db,1,0,0,0,5,0,10,0,1,100,10,0,0,0,0,0,10,0,100
t1,db,2,1,1,1,8,1,15,0,2,150,40,1,0,0,1,20,20,0,250
`)

	var out bytes.Buffer
	if err := RenderRun(root, "run-a", &out); err != nil {
		t.Fatal(err)
	}

	rendered := out.String()
	for _, want := range []string{
		"# Experiment Run Report",
		"| Status | `passed` |",
		"| Dataset | `synthetic/items` |",
		"| Background workloads | `profile/locks-blocker` |",
		"| Workload exit | `0` |",
		"All recorded exit codes are zero.",
		"Samples: `2`",
		"| `wal_bytes` | `100` | `250` | `150` | `100` | `250` |",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered output missing %q:\n%s", want, rendered)
		}
	}
}

func TestRenderRunIncompleteChecks(t *testing.T) {
	run := t.TempDir()
	writeFile(t, filepath.Join(run, "manifest.env"), "runtime=native\npostgres_server_major=17\ndataset_spec=\"\"\n")
	writeFile(t, filepath.Join(run, "verdict.env"), "status=failed\nassert_exit=1\nscan_exit=\"\"\n")
	var out bytes.Buffer
	if err := RenderRun("", run, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"| Runtime | `native` |", "| PostgreSQL major | `17` |",
		"| Workload exit | `not recorded` |", "| Scan exit | `not recorded` |",
		"| Assertion exit | `1` |", "Nonzero exit: Assertion.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q:\n%s", want, out.String())
		}
	}
	for _, unwanted := range []string{"| Dataset |", "| Background workloads |", "| Message |", "exit | `0`", "stdout.log", "All recorded exit codes"} {
		if strings.Contains(out.String(), unwanted) {
			t.Errorf("unexpected %q:\n%s", unwanted, out.String())
		}
	}
}

func TestRenderRunSQLCheck(t *testing.T) {
	run := t.TempDir()
	writeFile(t, filepath.Join(run, "manifest.env"), "experiment_spec_id="+querycheck.ID+"\nmetrics_enabled=0\n")
	verdict := filepath.Join(run, "verdict.env")
	writeFile(t, verdict, "status=failed\n")
	var out bytes.Buffer
	if err := RenderRun("", run, &out); err != nil || !strings.Contains(out.String(), "No SQL observation was recorded.") {
		t.Fatalf("failed before SQL check: %v\n%s", err, out.String())
	}
	writeFile(t, verdict, "status=passed\n")
	if err := RenderRun("", run, &out); err == nil {
		t.Fatal("accepted a passed SQL run without its record")
	}
	if err := os.Mkdir(filepath.Join(run, "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(run, querycheck.Path)
	writeFile(t, verdict, "status=failed\n")
	writeFile(t, path, "{}")
	if err := RenderRun("", run, &out); err == nil {
		t.Fatal("accepted a malformed record as a missing observation")
	}
	record, err := json.Marshal(querycheck.Result{
		Input:   querycheck.Input{SQL: "SELECT 1/0", WorkMemKB: []int{64}},
		Failure: "execution error: division by zero",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(record))
	out.Reset()
	if err := RenderRun("", run, &out); err != nil || !strings.Contains(out.String(), "execution error: division by zero") {
		t.Fatalf("failed SQL check: %v\n%s", err, out.String())
	}
}

func TestRenderRunMetrics(t *testing.T) {
	const header = "sampled_at,wal_bytes\n"
	for _, tc := range []struct{ name, manifest, csv, want string }{
		{"disabled", "metrics_enabled=\"0\"\nmetrics_samples=2", "-", "Metrics collection was disabled"},
		{"missing", "metrics_enabled=1", "-", "enabled, but `metrics.csv` is missing"},
		{"unspecified", "", "-", "collection setting is unknown"},
		{"present while disabled", "metrics_enabled=0", header + "t,1", "disables metrics collection, but `metrics.csv` is present"},
		{"empty", "metrics_enabled=1", "", "Invalid `metrics.csv`: empty file"},
		{"header only", "metrics_enabled=1", header, "header but no samples"},
		{"unrecognized", "", "sampled_at,other\nt,1", "no recognized metric columns"},
		{"missing field", "", header + "t0,1\nt1", "malformed CSV at line 3"},
		{"duplicate column", "", "wal_bytes,wal_bytes\n1,2", "duplicate column wal_bytes"},
		{"bad number", "", header + "t0,5\nt1,bad\nt2,7", "invalid wal_bytes in sample 2"},
		{"nonfinite", "", header + "t,NaN", "invalid wal_bytes in sample 1"},
		{"no WAL", "", "sampled_at,locks_total\nt,2", "| `locks_total` | `2`"},
		{"partial", "metrics_enabled=1\nmetrics_samples=2", header + "t,1", "manifest requested `2` samples"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := t.TempDir()
			writeFile(t, filepath.Join(run, "manifest.env"), tc.manifest)
			if tc.csv != "-" {
				writeFile(t, filepath.Join(run, "metrics.csv"), tc.csv)
			}
			var out bytes.Buffer
			if err := RenderRun("", run, &out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("missing %q:\n%s", tc.want, out.String())
			}
			if strings.Contains(out.String(), "Invalid `metrics.csv`") && strings.Contains(out.String(), "| Metric |") {
				t.Fatal("invalid samples produced a metric table")
			}
		})
	}
}

func TestCounterCoverageAcrossReports(t *testing.T) {
	root := t.TempDir()
	base, reset := filepath.Join(root, "base"), filepath.Join(root, "reset")
	head := strings.Join(metricsplan.ContextHeader, ",") + "\n"
	first := "2026-01-01T00:00:01Z,db,3,0,0,0,4,0,19,0,0,5140,2985,2896,0,0,0,0,0,0,0,10,1,9007199254740991,0/101,16384,,2026-01-01T00:00:00Z,2026-01-01T00:00:00Z\n"
	last := "2026-01-01T00:00:02Z,db,1,0,0,0,4,0,20,0,0,5170,3000,2910,0,0,0,0,0,0,5,11,1,9007199254740993,0/103,16384,,2026-01-01T00:00:00Z,2026-01-01T00:00:00Z\n"
	writeBaseRun(t, base, "base")
	writeBaseRun(t, reset, "reset")
	writeFile(t, filepath.Join(base, "metrics.csv"), head+first+last)
	writeFile(t, filepath.Join(reset, "metrics.csv"), head+first+strings.Replace(last, "00:00:00Z", "00:00:01Z", 1))
	var out bytes.Buffer
	check := func(err error, expected ...string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range expected {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("missing %q:\n%s", want, out.String())
			}
		}
		out.Reset()
	}
	check(RenderRun(root, reset, &out), "wal_stats_reset changed", "No reset timestamp for database",
		"| `wal_bytes` | `9007199254740991` | `9007199254740993` | `n/a` |", "| `active_sessions` | `3` | `1` | `1` | `3` |")
	check(RenderComparison(root, base, reset, &out), "| WAL bytes delta | `2` | `n/a` |", "| Temp bytes delta | `5` | `5` |", "wal_stats_reset changed")
	check(RenderSummary(root, []string{base, reset}, &out), "1 used, 1 unavailable", "| `wal_bytes` | `1` | `2` | `2.000` |")
	check(RenderHistory(root, []string{base, reset}, &out), "| `wal_bytes` | `2` | `n/a` | `n/a` |")
}

func TestRenderComparison(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "runs", "base")
	candidate := filepath.Join(root, "runs", "candidate")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(candidate, 0o755); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(base, "verdict.env"), "status=passed\nmessage=baseline\n")
	writeFile(t, filepath.Join(candidate, "verdict.env"), "status=passed\nmessage=candidate\n")
	writeFile(t, filepath.Join(base, "metrics.csv"), `sampled_at,database_name,temp_bytes,wal_bytes,tup_inserted,tup_updated,tup_deleted
t0,db,0,100,10,20,30
t1,db,10,160,15,30,35
`)
	writeFile(t, filepath.Join(candidate, "metrics.csv"), `sampled_at,database_name,temp_bytes,wal_bytes,tup_inserted,tup_updated,tup_deleted
t0,db,0,100,10,20,30
t1,db,20,220,30,40,45
`)

	var out bytes.Buffer
	if err := RenderComparison(root, "base", "candidate", &out); err != nil {
		t.Fatal(err)
	}

	rendered := out.String()
	for _, want := range []string{"# Run Comparison", "WAL bytes delta", "`60`", "`120`"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered output missing %q:\n%s", want, rendered)
		}
	}

	var raw bytes.Buffer
	if err := RenderComparisonWithOptions(root, "base", "candidate", ComparisonOptions{
		BaselineLabel:  "runs/base",
		CandidateLabel: "runs/candidate",
	}, &raw); err != nil {
		t.Fatal(err)
	}

	rawRendered := raw.String()
	want := "| Run dir | `runs/base` | `runs/candidate` |"
	if !strings.Contains(rawRendered, want) {
		t.Fatalf("raw rendered output missing %q:\n%s", want, rawRendered)
	}
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
