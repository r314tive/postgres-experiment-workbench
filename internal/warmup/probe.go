package warmup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/hostseries"
	"github.com/r314tive/postgres-experiment-workbench/internal/pgbenchresult"
	"github.com/r314tive/postgres-experiment-workbench/internal/strictjson"
)

// Trace keeps each process's original stdout and an independent elapsed clock.
type Trace struct {
	Warmup        []string `json:"warmup"`
	WarmupNS      []int64  `json:"warmup_ns"`
	Measurement   string   `json:"measurement,omitempty"`
	MeasurementNS int64    `json:"measurement_ns,omitempty"`
}

type Result struct {
	Decision      Decision  `json:"decision"`
	TPS           []float64 `json:"tps"`
	MeasuredTPS   *float64  `json:"measured_tps,omitempty"`
	ServerVersion string    `json:"server_version"`
}

const (
	maxSummary   = 4096
	probeTimeout = 10 * time.Second
)

var driverVersion = regexp.MustCompile(`^1[5-9]\.[0-9]+( \([a-zA-Z0-9 ._+~:/-]+\))?$`)

func sample(raw string, ns int64, seconds int, version *string) (float64, error) {
	if len(raw) > maxSummary || ns <= 0 || time.Duration(ns) >= probeTimeout {
		return 0, fmt.Errorf("invalid pgbench output size or elapsed time")
	}
	r, err := pgbenchresult.Parse(strings.NewReader(raw))
	if err != nil {
		return 0, err
	}
	if !driverVersion.MatchString(r.PgbenchVersion) || r.ServerVersion != "" ||
		(*version != "" && r.PgbenchVersion != *version) {
		return 0, fmt.Errorf("expected a single matching pgbench and server version")
	}
	if r.TPSExcludingConnections == nil || *r.TPSExcludingConnections > 1e9 || r.InitialConnectionTimeMS == nil {
		return 0, fmt.Errorf("missing connection timing or invalid pgbench TPS")
	}
	tps := *r.TPSExcludingConnections
	// Parse accepts concatenated logs and optional reports. This command
	// emits exactly one ordinary closed-loop summary, with no other output.
	expected := fmt.Sprintf(`pgbench (%s)
transaction type: <builtin: select only>
scaling factor: 1
query mode: simple
number of clients: 1
number of threads: 1
maximum number of tries: 1
duration: %d s
number of transactions actually processed: %d
number of failed transactions: 0 (0.000%%)
latency average = %.3f ms
initial connection time = %.3f ms
tps = %.6f (without initial connection time)
`, r.PgbenchVersion, seconds, r.TransactionsProcessed, r.LatencyMeanMS, *r.InitialConnectionTimeMS, tps)
	if raw != expected {
		return 0, fmt.Errorf("expected one complete %d-second scale-1 select-only summary", seconds)
	}
	elapsed := float64(r.TransactionsProcessed) / tps
	if elapsed < float64(seconds)-0.1 || elapsed > float64(seconds)+0.1 {
		return 0, fmt.Errorf("pgbench TPS and count imply an unexpected %.6fs probe", elapsed)
	}
	// The driver excludes connection time from TPS. Both must fit in the
	// independently timed process, allowing for rounded printed rates.
	if time.Duration(ns).Seconds()+0.002 < elapsed+*r.InitialConnectionTimeMS/1000 {
		return 0, fmt.Errorf("pgbench work exceeds process duration")
	}
	if err := pgbenchresult.ValidateTPSIntegrity(r, time.Duration(ns)); err != nil {
		return 0, err
	}
	if err := pgbenchresult.ValidateLatencyIntegrity(r); err != nil {
		return 0, err
	}
	*version = r.PgbenchVersion
	return tps, nil
}

// Replay requires a complete trace ending at the first terminal decision.
func Replay(policy Policy, trace Trace) (Result, error) {
	if err := policy.Validate(); err != nil {
		return Result{}, err
	}
	if len(trace.Warmup) != len(trace.WarmupNS) || len(trace.Warmup) > policy.MaxSeconds {
		return Result{}, fmt.Errorf("invalid warmup observation or timing count")
	}
	var result Result
	for i, raw := range trace.Warmup {
		tps, err := sample(raw, trace.WarmupNS[i], 1, &result.ServerVersion)
		if err != nil {
			return Result{}, fmt.Errorf("warmup probe %d: %w", i+1, err)
		}
		result.TPS = append(result.TPS, tps)
	}
	decision, err := Evaluate(policy, result.TPS)
	if err != nil {
		return Result{}, err
	}
	result.Decision = decision
	switch decision.Status {
	case Stable:
		tps, err := sample(trace.Measurement, trace.MeasurementNS, 2, &result.ServerVersion)
		if err != nil {
			return Result{}, fmt.Errorf("measurement: %w", err)
		}
		result.MeasuredTPS = &tps
	case Inconclusive:
		if trace.Measurement != "" || trace.MeasurementNS != 0 {
			return Result{}, fmt.Errorf("measurement is forbidden after inconclusive warmup")
		}
	default:
		return Result{}, fmt.Errorf("incomplete warmup trace")
	}
	return result, nil
}

const probeDB = "pg_experiment_workbench"

type nativeTarget struct {
	root, bindir, port, password string
}

func supervisedTarget(root string) (nativeTarget, error) {
	for key, expected := range map[string]string{
		"PGWORKBENCH_SUPERVISED": "1", "PGWORKBENCH_EXACT_ENVIRONMENT": "1", "PGWORKBENCH_EXPERIMENT_MODE": "1",
		"PGWORKBENCH_RUNTIME": "native", "POSTGRES_HOST": "127.0.0.1", "POSTGRES_DB": probeDB,
		"POSTGRES_USER": "postgres", "RUN_ID": "warmup",
		"RUN_DIR": filepath.Join(root, "runs", "warmup"), "REPO_DIR": root,
	} {
		if os.Getenv(key) != expected {
			return nativeTarget{}, fmt.Errorf("warmup requires isolated native runtime (%s)", key)
		}
	}
	if id := os.Getenv("EXPERIMENT_SPEC_ID"); id != ID && id != HostID {
		return nativeTarget{}, fmt.Errorf("warmup requires isolated native runtime (EXPERIMENT_SPEC_ID)")
	}
	t := nativeTarget{root, os.Getenv("PGWORKBENCH_NATIVE_BINDIR"), os.Getenv("POSTGRES_PORT"), os.Getenv("POSTGRES_PASSWORD")}
	for _, path := range []string{root, t.bindir} {
		if real, err := filepath.EvalSymlinks(path); err != nil || !filepath.IsAbs(path) || real != path {
			return nativeTarget{}, fmt.Errorf("warmup requires canonical absolute pack and native binary directories")
		}
	}
	port, err := strconv.Atoi(t.port)
	if err != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != t.port {
		return nativeTarget{}, fmt.Errorf("invalid managed warmup port")
	}
	if len(t.password) != 48 || strings.Trim(t.password, "0123456789abcdef") != "" {
		return nativeTarget{}, fmt.Errorf("missing one-use warmup password")
	}
	return t, nil
}

// No ambient libpq options, service files, passwords or shell startup hooks.
func (t nativeTarget) environment() []string {
	return []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "PGCONNECT_TIMEOUT=3",
		"PGPASSWORD=" + t.password, "PGREQUIREAUTH=scram-sha-256", "PGSSLMODE=disable", "PGGSSENCMODE=disable",
	}
}

func (t nativeTarget) connection() []string {
	return []string{"-h", "127.0.0.1", "-p", t.port, "-U", "postgres"}
}

type outputBuffer struct {
	data bytes.Buffer
	full bool
}

func (b *outputBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if left := maxSummary - b.data.Len(); n > left {
		b.full = true
		p = p[:left]
	}
	b.data.Write(p)
	return n, nil
}

func (t nativeTarget) run(path string, env, args []string, input string, timeout time.Duration) (string, int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	var stdout, stderr outputBuffer
	cmd.Dir, cmd.Env, cmd.Stdin = t.root, env, strings.NewReader(input)
	cmd.Stdout, cmd.Stderr, cmd.WaitDelay = &stdout, &stderr, time.Second
	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)
	if stdout.full || stderr.full {
		return "", 0, fmt.Errorf("%s output too large", filepath.Base(path))
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.data.String()), "\n")
		return "", 0, fmt.Errorf("%s: %w: %s", filepath.Base(path), err, strings.ReplaceAll(line, t.password, "[redacted]"))
	}
	return stdout.data.String(), elapsed.Nanoseconds(), nil
}

func (t nativeTarget) wait() error {
	env := append(t.environment(),
		"PGWORKBENCH_EXACT_ENVIRONMENT=1", "PGWORKBENCH_EXPERIMENT_MODE=1", "PGWORKBENCH_RUNTIME=native",
		"PGWORKBENCH_NATIVE_BINDIR="+t.bindir, "PGWORKBENCH_NATIVE_WAIT_SECONDS=5",
		"POSTGRES_HOST=127.0.0.1", "POSTGRES_PORT="+t.port, "POSTGRES_USER=postgres",
		"POSTGRES_DB="+probeDB, "POSTGRES_PASSWORD="+t.password,
	)
	_, _, err := t.run(filepath.Join(t.root, "scripts", "native_runtime.sh"), env, []string{"wait", "single"}, "", 10*time.Second)
	return err
}

// The managed wait checks runtime.state, pg_ctl status and data_directory.
// Check the port and daemon again inside the session that creates the schema.
func (t nativeTarget) prepare(schema string) (string, string, error) {
	if !privateSchema.MatchString(schema) {
		return "", "", fmt.Errorf("invalid warmup schema")
	}
	if err := t.wait(); err != nil {
		return "", "", fmt.Errorf("verify managed warmup cluster: %w", err)
	}
	dir := filepath.Join(t.root, ".tmp", "native", "single", "data")
	pidFile := filepath.Join(dir, "postmaster.pid")
	pid, err := strictjson.ReadFile(pidFile, 4096)
	if err != nil {
		return "", "", err
	}
	lines := strings.Split(string(pid), "\n")
	if len(lines) < 4 || lines[1] != dir || lines[3] != t.port {
		return "", "", fmt.Errorf("warmup postmaster directory or port mismatch")
	}
	id, err := strconv.Atoi(lines[0])
	if err != nil || id <= 0 {
		return "", "", fmt.Errorf("invalid warmup postmaster PID")
	}
	out, err := t.managedSQL(string(pid), "CREATE SCHEMA "+schema+"; SHOW server_version;")
	if err != nil {
		return "", "", err
	}
	version := strings.TrimSpace(out)
	if !driverVersion.MatchString(version) {
		return "", "", fmt.Errorf("unsupported warmup PostgreSQL version")
	}
	return version, string(pid), nil
}

func (t nativeTarget) pgbench(schema, pid string, seconds int) (string, int64, error) {
	if !t.stillOwned(pid) {
		return "", 0, fmt.Errorf("warmup postmaster changed before pgbench")
	}
	// No public fallback: another server cannot resolve this private schema.
	// The init steps omit 'd' (drop) and 'v' (vacuum).
	options := "PGOPTIONS=-c search_path=" + schema
	args := append(t.connection(), "--no-vacuum")
	timeout := 30 * time.Second
	if seconds == 0 {
		args = append(args, "-i", "-s", "1", "-I", "tgp")
	} else {
		options += " -c default_transaction_read_only=on"
		args = append(args, "-S", "-c", "1", "-j", "1", "-M", "simple", "--max-tries=1", "-T", strconv.Itoa(seconds))
		timeout = probeTimeout
	}
	out, ns, err := t.run(filepath.Join(t.bindir, "pgbench"), append(t.environment(), options), append(args, probeDB), "", timeout)
	if err != nil {
		return "", 0, err
	}
	if !t.stillOwned(pid) {
		return "", 0, fmt.Errorf("warmup postmaster changed during pgbench")
	}
	return out, ns, nil
}

func (target nativeTarget) collect(policy Policy, journal *[]Checkpoint, host *hostEvidence) (Trace, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Trace{}, err
	}
	schema := "warmup_" + hex.EncodeToString(nonce[:])
	version, pid, err := target.prepare(schema)
	if err != nil {
		return Trace{}, err
	}
	if _, _, err := target.pgbench(schema, pid, 0); err != nil {
		return Trace{}, fmt.Errorf("warmup initialization: %w", err)
	}
	start := time.Now()
	var warmupStop func() hostseries.Phase
	trace, err := guardedCollect(policy, version, func(seconds int) (string, int64, error) {
		if host == nil || seconds == 1 {
			return target.pgbench(schema, pid, seconds)
		}
		stop := startSampling(start, hostseries.Capture)
		raw, elapsed, err := target.pgbench(schema, pid, seconds)
		phase := stop()
		host.Series.Measure = &phase
		return raw, elapsed, err
	}, func(phase string) error {
		if phase == afterWarmup && warmupStop != nil {
			host.Series.Warmup, warmupStop = warmupStop(), nil
		}
		point, err := target.checkpoint(schema, pid, phase, start)
		if err != nil {
			return err
		}
		*journal = append(*journal, point)
		if changes := point.changes((*journal)[0].Snapshot); len(changes) != 0 {
			return fmt.Errorf("dataset changed at %s: %s", phase, strings.Join(changes, ", "))
		}
		if host != nil && phase == beforeWarmup {
			host.Bookends.Before = sampleHost(start, context.Background(), hostseries.Capture)
			warmupStop = startSampling(start, hostseries.Capture)
		}
		return nil
	})
	if warmupStop != nil {
		warmupStop()
	}
	if err == nil && host != nil {
		stop := startSampling(start, hostseries.Capture)
		timer := time.NewTimer(hostseries.RecoveryDuration)
		<-timer.C
		recovery := stop()
		host.Series.Recovery = &recovery
		host.Bookends.After = sampleHost(start, context.Background(), hostseries.Capture)
	}
	return trace, err
}

func guardedCollect(policy Policy, version string, probe func(int) (string, int64, error), check func(string) error) (Trace, error) {
	var trace Trace
	if err := check(beforeWarmup); err != nil {
		return Trace{}, err
	}
	var values []float64
	for len(values) < policy.MaxSeconds {
		raw, ns, err := probe(1)
		if err != nil {
			return Trace{}, errors.Join(fmt.Errorf("warmup probe %d: %w", len(values)+1, err), check(afterWarmup))
		}
		tps, err := sample(raw, ns, 1, &version)
		if err != nil {
			return Trace{}, errors.Join(fmt.Errorf("warmup probe %d: %w", len(values)+1, err), check(afterWarmup))
		}
		trace.Warmup = append(trace.Warmup, raw)
		trace.WarmupNS = append(trace.WarmupNS, ns)
		values = append(values, tps)
		d, err := Evaluate(policy, values)
		if err != nil {
			return Trace{}, err
		}
		if d.Status == Warming {
			continue
		}
		if err := check(afterWarmup); err != nil {
			return Trace{}, err
		}
		if d.Status == Stable {
			trace.Measurement, trace.MeasurementNS, err = probe(2)
			if err = errors.Join(err, check(afterMeasurement)); err != nil {
				return Trace{}, fmt.Errorf("measurement: %w", err)
			}
		}
		break
	}
	if _, err := Replay(policy, trace); err != nil {
		return Trace{}, err
	}
	return trace, nil
}
