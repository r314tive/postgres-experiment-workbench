package warmup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const probeFixture = `pgbench (17.7 (Homebrew))
transaction type: <builtin: select only>
scaling factor: 1
query mode: simple
number of clients: 1
number of threads: 1
maximum number of tries: 1
duration: 1 s
number of transactions actually processed: 10000
number of failed transactions: 0 (0.000%)
latency average = 0.100 ms
initial connection time = 3.000 ms
tps = 10000.000000 (without initial connection time)
`

func probePolicy() Policy {
	return Policy{MinSeconds: 2, MaxSeconds: 4, Window: 2, Consecutive: 2}
}

func probeSummary(seconds, tps int) (string, int64) {
	raw := strings.NewReplacer(
		"duration: 1 s", fmt.Sprintf("duration: %d s", seconds),
		"processed: 10000", fmt.Sprintf("processed: %d", seconds*tps),
		"average = 0.100", fmt.Sprintf("average = %.3f", 1000/float64(tps)),
		"tps = 10000.", fmt.Sprintf("tps = %d.", tps),
	).Replace(probeFixture)
	return raw, int64(seconds)*1e9 + 1e7
}

func collect(p Policy, version string, probe func(int) (string, int64, error)) (Trace, error) {
	return guardedCollect(p, version, probe, func(string) error { return nil })
}

func TestProbeStopAndReplay(t *testing.T) {
	p := probePolicy()
	for _, stable := range []bool{true, false} {
		var calls []int
		trace, err := collect(p, "17.7 (Homebrew)", func(seconds int) (string, int64, error) {
			calls = append(calls, seconds)
			rate := 10000
			if seconds == 2 || !stable && len(calls)%2 == 0 {
				rate *= 2
			}
			raw, elapsed := probeSummary(seconds, rate)
			return raw, elapsed, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := Replay(p, trace)
		if err != nil || got.ServerVersion != "17.7 (Homebrew)" || trace.Warmup[0] != probeFixture {
			t.Fatalf("replay %+v: %v", got, err)
		}
		if stable {
			if !slices.Equal(calls, []int{1, 1, 1, 2}) || !slices.Equal(got.TPS, []float64{10000, 10000, 10000}) ||
				got.Decision.Status != Stable || got.MeasuredTPS == nil || *got.MeasuredTPS != 20000 {
				t.Fatalf("stable: calls %v, result %+v", calls, got)
			}
			trace.Measurement = ""
		} else {
			if !slices.Equal(calls, []int{1, 1, 1, 1}) || got.Decision.Status != Inconclusive ||
				got.MeasuredTPS != nil || trace.MeasurementNS != 0 || trace.Measurement != "" {
				t.Fatalf("inconclusive: calls %v, result %+v", calls, got)
			}
			trace.Measurement, trace.MeasurementNS = probeSummary(2, 10000)
		}
		if _, err := Replay(p, trace); err == nil {
			t.Fatal("accepted missing or unearned measurement")
		}
	}
}

func TestRejectInconsistentProbeEvidence(t *testing.T) {
	p := probePolicy()
	fixture := func() Trace {
		m, ns := probeSummary(2, 10000)
		return Trace{[]string{probeFixture, probeFixture, probeFixture}, []int64{1010000000, 1010000000, 1010000000}, m, ns}
	}
	for _, edit := range []func(*Trace){
		func(v *Trace) { v.WarmupNS = nil },
		func(v *Trace) { v.WarmupNS[0] = 0 },
		func(v *Trace) { v.WarmupNS[1] = 750000000 },
		func(v *Trace) { v.MeasurementNS = 2000000000 },
		func(v *Trace) { v.WarmupNS[2] *= 2 },
		func(v *Trace) { v.MeasurementNS = 0 },
		func(v *Trace) { v.MeasurementNS /= 2 },
		func(v *Trace) { v.Measurement = probeFixture },
		func(v *Trace) { v.Measurement = strings.Replace(v.Measurement, "17.7", "18.3", 1) },
		func(v *Trace) { v.Warmup, v.WarmupNS = v.Warmup[:2], v.WarmupNS[:2] },
		func(v *Trace) { v.Warmup = append(v.Warmup, probeFixture); v.WarmupNS = append(v.WarmupNS, 1010000000) },
	} {
		trace := fixture()
		edit(&trace)
		if _, err := Replay(p, trace); err == nil {
			t.Errorf("accepted inconsistent trace %+v", trace)
		}
	}
	for _, replacement := range [][2]string{
		{"<builtin: select only>", "select-only.sql"}, {"simple", "prepared"},
		{"factor: 1", "factor: 2"}, {"clients: 1", "clients: 2"}, {"threads: 1", "threads: 2"},
		{"tries: 1", "tries: 2"}, {"duration: 1", "duration: 2"}, {"processed: 10000", "processed: 2000"},
		{"0 (0.000%)", "1 (0.010%)"}, {"0.000%", "1.000%"}, {"0.100 ms", "0.900 ms"},
		{"3.000 ms", "999.000 ms"}, {"without initial connection time", "including reconnection times"},
		{"17.7", "16.2"}, {"17.7", "17.7, server 16.2"}, {"17.7", "17.7<script>"},
		{"pgbench (", "extra\npgbench ("}, {"pgbench (", probeFixture + "pgbench ("},
		{"pgbench (", strings.Repeat("x", maxSummary) + "pgbench ("},
		{"latency average", "progress: bogus\nlatency average"}, {"time)\n", "time)"},
	} {
		trace := fixture()
		trace.Warmup[1] = strings.Replace(probeFixture, replacement[0], replacement[1], 1)
		if _, err := Replay(p, trace); err == nil {
			t.Errorf("accepted malformed %s", replacement[0])
		}
	}
}

func TestProbeFailureStopsCollection(t *testing.T) {
	for _, fail := range []int{1, 4} {
		stop := errors.New("driver failed")
		calls := 0
		_, err := collect(probePolicy(), "17.7 (Homebrew)", func(seconds int) (string, int64, error) {
			calls++
			if calls == fail {
				return "", 0, stop
			}
			raw, elapsed := probeSummary(seconds, 10000)
			return raw, elapsed, nil
		})
		if !errors.Is(err, stop) || calls != fail {
			t.Fatalf("calls=%d, error=%v", calls, err)
		}
	}
}

func TestProbeTargetIsolation(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"PGWORKBENCH_SUPERVISED": "1", "PGWORKBENCH_EXACT_ENVIRONMENT": "1", "PGWORKBENCH_EXPERIMENT_MODE": "1",
		"PGWORKBENCH_RUNTIME": "native", "POSTGRES_HOST": "127.0.0.1", "POSTGRES_DB": "pg_experiment_workbench",
		"POSTGRES_USER": "postgres", "EXPERIMENT_SPEC_ID": "pgworkbench-warmup-v2", "RUN_ID": "warmup",
		"RUN_DIR": filepath.Join(root, "runs", "warmup"), "REPO_DIR": root,
		"PGWORKBENCH_NATIVE_BINDIR": root, "POSTGRES_PORT": "59120", "POSTGRES_PASSWORD": strings.Repeat("b", 48),
		"PGHOSTADDR": "192.0.2.1", "PGSERVICE": "hostile", "PGOPTIONS": "hostile", "PGPASSWORD": "hostile",
	} {
		t.Setenv(key, value)
	}
	target, err := supervisedTarget(root)
	if err != nil {
		t.Fatal(err)
	}
	if env := strings.Join(target.environment(), "\n"); strings.Contains(env, "hostile") || strings.Contains(env, "PGHOSTADDR=") {
		t.Fatal("ambient libpq options leaked")
	}
	for key, value := range map[string]string{
		"PGWORKBENCH_SUPERVISED": "0", "PGWORKBENCH_EXACT_ENVIRONMENT": "0", "PGWORKBENCH_EXPERIMENT_MODE": "0",
		"PGWORKBENCH_RUNTIME": "docker", "POSTGRES_HOST": "localhost", "POSTGRES_DB": "postgres",
		"POSTGRES_USER": "other", "POSTGRES_PORT": "59120,5432", "POSTGRES_PASSWORD": "postgres",
		"RUN_DIR": root, "REPO_DIR": ".", "PGWORKBENCH_NATIVE_BINDIR": ".", "EXPERIMENT_SPEC_ID": "unrelated", "RUN_ID": "query",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if _, err := supervisedTarget(root); err == nil {
				t.Fatalf("accepted unsafe %s", key)
			}
		})
	}
	if _, err := target.collect(probePolicy(), &[]Checkpoint{}, nil); err == nil || !strings.Contains(err.Error(), "verify managed") {
		t.Fatalf("unmanaged directory: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, ".tmp")); !os.IsNotExist(err) {
		t.Fatal("created native state")
	}
}

func TestPgbenchInvocationAndProcessBoundaries(t *testing.T) {
	root := t.TempDir()
	target := nativeTarget{root: root, bindir: root, port: "59120", password: strings.Repeat("c", 48)}
	dir := filepath.Join(root, ".tmp", "native", "single", "data")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	pid := filepath.Join(dir, "postmaster.pid")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write(pid, "original")
	t.Setenv("PGOPTIONS", "-c search_path=public")
	binary := filepath.Join(root, "pgbench")
	write(binary, "#!/bin/sh\nprintf '%s\\n' \"$*\" \"$PGOPTIONS\"\n")
	for seconds, args := range map[int]string{
		0: "-i -s 1 -I tgp",
		1: "-S -c 1 -j 1 -M simple --max-tries=1 -T 1",
		2: "-S -c 1 -j 1 -M simple --max-tries=1 -T 2",
	} {
		output, ns, err := target.pgbench("warmup_abc", "original", seconds)
		expected := "-h 127.0.0.1 -p 59120 -U postgres --no-vacuum " + args + " pg_experiment_workbench\n-c search_path=warmup_abc"
		if seconds > 0 {
			expected += " -c default_transaction_read_only=on"
		}
		if err != nil || ns <= 0 || output != expected+"\n" {
			t.Fatalf("pgbench %ds: %q, %v", seconds, output, err)
		}
	}
	for _, tc := range []struct{ script, problem string }{
		{"echo \"failure: $PGPASSWORD\" >&2; exit 1", "failure: [redacted]"},
		{"printf '%5000s' x", "output too large"},
		{"echo replacement > .tmp/native/single/data/postmaster.pid", "postmaster changed during"},
		{"exit 1", "postmaster changed before"},
	} {
		write(binary, "#!/bin/sh\n"+tc.script+"\n")
		if _, _, err := target.pgbench("warmup_abc", "original", 1); err == nil ||
			!strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), target.password) {
			t.Fatalf("expected %q, got %v", tc.problem, err)
		}
	}
}
