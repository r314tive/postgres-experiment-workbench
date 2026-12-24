package main

import (
	"strings"
	"testing"

	"github.com/r314tive/postgres-experiment-workbench/internal/warmup"
)

func TestWarmupOptions(t *testing.T) {
	if p, asJSON, host, err := parseWarmup(nil); err != nil || asJSON || host || p != warmup.DefaultPolicy() {
		t.Fatalf("defaults: %+v, %v, %v", p, asJSON, err)
	}
	p, asJSON, host, err := parseWarmup(strings.Fields("--min-seconds 4 --max-seconds 8 --json --host-series --window 3 --consecutive 3 --max-slope-pct 0.1 --max-cv-pct 2"))
	want := warmup.Policy{MinSeconds: 4, MaxSeconds: 8, Window: 3, Consecutive: 3, MaxSlopePct: 0.1, MaxCVPct: 2}
	if err != nil || !asJSON || !host || p != want {
		t.Fatalf("overrides: %+v, %v, %v", p, asJSON, err)
	}
	for _, bad := range []string{
		"--host localhost", "--runtime docker", "--archive existing", "--json --json", "--host-series --host-series", "--window 3 --window 4",
		"--max-seconds", "--max-seconds 61", "--window 4.5", "--min-seconds 1", "--consecutive 12",
		"--max-slope-pct NaN", "--max-cv-pct Inf", "--min-seconds --json", "--json file.sql",
	} {
		if _, _, _, err := parseWarmup(strings.Fields(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestWarmupOfflineUsage(t *testing.T) {
	t.Setenv("PGWORKBENCH_ROOT", t.TempDir())
	for _, args := range [][]string{
		{"--archive", "file", "--json"}, {"--archive", "file", " "},
		{"--archive", "--bad"}, {"--archive"}, {"file"}, nil,
	} {
		if err := run(append([]string{"report", "warmup"}, args...)); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Errorf("expected report usage error for %q: %v", args, err)
		}
	}
	if err := run([]string{"benchmark", "warmup", "verify"}); err == nil || !strings.Contains(err.Error(), "missing --archive") {
		t.Fatalf("verify must not look up the workspace: %v", err)
	}
}
