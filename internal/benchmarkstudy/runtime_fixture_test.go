package benchmarkstudy

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkaa"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkdesign"
	metricstest "github.com/r314tive/postgres-experiment-workbench/internal/benchmarkmetrics/testfixture"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkqualify"
	"github.com/r314tive/postgres-experiment-workbench/internal/benchmarkrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/evidence"
	"github.com/r314tive/postgres-experiment-workbench/internal/experimentrun"
	"github.com/r314tive/postgres-experiment-workbench/internal/nativetoolchain"
	"github.com/r314tive/postgres-experiment-workbench/internal/runstate"
	"github.com/r314tive/postgres-experiment-workbench/internal/runverify"
	"github.com/r314tive/postgres-experiment-workbench/internal/speccatalog"
)

type runtimeFixture struct {
	root    string
	design  benchmarkdesign.Result
	options Options
}

func newRuntimeFixture(t *testing.T, runtimes ...string) runtimeFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeRuntimeCatalog(t, root)
	memory, storage, load := 10.0, 10.0, 1.0
	options := Options{
		Runtime: "native", RunID: "synthetic-study", MaxBookendGapSeconds: 7200,
		Qualification: benchmarkqualify.InspectOptions{StorageLabel: "postgres-data", ClientPlacement: "same-host", Policy: benchmarkqualify.Policy{
			Strict: true, MinMemoryAvailablePct: &memory, MinStorageAvailablePct: &storage, MaxLoad1PerCPU: &load,
			RequiredClocksource: "tsc", RequiredGovernor: "performance", RequiredClientPlacement: "same-host",
		}},
		InspectHost:       runtimeQualification,
		StopNativeRuntime: func(string, string, func(string) string, io.Writer, io.Writer) error { return nil },
		Now:               runtimeClock(time.Date(2026, 9, 9, 0, 0, 0, 0, time.UTC)), Stdout: io.Discard, Stderr: io.Discard,
		SeriesOptions: benchmarkrun.Options{
			EngineVersion: "0.3.0", EngineCommit: strings.Repeat("a", 40), NativeBindir: runtimeToolchain(t),
			Getenv: func(string) string { return "" }, RunExperiment: runtimeExperiment, VerifyRun: runverify.Verify,
		},
	}
	if len(runtimes) > 0 {
		options.Runtime = runtimes[0]
		if options.Runtime == "docker" {
			options.SeriesOptions.NativeBindir = ""
		}
	}
	calibration, err := benchmarkaa.Run(root, speccatalog.New(root), "aa/calibration", benchmarkaa.Options{
		Runtime: options.Runtime, RunID: "study-calibration", Subject: "default-128mb", ArmALabel: "replicate-a", ArmBLabel: "replicate-b",
		BootstrapResamples: 1000, ConfidenceLevel: .95, Seed: 42, MaxBookendGapSeconds: options.MaxBookendGapSeconds,
		Qualification: options.Qualification, InspectHost: options.InspectHost, StopNativeRuntime: options.StopNativeRuntime,
		Now: options.Now, Stdout: io.Discard, Stderr: io.Discard, SeriesOptions: options.SeriesOptions,
	})
	if err != nil {
		t.Fatalf("calibration producer: %v", err)
	}
	design, err := benchmarkdesign.Create(root, calibration.RunID, benchmarkdesign.Options{
		DesignID: "runtime-study-design", MinimumDetectableEffectPct: 20, PracticalRegressionThresholdPct: 5,
		ConfidenceLevel: .95, PowerTarget: .8, AssumeIndependentNormalCenters: true, RandomizationSeed: 29, MinimumNoiseScalePct: 1,
	})
	if err != nil || design.Design.V2 == nil || design.Design.V2.SchemaVersion != benchmarkdesign.DesignSchemaVersionV3 {
		t.Fatalf("create verified v3 design: %v", err)
	}
	specBytes, err := os.ReadFile(filepath.Join(root, "benchmarks", "aa", "calibration.env"))
	if err != nil {
		t.Fatal(err)
	}
	count := strconv.Itoa(design.Design.V2.SampleSize.FixedBlocks)
	spec := strings.ReplaceAll(string(specBytes), "BENCHMARK_TRIALS=10", "BENCHMARK_TRIALS="+count)
	spec = strings.ReplaceAll(spec, "BENCHMARK_MIN_VALID_TRIALS=10", "BENCHMARK_MIN_VALID_TRIALS="+count)
	writeRuntimeFile(t, filepath.Join(root, "benchmarks", "study", "baseline.env"), spec)
	writeRuntimeFile(t, filepath.Join(root, "benchmarks", "study", "candidate.env"), strings.ReplaceAll(spec, "BENCHMARK_PG_CONFIG=default", "BENCHMARK_PG_CONFIG=candidate"))
	writeRuntimeFile(t, filepath.Join(root, "configs", "candidate", "postgresql.conf"), "shared_buffers = '256MB'\n")
	return runtimeFixture{root: root, design: design, options: options}
}

func (f runtimeFixture) run() (Result, error) {
	return Run(f.root, speccatalog.New(f.root), f.design.Dir, "study/baseline", "study/candidate", f.options)
}

func writeRuntimeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runtimeDigest(value any) (string, error) {
	content, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return evidence.DigestBytes(content), nil
}

func runtimeObservation(value, source string) benchmarkqualify.StringObservation {
	return benchmarkqualify.StringObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: value, Source: source}
}

func runtimeEnvMap(values []string) map[string]string {
	result := make(map[string]string, len(values))
	for _, value := range values {
		key, item, ok := strings.Cut(value, "=")
		if ok {
			result[key] = item
		}
	}
	return result
}

func runtimeClock(initial time.Time) func() time.Time {
	current := initial
	return func() time.Time {
		value := current
		current = current.Add(time.Minute)
		return value
	}
}

func writeRuntimePhases(path, runDir, runID, trial string, started, finished time.Time) error {
	start, finish := started.Format(time.RFC3339Nano), finished.Format(time.RFC3339Nano)
	prefix := runID + "\t" + trial + "\t"
	content := strings.Join([]string{
		fmt.Sprintf("%s1\tpreflight\tpassed\t%s\t%s\t", prefix, start, start),
		fmt.Sprintf("%s2\tprepare\tpassed\t%s\t%s\t", prefix, start, start),
		fmt.Sprintf("%s3\tstabilize\tskipped\t%s\t%s\tno stabilization gate declared", prefix, start, start),
		fmt.Sprintf("%s4\tpre-warmup-control\tskipped\t%s\t%s\tprotocol controls are not enabled", prefix, start, start),
		fmt.Sprintf("%s5\twarmup\tskipped\t%s\t%s\tzero warmup duration", prefix, start, start),
		fmt.Sprintf("%s6\tpre-measure-control\tskipped\t%s\t%s\tprotocol controls are not enabled", prefix, start, start),
		fmt.Sprintf("%s7\tmeasure\tpassed\t%s\t%s\t", prefix, start, finish),
		fmt.Sprintf("%s8\tcooldown\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s9\tvalidate\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s10\tcollect\tpassed\t%s\t%s\t", prefix, finish, finish),
		fmt.Sprintf("%s11\tcleanup\tpassed\t%s\t%s\t", prefix, finish, finish),
	}, "\n") + "\n"
	primary := filepath.Join(runDir, "artifacts", "benchmark", "phases.tsv")
	if err := os.MkdirAll(filepath.Dir(primary), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return err
	}
	return os.WriteFile(primary, []byte(content), 0o600)
}

func runtimeQualification(options benchmarkqualify.InspectOptions) (benchmarkqualify.Artifact, error) {
	if options.StorageLabel != "postgres-data" || options.ClientPlacement != "same-host" || options.Policy.MinMemoryAvailablePct == nil || *options.Policy.MinMemoryAvailablePct != 10 || options.Policy.MinStorageAvailablePct == nil || *options.Policy.MinStorageAvailablePct != 10 || options.Policy.MaxLoad1PerCPU == nil || *options.Policy.MaxLoad1PerCPU != 1 || options.Policy.RequiredClocksource != "tsc" || options.Policy.RequiredGovernor != "performance" || options.Policy.RequiredClientPlacement != "same-host" {
		return benchmarkqualify.Artifact{}, fmt.Errorf("unexpected synthetic study qualification protocol")
	}
	logicalCPUs, total, available, runnable, processes := uint64(8), uint64(1000), uint64(800), uint64(1), uint64(100)
	memoryPct, storagePct, load, loadPerCPU, loadHeadroom := 80.0, 80.0, 0.8, 0.1, 90.0
	snapshot := benchmarkqualify.Snapshot{
		Platform: benchmarkqualify.PlatformSnapshot{OS: runtimeObservation("linux", "runtime"), Architecture: runtimeObservation("amd64", "runtime"), Kernel: runtimeObservation("6.1.0-synthetic", "procfs")},
		CPU:      benchmarkqualify.CPUSnapshot{Model: runtimeObservation("Synthetic-CPU", "procfs"), LogicalCPUs: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &logicalCPUs, Source: "runtime"}},
		Memory:   benchmarkqualify.CapacitySnapshot{TotalBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &total, Source: "procfs"}, AvailableBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &available, Source: "procfs"}, AvailablePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &memoryPct, Source: "derived"}},
		Storage:  benchmarkqualify.StorageSnapshot{Label: "postgres-data", Filesystem: runtimeObservation("ext4", "statfs"), TotalBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &total, Source: "statfs"}, AvailableBytes: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &available, Source: "statfs"}, AvailablePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &storagePct, Source: "derived"}},
		Clock:    benchmarkqualify.ClockSnapshot{Clocksource: runtimeObservation("tsc", "sysfs")}, Power: benchmarkqualify.PowerSnapshot{Governors: benchmarkqualify.StringListObservation{Availability: benchmarkqualify.AvailabilityObserved, Values: []string{"performance"}, Source: "sysfs"}},
		Thermal: benchmarkqualify.ThermalSnapshot{MaxCelsius: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityUnavailable, Source: "sysfs"}}, Client: benchmarkqualify.ClientSnapshot{Placement: runtimeObservation("same-host", "operator")},
		Interference: benchmarkqualify.InterferenceSnapshot{Load1: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &load, Source: "procfs"}, Load1PerCPU: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &loadPerCPU, Source: "derived"}, RunnableProcesses: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &runnable, Source: "procfs"}, ProcessCount: benchmarkqualify.UintObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &processes, Source: "procfs"}},
		Headroom:     benchmarkqualify.HeadroomSnapshot{LoadCapacityPct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &loadHeadroom, Source: "derived"}, MemoryPct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &memoryPct, Source: "derived"}, StoragePct: benchmarkqualify.NumberObservation{Availability: benchmarkqualify.AvailabilityObserved, Value: &storagePct, Source: "derived"}},
	}
	artifact := benchmarkqualify.Artifact{
		SchemaVersion: benchmarkqualify.SchemaVersion, ArtifactType: benchmarkqualify.ArtifactType, CollectorVersion: benchmarkqualify.CollectorVersion,
		RecordedAt: options.RecordedAt.UTC().Format(time.RFC3339Nano),
		Assurance:  benchmarkqualify.Assurance{EvidenceOrigin: benchmarkqualify.EvidenceOriginOperatorRecorded, Signed: false, DigestPurpose: benchmarkqualify.DigestPurposeIntegrityOnly, VerificationScope: benchmarkqualify.VerificationScopeRecordedOnly},
		Snapshot:   snapshot, Policy: options.Policy,
		Checks: []benchmarkqualify.Check{
			{Gate: "min_memory_available_pct", Status: benchmarkqualify.CheckPassed, Observation: "80", Requirement: ">= 10"},
			{Gate: "min_storage_available_pct", Status: benchmarkqualify.CheckPassed, Observation: "80", Requirement: ">= 10"},
			{Gate: "max_load_1m_per_cpu", Status: benchmarkqualify.CheckPassed, Observation: "0.1", Requirement: "<= 1"},
			{Gate: "required_clocksource", Status: benchmarkqualify.CheckPassed, Observation: "tsc", Requirement: "= tsc"},
			{Gate: "required_governor", Status: benchmarkqualify.CheckPassed, Observation: "[performance]", Requirement: "contains performance"},
			{Gate: "required_client_placement", Status: benchmarkqualify.CheckPassed, Observation: "same-host", Requirement: "= same-host"},
		}, Verdict: benchmarkqualify.VerdictQualified, Reasons: []string{},
	}
	var err error
	artifact.SnapshotDigest, err = runtimeDigest(artifact.Snapshot)
	if err != nil {
		return benchmarkqualify.Artifact{}, err
	}
	digestView := artifact
	digestView.Digest = ""
	artifact.Digest, err = runtimeDigest(digestView)
	if err != nil {
		return benchmarkqualify.Artifact{}, err
	}
	if checked := benchmarkqualify.Verify(artifact); !checked.Valid {
		return benchmarkqualify.Artifact{}, fmt.Errorf("synthetic qualification fixture is invalid: %s", strings.Join(checked.Issues, "; "))
	}
	return artifact, nil
}

func runtimeToolchain(t *testing.T) string {
	t.Helper()
	bindir := filepath.Join(t.TempDir(), "bin")
	if err := os.Mkdir(bindir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range nativetoolchain.RequiredExecutableNames() {
		if err := os.WriteFile(filepath.Join(bindir, name), []byte("#!/bin/sh\necho '"+name+" (PostgreSQL) synthetic-aa'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return bindir
}

func runtimeFailedExperiment(root string, catalog speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
	result, err := runtimeExperiment(root, catalog, input, options)
	if err != nil {
		return result, err
	}
	environment := runtimeEnvMap(options.Env)
	phasePath := environment["PGWORKBENCH_BENCHMARK_PHASE_FILE"]
	content, err := os.ReadFile(phasePath)
	if err != nil {
		return result, err
	}
	lines := strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
	found := false
	for index, line := range lines {
		if strings.Contains(line, "\tcleanup\tpassed\t") {
			lines[index] = strings.TrimSuffix(strings.Replace(line, "\tcleanup\tpassed\t", "\tcleanup\tfailed\t", 1), "\t") + "\tsynthetic failure"
			found = true
			break
		}
	}
	if !found {
		return result, fmt.Errorf("synthetic study cleanup phase was not found")
	}
	failedPhases := []byte(strings.Join(lines, "\n") + "\n")
	for _, path := range []string{phasePath, filepath.Join(root, "runs", options.RunID, "artifacts", "benchmark", "phases.tsv")} {
		if err := os.WriteFile(path, failedPhases, 0o600); err != nil {
			return result, err
		}
	}
	if err := runstate.WriteVerdict(filepath.Join(root, "runs", options.RunID), runstate.Verdict{
		RunID: options.RunID, Status: runstate.VerdictStatusFailed, Message: "synthetic study benchmark trial failed",
		StartedAt: result.StartedAt, FinishedAt: result.FinishedAt, ExperimentSpecID: input, WorkloadExit: 1,
	}); err != nil {
		return result, err
	}
	result.Status = "failed"
	result.ExitCode = 1
	return result, fmt.Errorf("synthetic study trial failure")
}

func runtimeExperiment(root string, _ speccatalog.Catalog, input string, options experimentrun.Options) (experimentrun.Result, error) {
	environment := runtimeEnvMap(options.Env)
	throughput, setting := 100.0, "16384"
	if environment["EXPERIMENT_PG_CONFIG"] == "candidate" {
		trial, err := strconv.Atoi(environment["PGWORKBENCH_BENCHMARK_TRIAL"])
		if err != nil {
			return experimentrun.Result{}, err
		}
		throughput, setting = 80+float64(trial%5), "32768"
	}
	phaseStart := options.Now().UTC()
	phaseFinish := phaseStart.Add(30 * time.Second)
	verdictStart := phaseStart.Add(time.Second)
	verdictFinish := phaseFinish.Add(-time.Second)
	runDir := filepath.Join(root, "runs", options.RunID)
	phasePath := environment["PGWORKBENCH_BENCHMARK_PHASE_FILE"]
	if phasePath == "" {
		return experimentrun.Result{}, fmt.Errorf("synthetic study experiment has no phase journal")
	}
	if err := writeRuntimePhases(phasePath, runDir, options.RunID, environment["PGWORKBENCH_BENCHMARK_TRIAL"], phaseStart, phaseFinish); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.Mkdir(filepath.Join(runDir, "hooks"), 0o755); err != nil {
		return experimentrun.Result{}, err
	}
	effectiveSettings := strings.Join([]string{
		"run_id\tprotocol_digest\ttrial\tcaptured_at\tserver_version_num\tname\tsetting\tunit\tsource\tpending_restart\tcontext",
		strings.Join([]string{options.RunID, environment["PGWORKBENCH_AB_PROTOCOL_DIGEST"], environment["PGWORKBENCH_BENCHMARK_TRIAL"], phaseStart.Format(time.RFC3339Nano), "170009", "shared_buffers", setting, "8kB", "configuration file", "f", "postmaster"}, "\t"),
	}, "\n") + "\n"
	effectivePath := filepath.Join(runDir, "artifacts", "benchmark", "effective-pg-settings.tsv")
	if err := os.WriteFile(effectivePath, []byte(effectiveSettings), 0o600); err != nil {
		return experimentrun.Result{}, err
	}

	experimentPath := filepath.Join(root, "experiments", "benchmarks", "pgbench.env")
	experimentDigest, err := evidence.DigestFile(experimentPath)
	if err != nil {
		return experimentrun.Result{}, err
	}
	manifest := runstate.Manifest{
		RunID: options.RunID, StartedAt: verdictStart.Format(time.RFC3339Nano),
		ExperimentSpec: experimentPath, ExperimentSpecID: input, ExperimentSpecRef: "experiments/benchmarks/pgbench.env", ExperimentSpecDigest: experimentDigest,
		SourceSpecKind: environment["PGWORKBENCH_SOURCE_SPEC_KIND"], SourceSpecID: environment["PGWORKBENCH_SOURCE_SPEC_ID"], SourceSpecRef: environment["PGWORKBENCH_SOURCE_SPEC_REF"], SourceSpecDigest: environment["PGWORKBENCH_SOURCE_SPEC_DIGEST"],
		ExecutionParametersDigest: runstate.EffectiveParametersDigest(func(key string) string { return environment[key] }),
		Runtime:                   options.Runtime, EngineVersion: options.EngineVersion, EngineCommit: options.EngineCommit,
		PackID: options.PackID, PackVersion: options.PackVersion, PackDigest: options.PackDigest,
		RuntimeFingerprintStatus: runstate.RuntimeFingerprintObserved, RuntimeFingerprintTarget: "primary", RuntimeOS: "linux", RuntimeArch: "amd64",
		PostgresServerVersionNum: "170009", PostgresServerMajor: "17", RuntimeFingerprintAt: verdictStart.Format(time.RFC3339Nano),
		ExperimentName: "Synthetic study benchmark trial", ExperimentTopology: environment["EXPERIMENT_TOPOLOGY"], ExperimentPGConfig: environment["EXPERIMENT_PG_CONFIG"],
		Profile: environment["EXPERIMENT_PROFILE"], DatasetSpec: environment["EXPERIMENT_DATASET_SPEC"], ProfileSize: environment["EXPERIMENT_PROFILE_SIZE"], WorkloadSpec: environment["EXPERIMENT_WORKLOAD_SPEC"],
		BackgroundSpecs: environment["EXPERIMENT_BACKGROUND_SPECS"], MetricsEnabled: environment["EXPERIMENT_METRICS"], MetricsSamples: environment["EXPERIMENT_METRICS_SAMPLES"],
	}
	if err := runstate.WriteManifest(runDir, manifest); err != nil {
		return experimentrun.Result{}, err
	}
	if err := runstate.WriteVerdict(runDir, runstate.Verdict{RunID: options.RunID, Status: runstate.VerdictStatusPassed, Message: "synthetic study benchmark trial passed", StartedAt: verdictStart.Format(time.RFC3339Nano), FinishedAt: verdictFinish.Format(time.RFC3339Nano), ExperimentSpecID: input}); err != nil {
		return experimentrun.Result{}, err
	}
	if err := os.MkdirAll(filepath.Join(runDir, "driver", "pgbench-raw"), 0o755); err != nil {
		return experimentrun.Result{}, err
	}
	metricTimes := make([]string, int(phaseFinish.Sub(phaseStart)/time.Second)+1)
	for index := range metricTimes {
		metricTimes[index] = phaseStart.Add(time.Duration(index) * time.Second).Format(time.RFC3339Nano)
	}
	if err := os.WriteFile(filepath.Join(runDir, "metrics.csv"), metricstest.CSV(metricTimes, "postgres"), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	summary := strings.Join([]string{
		"pgbench (17.9, server 17.9)",
		"transaction type: <builtin: TPC-B (sort of)>",
		"scaling factor: 1", "query mode: simple", "number of clients: 2", "number of threads: 1", "maximum number of tries: 1", "duration: 30 s",
		fmt.Sprintf("number of transactions actually processed: %.0f", throughput*30), "number of failed transactions: 0 (0.000%)", fmt.Sprintf("latency average = %.6f ms", 2000/throughput), "initial connection time = 2.000 ms", fmt.Sprintf("tps = %.6f (without initial connection time)", throughput),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "driver", "pgbench-summary.log"), []byte(summary), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	service, host, port, imageID := "native-host", environment["POSTGRES_HOST"], environment["POSTGRES_PORT"], "not-applicable"
	if options.Runtime == "docker" {
		service, host, port, imageID = "postgres", "127.0.0.1", "5432", "sha256:"+strings.Repeat("d", 64)
	}
	if err := os.WriteFile(filepath.Join(runDir, "stdout.log"), []byte(fmt.Sprintf("pgworkbench_benchmark_target=direct-postgres endpoint_contract=pgworkbench.pgbench-target/direct-postgres/v1 driver_service=%s endpoint_host=%s endpoint_port=%s driver_image_id=%s target_image_id=%s\n", service, host, port, imageID, imageID)), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	rawLog := fmt.Sprintf("0 1 100 0 %d 780769\n1 1 200 0 %d 781111\n", phaseStart.Unix(), phaseStart.Unix())
	if err := os.WriteFile(filepath.Join(runDir, "driver", "pgbench-raw", "pgbench_log.1"), []byte(rawLog), 0o644); err != nil {
		return experimentrun.Result{}, err
	}
	return experimentrun.Result{
		SchemaVersion: experimentrun.SchemaVersion, ExperimentSpec: input, ExperimentName: "Synthetic study benchmark trial",
		SpecPath: experimentPath, SpecSHA256: experimentDigest, Runtime: options.Runtime, Topology: "single", RunID: options.RunID, RunDir: runDir,
		EngineVersion: options.EngineVersion, EngineCommit: options.EngineCommit, StartedAt: verdictStart.Format(time.RFC3339Nano), FinishedAt: verdictFinish.Format(time.RFC3339Nano),
		DurationMS: verdictFinish.Sub(verdictStart).Milliseconds(), ExitCode: 0, Status: "passed",
	}, nil
}

func writeRuntimeCatalog(t *testing.T, root string) {
	t.Helper()
	writeRuntimeFile(t, filepath.Join(root, "topologies", "single.env"), "TOPOLOGY_NAME=single\nTOPOLOGY_SERVICES=postgres\n")
	writeRuntimeFile(t, filepath.Join(root, "experiments", "benchmarks", "pgbench.env"), "EXPERIMENT_NAME=Synthetic_study_fixture\nEXPERIMENT_TOPOLOGY=single\n")
	writeRuntimeFile(t, filepath.Join(root, "workloads", "pgbench", "tpcb.env"), "WORKLOAD_NAME=Synthetic_pgbench\nWORKLOAD_KIND=pgbench\nPGBENCH_MODE=builtin\n")
	writeRuntimeFile(t, filepath.Join(root, "configs", "default", "postgresql.conf"), "shared_buffers = '128MB'\n")
	spec := strings.Join([]string{
		"BENCHMARK_NAME=Synthetic_counterbalanced_A_A",
		"BENCHMARK_CLASS=measurement",
		"BENCHMARK_DRIVER=pgbench",
		"BENCHMARK_EXPERIMENT_SPEC=benchmarks/pgbench",
		"BENCHMARK_WORKLOAD_SPEC=pgbench/tpcb",
		"BENCHMARK_MODE=fixed-time",
		"BENCHMARK_SCALE=1",
		"BENCHMARK_CLIENTS=2",
		"BENCHMARK_THREADS=1",
		"BENCHMARK_WARMUP_SECONDS=0",
		"BENCHMARK_MEASURE_SECONDS=30",
		"BENCHMARK_TRIALS=10",
		"BENCHMARK_MIN_VALID_TRIALS=10",
		"BENCHMARK_RESET_POLICY=rebuild-per-trial",
		"BENCHMARK_CACHE_REGIME=uncontrolled",
		"BENCHMARK_STATISTICS_RESET_POLICY=none",
		"BENCHMARK_STATISTICS_RESET_BOUNDARY=none",
		"BENCHMARK_COLLECTORS='pgbench-driver postgresql-sampler-v1'",
		"BENCHMARK_COLLECTOR_INTERVAL_SECONDS=1",
		"BENCHMARK_COLLECTOR_OVERHEAD_MODE=included-unquantified",
		"BENCHMARK_CLIENT_PLACEMENT=same-host",
		"BENCHMARK_RESOURCE_BUDGET_MODE=unbounded",
		"BENCHMARK_PRIMARY_METRIC=pgbench.tps",
		"BENCHMARK_DIRECTION=higher",
		"BENCHMARK_MAX_CV_PCT=100",
		"BENCHMARK_REGRESSION_THRESHOLD_PCT=5",
		"BENCHMARK_CONNECT_PER_TRANSACTION=0",
		"BENCHMARK_PROTOCOL=simple",
		"BENCHMARK_LOG_TRANSACTIONS=1",
		"BENCHMARK_LOG_SAMPLE_RATE=0.001",
		"BENCHMARK_ALLOWED_SUBJECT_DIFFERENCES=pg_config",
		"BENCHMARK_PG_CONFIG=default",
	}, "\n") + "\n"
	writeRuntimeFile(t, filepath.Join(root, "benchmarks", "aa", "calibration.env"), spec)
}
