package runartifact

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/metricsplan"
)

const (
	firstSample = "2026-12-15T18:07:58.272986Z,db,3,0,0,0,4,0,19,0,0,5140,2985,2896,0,0,0,0,0,0,0,26316,1432,9719251,0/1957798,16384,,2026-12-15T18:07:56.199150Z,2026-12-15T18:07:56.604257Z"
	nextSample  = "2026-12-15T18:07:58.427017Z,db,1,0,0,0,4,0,20,0,0,5170,3000,2910,0,0,0,0,0,0,0,26317,1433,9719259,0/1957798,16384,,2026-12-15T18:07:56.199150Z,2026-12-15T18:07:56.604257Z"
)

func contextCSV(rows ...string) string {
	return strings.Join(metricsplan.ContextHeader, ",") + "\n" + strings.Join(rows, "\n") + "\n"
}

func readSamples(t *testing.T, data string) Metrics {
	t.Helper()
	got, err := ReadMetrics(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestMetricsIdentityAndResetScopes(t *testing.T) {
	m := readSamples(t, contextCSV(firstSample, nextSample))
	if !m.HasIdentity || !m.TimeVerified || m.Count != 2 || m.First.Format(time.RFC3339Nano) != "2026-12-15T18:07:58.272986Z" || !m.Last.After(m.First) {
		t.Fatalf("coverage: %+v", m)
	}
	if s := m.Stats["active_sessions"]; s.FirstText() != "3" || s.LastText() != "1" || s.MinText() != "1" || s.MaxText() != "3" || s.DeltaValid || s.DeltaText() != "n/a" {
		t.Fatalf("falling gauge: %+v", s)
	}
	if s := m.Stats["wal_bytes"]; s.DeltaText() != "8" || !s.ResetVerified {
		t.Fatalf("WAL delta: %+v", s)
	}
	for _, tc := range []struct {
		name, from, to string
		db, wal        bool
	}{
		{"database reset from NULL", "16384,,", "16384,2026-12-15T18:07:58.382342Z,", false, true},
		{"wal reset", "56.199150Z", "58.382342Z", true, false},
		{"wal reset to NULL", "2026-12-15T18:07:56.199150Z", "", true, false},
		{"same instant different precision", "56.199150Z", "56.19915Z", true, true},
		{"server restart", "56.604257Z", "58.382342Z", false, false},
		{"database recreated", "16384", "16385", false, false},
		{"database switched", ",db,", ",other,", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A later sample matching the original boundary cannot repair a gap.
			middle := strings.Replace(nextSample, tc.from, tc.to, 1)
			last := strings.Replace(nextSample, "58.427017Z", "58.527017Z", 1)
			m := readSamples(t, contextCSV(firstSample, middle, last))
			for _, name := range CumulativeMetrics {
				want := tc.db
				if strings.HasPrefix(name, "wal_") {
					want = tc.wal
				}
				s := m.Stats[name]
				wantVerified := want && strings.HasPrefix(name, "wal_")
				if s.DeltaValid != want || s.ResetVerified != wantVerified || (s.DeltaIssue == "") != want || (s.DeltaText() != "n/a") != want {
					t.Fatalf("%s: %+v", name, s)
				}
			}
		})
	}
}

func TestRunMetricsResetAvailabilityAndBenchmarkBoundary(t *testing.T) {
	data := contextCSV(firstSample, nextSample)
	dir := metricsRun(t, data, "source_spec_kind=benchmark\nmetrics_enabled=1\n")
	if _, err := ReadRunMetrics(dir); err == nil || !strings.Contains(err.Error(), "stable 25-column") {
		t.Fatalf("unexpected benchmark header result: %v", err)
	}

	// Scope-specific confidence: the first pair has only a WAL reset
	// timestamp; the second has only a database reset timestamp.
	swapped := strings.ReplaceAll(data, "16384,,2026-12-15T18:07:56.199150Z,", "16384,2026-12-15T18:07:56.199150Z,,")
	dirs := []string{metricsRun(t, data, ""), metricsRun(t, swapped, "")}
	for i, path := range dirs {
		m, err := ReadRunMetrics(path)
		if err != nil || !m.HasIdentity || !m.TimeVerified {
			t.Fatalf("read ordinary metrics: %+v %v", m, err)
		}
		db, wal := m.Stats["xact_commit"], m.Stats["wal_bytes"]
		if db.DeltaText() != "1" || wal.DeltaText() != "8" ||
			db.ResetVerified != (i == 1) || wal.ResetVerified != (i == 0) {
			t.Fatalf("unexpected reset confidence: %+v, %+v", db, wal)
		}
	}
	all, err := AggregateMetrics(dirs)
	if err != nil {
		t.Fatal(err)
	}
	for _, metric := range []string{"xact_commit", "wal_bytes"} {
		one, err := AggregateMetric(dirs, metric, "delta")
		if err != nil || one.Count != 2 || one.Unverified != 1 || all[metric+":delta"].Unverified != 1 {
			t.Fatalf("unexpected %s coverage: %+v %v", metric, one, err)
		}
	}
}

func TestLegacyMetricsAndExactDeltas(t *testing.T) {
	header := strings.Join(metricsplan.Header, ",")
	body := header + "\n" + strings.Split(firstSample, ",16384,")[0] + "\n" + strings.Split(nextSample, ",16384,")[0]
	m := readSamples(t, body)
	if _, err := ReadMetrics(strings.NewReader(strings.Replace(body, "2026-12-15T18:07:58.272986Z", "t0", 1))); err == nil {
		t.Fatal("accepted sample placeholder with a full legacy header")
	}
	if m.HasIdentity || !m.TimeVerified || m.Stats["wal_bytes"].ResetVerified || m.Stats["wal_bytes"].DeltaText() != "8" {
		t.Fatalf("legacy: %+v", m)
	}
	m = readSamples(t, "sampled_at,wal_bytes,temp_bytes\nt0,9007199254740992,18446744073709551614\nt1,9007199254740993,18446744073709551615")
	if m.TimeVerified || m.HasIdentity || m.Stats["wal_bytes"].Delta != 1 || m.Stats["temp_bytes"].DeltaText() != "1" ||
		m.Stats["temp_bytes"].LastText() != "18446744073709551615" {
		t.Fatalf("precision: %+v", m)
	}
	m = readSamples(t, "sampled_at,wal_bytes,wal_records\nt0,100,10\nt1,99,11\nt2,200,12")
	if m.Stats["wal_bytes"].DeltaValid || m.Stats["wal_bytes"].DeltaIssue == "" || m.Stats["wal_records"].DeltaText() != "2" {
		t.Fatalf("intermediate decrease: %+v", m)
	}
	m = readSamples(t, "sampled_at,database_name,wal_bytes\nt0,\"db,one\",5\nt1,other,7")
	if m.Stats["wal_bytes"].DeltaValid {
		t.Fatal("delta across databases")
	}
	m = readSamples(t, "sampled_at,wal_bytes\nt,0")
	if s := m.Stats["wal_bytes"]; s.DeltaText() != "n/a" || !s.Valid || s.DeltaValid {
		t.Fatalf("single measurement: %+v", s)
	}
}

func TestMetricsRejectMalformedSamples(t *testing.T) {
	for _, tc := range []struct{ csv, message string }{
		{"", "empty file"},
		{"sampled_at,other\nt,1", "no recognized metric columns"},
		{"wal_bytes,wal_bytes\n1,2", "duplicate column wal_bytes"},
		{"sampled_at,sampled_at,wal_bytes", "duplicate column sampled_at"},
		{"sampled_at,wal_bytes\nt0,1\nt1", "malformed CSV at line 3"},
		{"sampled_at,wal_bytes\nt,\"123", "malformed CSV at line 2"},
		{"sampled_at,wal_bytes\nt0,1\nt1,bad\nt2,3", "invalid wal_bytes in sample 2"},
		{"sampled_at,wal_bytes\nt0,1\nt0,2", "not monotonic"},
		{"sampled_at,wal_bytes\nt0,1\n2026-01-01T00:00:00Z,2", "not UTC"},
		{"sampled_at,wal_bytes\nnot-a-time,10", "not UTC"},
		{"sampled_at,wal_bytes,wal_stats_reset\nt,1,", "incomplete metrics header"},
		{"sampled_at,locks_total\nt,18446744073709551616", "invalid locks_total"},
		{contextCSV(strings.Replace(firstSample, "16384", "4294967296", 1)), "invalid database_oid"},
		{contextCSV(strings.Replace(firstSample, "0/1957798", "bad", 1)), "invalid current_wal_lsn"},
		{contextCSV(strings.Replace(firstSample, "56.199150Z", "59.199150Z", 1)), "invalid wal_stats_reset"},
		{contextCSV(strings.Replace(firstSample, "56.604257Z", "56.604257+00:00", 1)), "invalid postmaster_started_at"},
		{contextCSV(strings.Replace(firstSample, "2026-12-15T18:07:58.272986Z", "t0", 1)), "not UTC"},
		{contextCSV(nextSample, firstSample), "not monotonic"},
		{contextCSV(firstSample, firstSample), "not monotonic"},
	} {
		data, err := ReadMetrics(strings.NewReader(tc.csv))
		var invalid *MetricsError
		if !errors.As(err, &invalid) || !strings.Contains(err.Error(), tc.message) || data.Stats != nil {
			t.Errorf("want %q, got %v for %q", tc.message, err, tc.csv)
		}
	}
	for _, number := range []string{"NaN", "Inf", "-1", "+1", " 1", "1.0", "1e2", "00", "", strings.Repeat("9", 39)} {
		for _, name := range []string{"active_sessions", "tup_fetched", "wal_bytes"} {
			if _, err := ReadMetrics(strings.NewReader("sampled_at," + name + "\nt," + number)); err == nil {
				t.Fatalf("accepted %q for %s", number, name)
			}
		}
	}
}

func metricsRun(t *testing.T, csv, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	for file, data := range map[string]string{"metrics.csv": csv, "manifest.env": manifest} {
		if data != "" {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

func TestMetricAggregation(t *testing.T) {
	const csv = "sampled_at,wal_bytes\nt0,0\nt1,"
	a := metricsRun(t, csv+"18446744073709551616", "")
	b := metricsRun(t, csv+"18446744073709551617", "metrics_enabled=1\nmetrics_samples=2\n")
	one := metricsRun(t, contextCSV(firstSample), "")
	disabled := metricsRun(t, csv+"10", "metrics_enabled=0\n")
	absent := t.TempDir()
	dirs := []string{a, b, one, disabled, absent}
	all, err := AggregateMetrics(dirs)
	if err != nil {
		t.Fatal(err)
	}
	got := all["wal_bytes:delta"]
	if !got.Valid || got.Count != 2 || got.Unavailable != 3 || got.Unverified != 2 ||
		got.MinText() != "18446744073709551616" || got.MaxText() != "18446744073709551617" ||
		got.AvgText(true) != "18446744073709551616.500" || got.StddevText() != "0.500" {
		t.Fatalf("WAL aggregate: %+v", got)
	}
	first, err := AggregateMetric([]string{a}, "wal_bytes", "delta")
	if err != nil || got.TrendFrom(first) != "0.500" || first.TrendFrom(got) != "-0.500" {
		t.Fatalf("trend: %+v %v", first, err)
	}
	if s := all["active_sessions:max"]; s.Count != 1 || s.Unavailable != 4 || s.Unverified != 0 || s.AvgText(false) != "3" {
		t.Fatalf("gauge: %+v", s)
	}
	for _, dir := range []string{one, disabled, absent} {
		if _, ok, err := RunMetricValue(dir, "wal_bytes", "delta"); err != nil || ok {
			t.Fatalf("unexpected delta for %s: %v", dir, err)
		}
	}
	for _, bad := range []string{
		metricsRun(t, "sampled_at,active_sessions,wal_bytes\nt0,1,0\nt1,bad,3", ""),
		metricsRun(t, csv+"3", "metrics_enabled=1\nmetrics_samples=3\n"),
	} {
		if stats, err := AggregateMetrics([]string{a, bad}); err == nil || stats != nil {
			t.Fatalf("accepted malformed series: %+v", stats)
		}
		if stats, err := AggregateMetric([]string{a, bad}, "wal_bytes", "delta"); err == nil || stats.Valid {
			t.Fatalf("accepted malformed sample: %+v", stats)
		}
	}
	link := filepath.Join(t.TempDir(), "metrics.csv")
	if err := os.Symlink(filepath.Join(a, "metrics.csv"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := MetricStat(link, "wal_bytes"); err == nil {
		t.Fatal("followed symlink")
	}
}
